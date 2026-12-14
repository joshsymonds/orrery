package fleetinstall_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

const (
	serviceDevice = "12345678-1234-1234-1234-123456789abc"
	serviceNode   = "/dev/dri/renderD128"
	serviceName   = "worker"
	serviceGPU    = `GPU0:
deviceType = PHYSICAL_DEVICE_TYPE_INTEGRATED_GPU
deviceUUID = ` + serviceDevice + `
vendorID = vendor
deviceID = chip
driverID = driver
driverName = implementation
hasRender = true
renderMajor = 226
renderMinor = 128
memoryHeaps[0]:
size = 4096
MEMORY_HEAP_DEVICE_LOCAL_BIT
GPU1:
deviceType = PHYSICAL_DEVICE_TYPE_DISCRETE_GPU
deviceUUID = 12345678-1234-1234-1234-123456789def
hasRender = true
renderMajor = 226
renderMinor = 129
`
)

type serviceRig struct {
	reader              fleetinstall.ServiceReader
	deployment          fleetinstall.Deployment
	peer                fleetinstall.ServicePeer
	service, live       map[string]any
	reads, observations int
}

func privateRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newServiceRig(t *testing.T) *serviceRig {
	t.Helper()
	now := time.Unix(1000, 0)
	pin := &fleetv1.FleetComponent{Version: "1", Sha256: strings.Repeat("a", 64)}
	pins := fleet.ExecutionPins{Helper: pin, Runner: pin, Capabilities: pin, Policy: pin}
	peer := fleetinstall.ServicePeer{ServiceIdentity: fleetinstall.ServiceIdentity{
		Principal: "stable", Protocol: fleetinstall.FixedOwner, Revision: "one"}, Name: serviceName, Address: "route",
		Incarnation: "installation", Worker: true, Local: true, Node: true}
	rig := &serviceRig{peer: peer, deployment: fleetinstall.Deployment{
		Expected:    peer,
		Eligible:    true,
		MaxAge:      time.Minute,
		Equipment:   []string{serviceNode},
		RenderNodes: []string{serviceNode},
		Pins:        pins,
		Resources:   []string{"equipment"},
	}}
	report := func(sample string) map[string]any {
		return map[string]any{"sample": sample, "observed": now.UnixNano(), "machine": "machine", "boot": "boot",
			"nodes": map[string]string{serviceNode: "226:128", "/dev/dri/renderD129": "226:129"}, "vulkan": serviceGPU}
	}
	rig.service, rig.live = report("service"), report("live")
	rig.live["arch"] = "x86_64"
	rig.live["affinity"] = 2
	rig.live["levels"] = [][]string{{"50000 100000", "8192"}}
	rig.live["files"] = map[string]string{"/proc/stat": "cpu0 0\ncpu1 1\n", "/proc/meminfo": "MemTotal: 16 kB\n"}
	rig.reader = fleetinstall.ServiceReader{
		Root:         privateRoot(t),
		Controller:   "control",
		Now:          func() time.Time { return now },
		Deployment:   func(string) (fleetinstall.Deployment, error) { return rig.deployment, nil },
		Authenticate: func() (fleetinstall.ServicePeer, bool) { return rig.peer, true },
		Runtime:      func(context.Context) (fleet.ExecutionPins, error) { return pins, nil },
		ServiceRead: func(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
			rig.reads++
			if c.Dir != "/" || c.Argv[len(c.Argv)-1] != "installation" {
				t.Fatal("unexpected service request")
			}
			return json.Marshal(rig.service)
		},
		Observe: func(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
			rig.observations++
			if c.Dir != "/" || c.Argv[len(c.Argv)-1] != "inventory" {
				t.Fatal("unexpected observation")
			}
			return json.Marshal(rig.live)
		},
	}
	return rig
}

func (r *serviceRig) contacts(t *testing.T, reads, observations int) {
	t.Helper()
	t.Logf("contacts service=%d observation=%d", r.reads, r.observations)
	if r.reads != reads || r.observations != observations {
		t.Fatalf("want contacts %d/%d", reads, observations)
	}
}

