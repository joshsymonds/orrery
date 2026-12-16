package main

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostload"
)

func TestFleetR3_Pools(t *testing.T) {
	at := poolsTestNow().Add(-90 * time.Second)
	relay, keeper := startNodeReportController(t)
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4)}
	root := nodeHealthFS(runtime.NumCPU())
	root["proc/sys/kernel/random/boot_id"] = &fstest.MapFile{Data: []byte("boot-node")}
	root["proc/stat"] = &fstest.MapFile{Data: []byte("cpu 1 0 0 1 0")}
	root["proc/vmstat"] = &fstest.MapFile{Data: []byte("oom_kill 0")}
	startNodeReportsWith(
		t,
		relay,
		clock,
		nil,
		nodeSeams{
			rootFS: root,
			now:    func() time.Time { return at },
			gpus:   func(context.Context) (hostload.GPUs, error) { return hostload.GPUs{Report: "GPU-7, 25, 100, 1"}, nil },
		},
	)
	tick := <-clock.timers
	tick.fire <- time.Time{}
	var health *fleetv1.Health
	deadline := time.After(10 * time.Second)
	for health == nil {
		select {
		case got := <-keeper.reports:
			health = got.req.GetHealth()
		case <-deadline:
			t.Fatal("no health report reached the controller within 10s")
		}
	}
	node := health.GetReadings().GetSample()
	if node.GetBootId() != "boot-node" || node.GetAvailableRamBytes() != 4096000 ||
		node.GetMissing()["busy_cores"] != "first sample" ||
		node.OomKills == nil ||
		node.Received != nil {
		t.Fatal(node)
	}
	node.Machine.MachineId = "box"
	node.Received = timestamppb.New(at.Add(5 * time.Second))
	remote := poolRemote(t)
	response := admissionQueueResponse()
	response.Hosts[0].Sample = node
	response.Hosts[0].SampledAt = node.Received.Seconds
	response.Hosts = append(
		response.Hosts,
		&v1.HostSample{Host: "edge", Read: true, Sample: remote, SampledAt: remote.Received.Seconds},
		&v1.HostSample{Host: "old", Read: true, SampledAt: at.Unix(), Cpus: 2},
	)
	out, _ := runPoolsAgainst(t, response)
	for _, want := range []string{
		`origin "node"  observed age 1m30s (stale)  received age 1m25s (stale)`,
		`busy cores unknown  available bytes 4096000  OOM kills 0`,
		`memory PSI avg10/60 some 2.5/1 full unknown/unknown`,
		`GPU "GPU-7" heap "GPU-7" shared RAM unknown  use 0.25  VRAM bytes 1048576/104857600`,
		`origin "ssh"  observed age 5s  received age 4s`,
		`machine "edge"/"i-1" boot "boot-edge"`,
		`GPU "integrated" heap "system" shared RAM true  use 0  VRAM bytes unknown/unknown`,
		`network "lan" RX/TX B/s unknown/15`,
		`TCP retransmits 7 (1/s)`,
		`reset "network.lan.rx_bytes"`,
		`missing "network.lan.rx_bytes_per_second": "counter dropped"`,
		`destination unavailable: origin and age unknown`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
		t.Log(want)
	}
}

func poolRemote(t *testing.T) *fleetv1.FleetSample {
	t.Helper()
	var linux hostload.Linux
	raw := fleet.RawSample{
		Source:   "ssh",
		Machine:  &fleetv1.FleetMachine{MachineId: "edge", Incarnation: "i-1"},
		BootID:   "boot-edge",
		Observed: poolsTestNow().Add(-7 * time.Second),
		Received: poolsTestNow().Add(-6 * time.Second),
		Files: map[string][]byte{
			"proc/net/dev":  []byte("lan: 100 0 0 0 0 0 0 0 10"),
			"proc/net/snmp": []byte("Tcp: RetransSegs\nTcp: 5"),
		},
	}
	first, err := linux.Normalize(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw.Observed = raw.Observed.Add(2 * time.Second)
	raw.Received = raw.Received.Add(2 * time.Second)
	raw.Files["proc/net/dev"] = []byte("lan: 10 0 0 0 0 0 0 0 40")
	raw.Files["proc/net/snmp"] = []byte("Tcp: RetransSegs\nTcp: 7")
	raw.Health = &fleetv1.Health{
		Readings: &fleetv1.HostReadings{
			Sample: &fleetv1.FleetSample{
				Source:   raw.Source,
				Machine:  raw.Machine,
				BootId:   raw.BootID,
				Observed: timestamppb.New(raw.Observed),
				Devices: []*fleetv1.FleetDeviceUsage{
					{
						DeviceId:    "integrated",
						HeapId:      "system",
						SharedRam:   proto.Bool(true),
						Utilization: proto.Float64(0),
					},
				},
			},
		},
	}
	sample, err := linux.Normalize(raw, first)
	if err != nil {
		t.Fatal(err)
	}
	return sample
}

// A measured run with zero GPU time can still require VRAM. Both admission
// totals and the device sample must include the AMD card, even without NVML.
func TestNodeAMDAdmission(t *testing.T) {
	t.Parallel()
	const (
		pci   = "0000:01:00.0"
		dir   = "sys/bus/pci/drivers/amdgpu/" + pci + "/"
		total = 2147483648
		used  = 36864
	)
	root := nodeHealthFS(runtime.NumCPU())
	root["proc/sys/kernel/random/boot_id"] = &fstest.MapFile{Data: []byte("boot-amd")}
	root["proc/stat"] = &fstest.MapFile{Data: []byte("cpu 1 0 0 1 0")}
	root[dir+"mem_info_vram_total"] = &fstest.MapFile{Data: []byte("2147483648\n")}
	root[dir+"mem_info_vram_used"] = &fstest.MapFile{Data: []byte("36864\n")}
	root[dir+"gpu_busy_percent"] = &fstest.MapFile{Data: []byte("0\n")}
	root[dir+"mem_info_gtt_total"] = &fstest.MapFile{Data: []byte("32479952896\n")}
	cfg := nodeConfig{seams: nodeSeams{
		rootFS: root,
		gpus:   func(context.Context) (hostload.GPUs, error) { return hostload.GPUs{}, nil },
	}}
	read := nodeReadings(cfg, "test-host", time.Now)
	result, err := read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := result.State
	if s.GPUs != 1 || s.GPUBusy != 0 || s.VRAMBytes != total || s.VRAMUsed != used {
		t.Fatalf("admission got %d GPUs, %g busy, VRAM %d/%d", s.GPUs, s.GPUBusy, s.VRAMUsed, s.VRAMBytes)
	}
	if len(s.Sample.GetDevices()) != 1 || s.Sample.GetMissing()["devices"] != "" {
		t.Fatal(s.Sample)
	}
	d := s.Sample.Devices[0]
	if !strings.Contains(d.DeviceId, pci) || d.Utilization == nil || d.GetUtilization() != 0 ||
		d.GetVramTotalBytes() != total || d.GetVramBytes() != used {
		t.Fatal(d)
	}
}
