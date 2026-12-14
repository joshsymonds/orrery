package fleetinventory_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type inventoryNode struct {
	binding fleet.Authority
	payload map[string]any
}

func (n *inventoryNode) Peer() (fleet.Authority, bool) { return n.binding, true }

// Run the actual embedded request against synthetic Linux files, tools and
// clock. Only the test interpreter sees these substitutes, never the wire.
const syntheticLinux = `
import io, json, os, pathlib, shutil, subprocess, sys, time, types
p = json.load(sys.stdin)
files = p['files']
files.update({'/etc/machine-id':p['machine'], '/proc/sys/kernel/random/boot_id':p['boot'],
              '/proc/sys/kernel/random/uuid':p['sample'], '/proc/self/cgroup':'0::/parent/leaf\n',
              '/sys/fs/cgroup/cgroup.controllers':'cpu memory'})
for name, level in zip(('parent/leaf', 'parent'), p['levels']):
    root = '/sys/fs/cgroup/' + name
    files[root+'/cpu.max'], files[root+'/memory.max'] = level
pathlib.Path.exists = lambda path: str(path) in p['files']
pathlib.Path.read_text = lambda path, encoding: p['files'].get(str(path))
os.uname = lambda: types.SimpleNamespace(machine=p['arch'])
os.sched_getaffinity = lambda pid: range(p['affinity'])
time.time_ns = lambda: p['observed']
shutil.which = lambda name: '/usr/bin/go' if name == 'go' else None
open = lambda path, mode: io.BytesIO(p['binary'].encode())
subprocess.check_output = lambda argv, **kwargs: {'vulkaninfo':p['vulkan'], 'nvidia-smi':p.get('usage')}[argv[0]]
`

func (n *inventoryNode) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	mode := call.Argv[len(call.Argv)-1]
	if call.Dir != "/" || (mode != "inventory" && mode != "devices") {
		return nil, fmt.Errorf("unexpected probe: %v", call)
	}
	data, err := json.Marshal(n.payload)
	if err != nil {
		return nil, err
	}
	program := call.Argv[len(call.Argv)-2]
	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-B", "-c", syntheticLinux+program, mode)
	cmd.Dir = "/"
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

const (
	deviceA = "deadbeef-0102-0304-0506-070809101112"
	deviceB = "deadbeef-0102-0304-0506-070809101113"
	gib     = int64(1 << 30)
)

func vulkanGPU(index int, kind, id string) string {
	return fmt.Sprintf(`GPU%d:
VkPhysicalDeviceProperties:
    vendorID = 0x1002
    deviceID = 0x1234
    deviceType = PHYSICAL_DEVICE_TYPE_%s_GPU
VkPhysicalDeviceDriverProperties:
    driverID = DRIVER_ID_MESA_RADV
    driverName = radv
VkPhysicalDeviceIDProperties:
    deviceUUID = %s
VkPhysicalDeviceMemoryProperties:
memoryHeaps: count = 2
    memoryHeaps[0]:
        size = 4294967296 (0x100000000) (4.00 GiB)
        flags: count = 1
            MEMORY_HEAP_DEVICE_LOCAL_BIT
    memoryHeaps[1]:
        size = 8589934592 (0x200000000) (8.00 GiB)
        flags: None
memoryTypes: count = 1
`, index, kind, id)
}