func TestFleetR9_ServiceIdentity(t *testing.T) {
	for _, name := range []string{"fixed", "ssh", "restricted-device"} {
		t.Run(name, func(t *testing.T) {
			r := newServiceRig(t)
			if name == "restricted-device" {
				r.deployment.Equipment = append(r.deployment.Equipment, "/dev/dri/renderD129")
			}
			if name == "ssh" {
				r.peer.Protocol, r.peer.Process = "", "protected"
				r.peer.Local, r.peer.Node, r.peer.SSHHost, r.peer.Class = false, false, "alias", "spot"
				r.deployment.Expected = r.peer
			}
			var source fleetinstall.EndpointSource = r.reader.Endpoint
			ep, identity, err := source(t.Context(), serviceName)
			if err != nil || identity != r.peer.ServiceIdentity || ep.Node != r.peer.Node ||
				ep.SSHHost != r.peer.SSHHost ||
				!fleetinventory.Pinned(ep.Host) ||
				ep.Host.LaunchedClass != r.peer.Class {
				t.Fatalf("controller binding: %v", err)
			}
			if !slices.Equal(ep.Host.DeviceIDs, []string{serviceDevice}) || len(ep.Policy.Devices) != 1 ||
				!slices.Equal(ep.Policy.Devices[serviceDevice], []string{serviceNode}) {
				t.Fatal("equipment escaped scope")
			}
			r.reader.Root = privateRoot(t)
			local, err := r.reader.Bind(t.Context(), serviceName)
			if err != nil {
				t.Fatal(err)
			}
			var measure fleetinstall.Measurement = local
			host, _, err := measure.Installed(t.Context())
			if err != nil || !fleetinventory.SameBinding(ep.Host, host) {
				t.Fatal("local installation disagrees")
			}
			sample, err := measure.Sample(t.Context())
			obs := sample.Observation
			if err != nil || obs.Mapping != host.Mapping || len(obs.Devices) != 1 || obs.Devices[0].ICD != "driver" ||
				len(obs.Heaps) != 1 || obs.Heaps[0].Kind != fleet.HeapShared || *obs.Heaps[0].LimitBytes != 8192 ||
				*obs.Limits.CPUCores != 0.5 || obs.Free.RAMBytes != nil {
				t.Fatalf("live limits or device lost: %v", err)
			}
			r.live["boot"] = "different"
			if _, err = measure.Sample(t.Context()); err == nil {
				t.Fatal("used changed live boot")
			}
			if name == "restricted-device" {
				r.live["boot"] = "boot"
				r.deployment.RenderNodes = nil
				if _, ok := local.Peer(); ok {
					t.Fatal("withdrawn workload grant still bound")
				}
				r.peer.Revision = "cpu"
				r.deployment.Expected = r.peer
				cpu, _, readErr := r.reader.Endpoint(t.Context(), serviceName)
				if readErr != nil || len(cpu.Host.DeviceIDs) != 0 || len(cpu.Policy.Devices) != 0 {
					t.Fatal("CPU workload inherited equipment")
				}
				r.contacts(t, 5, 5)
				return
			}
			r.contacts(t, 4, 4)
		})
	}
	for _, tc := range []struct {
		name                string
		change              func(*serviceRig)
		reads, observations int
	}{
		{"changed-boot", func(r *serviceRig) { r.live["boot"] = "other" }, 1, 1},
		{"changed-incarnation", func(r *serviceRig) { r.peer.Incarnation = "other" }, 0, 0},
		{"ssh-substitution", func(r *serviceRig) {
			r.peer.Protocol, r.peer.Process = "", "protected"
			r.peer.Node, r.peer.Local, r.peer.SSHHost = false, false, "alias"
			r.deployment.Expected = r.peer
			r.peer.Principal = "other"
		}, 0, 0},
		{"launched-node", func(r *serviceRig) {
			r.peer.Local, r.peer.SSHHost, r.peer.Class = false, "alias", "spot"
			r.deployment.Expected = r.peer
		}, 0, 0},
		{"substitution", func(r *serviceRig) { r.peer.Principal = "other" }, 0, 0},
		{"wrong-protocol", func(r *serviceRig) { r.peer.Protocol = "unsupported"; r.deployment.Expected = r.peer }, 0, 0},
		{"process", func(r *serviceRig) { r.peer.Process = "other" }, 0, 0},
		{"role", func(r *serviceRig) { r.peer.OriginPC = true }, 0, 0},
		{"outside-equipment", func(r *serviceRig) { r.deployment.Equipment = nil }, 0, 0},
		{"ineligible", func(r *serviceRig) { r.deployment.Eligible = false }, 0, 0},
		{"stale", func(r *serviceRig) { r.live["observed"] = 1 }, 1, 1},
		{"stale-service", func(r *serviceRig) { r.service["observed"] = 1 }, 1, 0},
		{"unsupported", func(r *serviceRig) { r.service["vulkan"] = strings.Replace(serviceGPU, "INTEGRATED_GPU", "CPU", 1) }, 1, 0},
		{"echo", func(r *serviceRig) { r.live["sample"] = "service" }, 1, 1},
		{"changed-machine", func(r *serviceRig) { r.live["machine"] = "replacement" }, 1, 1},
		{"changed-icd", func(r *serviceRig) {
			r.live["vulkan"] = strings.Replace(serviceGPU, "driverID = driver", "driverID = other", 1)
		}, 1, 1},
		{"changed-node", func(r *serviceRig) { r.live["nodes"] = map[string]string{serviceNode: "226:129"} }, 1, 1},
		{"controller-excluded", func(r *serviceRig) { r.reader.Controller = serviceName }, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newServiceRig(t)
			tc.change(r)
			if _, _, err := r.reader.Endpoint(t.Context(), serviceName); err == nil {
				t.Fatal("unexpected binding")
			}
			r.contacts(t, tc.reads, tc.observations)
		})
	}
	t.Run("runtime", func(t *testing.T) {
		r := newServiceRig(t)
		runtime := r.deployment.Pins
		r.reader.Runtime = func(context.Context) (fleet.ExecutionPins, error) { return runtime, nil }
		local, err := r.reader.Bind(t.Context(), serviceName)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Helper = &fleetv1.FleetComponent{Version: "other", Sha256: strings.Repeat("b", 64)}
		if _, err = local.Sample(t.Context()); err == nil {
			t.Fatal("accepted changed release")
		}
		r.contacts(t, 1, 1)
	})
	t.Run("restart", testServiceRestart)
}