func probeReader(t *testing.T, trust fleetinventory.Trust) fleetinventory.Reader {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "orrery")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for file, text := range map[string]string{
		"hosts.toml": `name = "control"
default = "desk"
[[hosts]]
name = "desk"
address = "private.invalid:8443"`,
		"classes.toml": `[[classes]]
name = "studio"
address = "{name}.invalid"
reach = ["desk"]
hosts = ["desk"]`,
	} {
		if err := os.WriteFile(filepath.Join(root, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return fleetinventory.Reader{Trust: trust, Getenv: func(key string) string {
		if key == "XDG_CONFIG_HOME" {
			return dir
		}
		return ""
	}}
}

func TestFleetR3_TrustedInventory(t *testing.T) {
	t.Parallel()
	now := time.Unix(1800000000, 0)
	machine := &fleetv1.FleetMachine{MachineId: "desktop-17", Incarnation: "install-44"}
	host := fleet.Authority{Name: "desk", Machine: machine, BootID: "boot-17", Mapping: "pin-9", OriginPC: true,
		Worker: true, DeviceIDs: []string{deviceA}}
	route := fleet.Route{Name: "native", Class: "studio"}
	outputs := fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	chain := fleet.Toolchain{
		Entry:      "go-locked",
		Lock:       "go.sum",
		LockSHA256: strings.Repeat("c", 64),
		Cache:      fleet.CacheAttempt,
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("trusted-go")))
	policy := fleetinventory.ProbePolicy{Now: func() time.Time { return now }, MaxAge: time.Minute,
		Tools: []fleetinventory.ToolPin{{Name: "go", SHA256: digest, Chain: chain}}}
	reader := probeReader(
		t,
		fleetinventory.Trust{
			Routes:    []fleet.Reach{{Origin: machine, Destination: machine, Route: route}},
			OutputCap: outputs,
			Known: fleet.Catalog{
				Platforms: []string{"linux-amd64"},
				Tools:     []string{"go"},
				Entries:   []string{chain.Entry},
				GPUs:      []string{"0x1002-0x1234"},
				ICDs:      []string{"DRIVER_ID_MESA_RADV"},
				Forks:     []string{"radv"},
			},
		},
	)
	profile := fleet.Profile{
		Locality:  fleet.LocalityOrigin,
		Routes:    []fleet.Route{route},
		Outputs:   outputs,
		Toolchain: chain,
		Capabilities: fleet.Capabilities{Platform: "linux-amd64", Tools: []string{"go"}, GPU: "0x1002-0x1234",
			ICD: "DRIVER_ID_MESA_RADV", Fork: "radv", Heap: fleet.HeapEither},
		Minimum: fleet.Dimensions{
			CPUCores:  new(1.5),
			RAMBytes:  new(5 * gib),
			GPUCount:  new(int64(1)),
			VRAMBytes: new(3 * gib),
		},
	}
	discrete := vulkanGPU(0, "DISCRETE", deviceA)
	levels := [][]string{{"max 100000", "max"}, {"150000 100000", "8589934592"}}
	node := &inventoryNode{binding: host, payload: map[string]any{
		"machine":  "desktop-17\n",
		"boot":     "boot-17\n",
		"sample":   "read-8",
		"observed": now.Add(-time.Second).UnixNano(),
		"arch":     "x86_64",
		"affinity": 3,
		"levels":   levels,
		"binary":   "trusted-go",
		"vulkan":   discrete,
		"files": map[string]string{"/proc/stat": "cpu 1 2\ncpu0 1\ncpu1 2\ncpu2 3\ncpu3 4\n",
			"/proc/meminfo": "MemTotal: 16777216 kB\nMemAvailable: 1024 kB\n"},
	}}
	observer := policy.Node(node)
	observe := func(want string) fleet.Observation {
		t.Helper()
		obs, err := observer.Observe(t.Context(), host, now)
		if want == "" && err != nil ||
			want != "" && (err == nil || !strings.Contains(err.Error(), want) || obs.Freshness.Authenticated) {
			t.Fatalf("observation: want %q got %+v, %v", want, obs, err)
		}
		if err != nil {
			t.Logf("refused: %v", err)
		}
		return obs
	}
	check := func(obs fleet.Observation, want string) fleet.Check {
		t.Helper()
		reader.Trust.Bindings = []fleet.Authority{host}
		inv, err := reader.ReadInventory(
			t.Context(),
			fleet.Facts{AsOf: now, Origin: obs, Machines: []fleet.Observation{obs}},
		)
		if err != nil {
			t.Fatal(err)
		}
		result := (fleet.Constraints{}).Check(fleet.Candidate{Inventory: inv, Profile: profile, Origin: machine,
			Destination: machine, Route: route, DeviceIDs: host.DeviceIDs})
		if result.Satisfied != (want == "") ||
			want != "" &&
				!slices.ContainsFunc(result.Findings, func(d fleet.Diagnostic) bool { return d.Code == want }) {
			t.Fatalf("R1 check: want %q got %+v", want, result)
		}
		if want != "" {
			t.Logf("R1 refusal (%s): %v", want, result.Findings)
		}
		return result
	}
	fixed := observe("")
	usable := check(fixed, "").Usable
	if *fixed.Hardware.CPUCores != 4 || *fixed.Hardware.RAMBytes != 16*gib || *fixed.Free.RAMBytes != 1<<20 ||
		*usable.CPUCores != 1.5 || *usable.RAMBytes != 8*gib || *usable.GPUCount != 1 || *usable.VRAMBytes != 4*gib ||
		len(fixed.Heaps) != 1 || fixed.Heaps[0].Kind != fleet.HeapDedicated || fixed.Mapping != host.Mapping {
		t.Fatalf("bad hardware, limits or topology: %+v", fixed)
	}
	t.Logf(
		"fixed machine=%s incarnation=%s boot=%s mapping=%s CPU=%g RAM=%d limits CPU=%g RAM=%d GPU=%d heap=%s bytes=%d Vulkan UUID=%s ICD=%s toolchain=%s",
		fixed.Machine.MachineId,
		fixed.Machine.Incarnation,
		fixed.BootID,
		fixed.Mapping,
		*fixed.Hardware.CPUCores,
		*fixed.Hardware.RAMBytes,
		*fixed.Limits.CPUCores,
		*fixed.Limits.RAMBytes,
		*fixed.Limits.GPUCount,
		fixed.Heaps[0].Kind,
		*usable.VRAMBytes,
		fixed.Devices[0].ID,
		fixed.Devices[0].ICD,
		fixed.Toolchains[0].Entry,
	)
	host.Mapping = "pin-10"
	check(fixed, "identity")
	observe("stale mapping")
	host.Mapping = "pin-9"
	now = now.Add(time.Minute)
	check(fixed, "stale")
	observe("stale destination")
	now = now.Add(-time.Minute)
	node.payload["machine"] = "other"
	observe("machine or boot changed")
	node.payload["machine"], node.payload["boot"] = machine.MachineId, "reboot"
	observe("machine or boot changed")
	node.payload["boot"] = host.BootID
	node.payload["vulkan"] = strings.ReplaceAll(discrete, "DRIVER_ID_MESA_RADV", "")
	check(observe(""), "icd")
	node.payload["vulkan"] = strings.ReplaceAll(discrete, deviceA, deviceB)
	observe("replaced device")
	node.payload["vulkan"] = nil
	observe("unknown device limits")
	node.payload["vulkan"] = discrete
	node.payload["levels"] = [][]string{{"", "max"}}
	observe("unknown CPU limit")
	node.payload["levels"] = [][]string{{"max 100000", ""}}
	observe("unknown memory limit")
	node.payload["levels"], node.payload["binary"] = levels, "replacement"
	check(observe(""), "toolchain")
	node.payload["binary"] = "trusted-go"
	usage := "GPU-" + deviceA + ", 25, 4096, 1024\n"
	node.payload["usage"] = usage + "GPU-" + deviceB + ", 99, 4096, 3000\n"
	raw, sampleErr := observer.ReadSample(t.Context(), host)
	if sampleErr != nil || string(raw.Files["nvidia-smi"]) != usage || raw.Source != "node" {
		t.Fatalf("device counters outside current binding: %+v %v", raw, sampleErr)
	}
	host.DeviceIDs = []string{deviceA, deviceB}
	check(fixed, "identity")
	node.binding = host
	node.payload["vulkan"] = vulkanGPU(0, "INTEGRATED", deviceA) + vulkanGPU(1, "INTEGRATED", deviceB)
	integrated := observe("")
	usable = check(integrated, "").Usable
	if len(integrated.Heaps) != 1 || integrated.Heaps[0].Kind != fleet.HeapShared || *usable.GPUCount != 2 ||
		*usable.VRAMBytes != 4*gib || *usable.RAMBytes != 8*gib || !slices.Equal(integrated.Devices[0].HeapIDs, integrated.Devices[1].HeapIDs) {
		t.Fatalf("integrated devices counted twice: %+v", integrated)
	}
	t.Logf(
		"integrated machine=%s devices=%d heap=%s kind=%s bytes=%d limited RAM=%d; shared domain charged once",
		integrated.Host,
		*usable.GPUCount,
		integrated.Heaps[0].ID,
		integrated.Heaps[0].Kind,
		*usable.VRAMBytes,
		*usable.RAMBytes,
	)
	profile.Minimum.RAMBytes = new(5*gib + 1)
	check(integrated, "shared")
}