func testServiceRestart(t *testing.T) {
	r := newServiceRig(t)
	original, id, err := r.reader.Endpoint(t.Context(), serviceName)
	if err != nil {
		t.Fatal(err)
	}
	restarted := newServiceRig(t)
	restarted.reader.Root = r.reader.Root
	current, _, err := restarted.reader.Endpoint(t.Context(), serviceName)
	if err != nil || !fleetinventory.SameBinding(original.Host, current.Host) {
		t.Fatal("lost binding")
	}
	restarted.service["boot"], restarted.live["boot"] = "new", "new"
	if _, _, err = restarted.reader.Endpoint(t.Context(), serviceName); err == nil {
		t.Fatal("adopted replacement")
	}
	old, err := restarted.reader.LastKnown(serviceName, id.Revision)
	if err != nil || !fleetinventory.SameBinding(old, original.Host) {
		t.Fatal("lost uncertain identity")
	}
	restarted.peer.Revision = "two"
	restarted.deployment.Expected = restarted.peer
	next, _, err := restarted.reader.Endpoint(t.Context(), serviceName)
	if err != nil || next.Host.Mapping == old.Mapping {
		t.Fatal("failed to rotate mapping")
	}
	r.contacts(t, 1, 1)
	restarted.contacts(t, 3, 3)
}
