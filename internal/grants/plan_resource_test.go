package grants

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// gpuReading is the read host a with 64 CPUs and 64 GiB available, and gpus GPUs with gpuBusy of them in use, and vram
// bytes of video memory with vramUsed bytes of it in use.
func gpuReading(gpus int, gpuBusy float64, vram, vramUsed uint64) HostView {
	return HostView{Host: "a", Read: true, State: HostState{
		PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 64,
		GPUs: gpus, GPUBusy: gpuBusy, VRAMBytes: vram, VRAMUsed: vramUsed,
	}}
}

// gpuExp is a measured expectation of 1 GiB peak memory and one core that keeps gpu GPUs busy and holds vram bytes of
// video memory.
func gpuExp(gpu float64, vram int64) Expectation {
	return Expectation{
		PeakBytes: 1 * gib, CPUUsec: 1_000_000, WorkUsec: 1_000_000, Measured: true, GPU: gpu, VRAMBytes: vram,
	}
}

func TestPlanResourceFreeGPUAndVRAMAreTotalLessTheLargerOfInUseAndGranted(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:    "a GPU request as large as the free GPU is granted, when the granted GPUs are more than the busy ones",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 1, 0, 0)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(2, 0)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(2, 0))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "one GPU more than the free GPU waits for gpu, when the granted GPUs are more than the busy ones",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 1, 0, 0)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(2, 0)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(2.5, 0))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitGPU, Machine: "a"}}},
		},
		{
			name:    "a GPU request as large as the free GPU is granted, when the busy GPUs are more than the granted ones",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 3, 0, 0)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(1, 0)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(1, 0))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "one GPU more than the free GPU waits for gpu, when the busy GPUs are more than the granted ones",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 3, 0, 0)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(1, 0)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(1.5, 0))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitGPU, Machine: "a"}}},
		},
		{
			name:    "a video memory request as large as the free video memory is granted, when granted is more than used",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 0, 80*gib, 10*gib)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(0, 20*gib)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 60*gib))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "one byte more than the free video memory waits for vram, when granted is more than used",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 0, 80*gib, 10*gib)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(0, 20*gib)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 60*gib+1))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM, Machine: "a"}}},
		},
		{
			name:    "a video memory request as large as the free video memory is granted, when used is more than granted",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 0, 80*gib, 50*gib)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(0, 20*gib)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 30*gib))},
			want: Decision{Grants: []Assignment{
				{Request: "r1", Members: []Member{{Host: "a", Pool: "x", Name: "x1"}}},
			}},
		},
		{
			name:    "one byte more than the free video memory waits for vram, when used is more than granted",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(4, 0, 80*gib, 50*gib)},
			running: []Running{{Grant: runGrant, Machine: "a", Expected: gpuExp(0, 20*gib)}},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 30*gib+1))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM, Machine: "a"}}},
		},
	})
}

func TestPlanResourceGPURequestPlacedOnlyWhereAGPUIsFree(t *testing.T) {
	hosts := []HostView{
		{Host: "a", Read: true, State: HostState{
			PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 64,
		}},
		{Host: "vermissian", Read: true, State: HostState{
			PressureRead: true, MemTotal: 64 * gib, MemAvailable: 64 * gib, CPUs: 32, GPUs: 2, GPUBusy: 2,
		}},
	}
	machines := []MachineSize{{Machine: "gnomon", CPUs: 16, MemBytes: 64 * gib, GPUs: 4}}
	candidates := []Candidate{requestingCandidate(), fixedCandidate(), gnomonCandidate()}
	runAdmitCases(t, []admitCase{
		{
			name:     "a free GPU is not placement authority",
			pools:    placePool(),
			hosts:    hosts,
			machines: machines,
			waiting:  []Waiting{placeRequest("r1", gpuExp(1, 0), candidates...)},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitPlacement}}},
		},
		{
			name:     "a GPU request no machine has the GPUs for is refused, naming what each machine provides",
			pools:    placePool(),
			hosts:    hosts,
			machines: machines,
			waiting:  []Waiting{placeRequest("r1", gpuExp(5, 0), candidates...)},
			want: Decision{Refused: []Refusal{{Request: "r1", Reason: "it requires cores 1, memory 1 GiB, GPUs 5 and " +
				"VRAM 0 bytes, and no machine it may run on provides that in total: a provides cores 64, memory 64 GiB, " +
				"GPUs 0 and VRAM 0 bytes; vermissian provides cores 32, memory 64 GiB, GPUs 2 and VRAM 0 bytes; gnomon " +
				"provides cores 16, memory 64 GiB, GPUs 4 and VRAM 0 bytes"}}},
		},
	})
	rig := placementRig(t, hosts, machines)
	inv := &rig.inventory.Inventory
	for i := 1; i < len(inv.Hosts); i++ {
		host := &inv.Hosts[i]
		sample := &inv.Facts.Machines[i]
		host.DeviceIDs = []string{"gpu"}
		sample.Devices = []fleet.Device{{ID: "gpu", Freshness: sample.Freshness}}
		route := rig.inventory.Routes[host.Name]
		route.DeviceIDs = host.DeviceIDs
		rig.inventory.Routes[host.Name] = route
	}
	req := placementRequest(rig, "gpu", gpuExp(1, 0))
	req.Fleet.Binding.Minimum.GPUCount = new(int64(1))
	c := rig.queue(t, req)
	page := rig.board(t)
	item := page.Waiting[0]
	requireFinding(t, item.Findings, "insufficient", "minimum.gpu_count")
	if len(item.Eligible) != 2 {
		t.Fatalf("only fixed (busy) and gnomon (free) have GPUs: %+v", item)
	}
	for _, offer := range item.Eligible {
		free, ok := map[string]int64{placeFixed: 0, "gnomon": 4}[offer.Placement.RouteID]
		if !ok || offer.Free.GPUCount == nil || *offer.Free.GPUCount != free {
			t.Fatalf("GPU evidence: %+v", offer)
		}
	}
	selectedGrant(t, rig, c, "gpu", "gnomon")
}

func TestPlanResourceVRAMRequestRefusedWithoutRoom(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:    "a video memory request on a machine with no video memory is refused, naming the machine's video memory",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(0, 0, 0, 0)},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 1*gib))},
			want: Decision{Refused: []Refusal{{Request: "r1", Reason: "it requires cores 1, memory 1 GiB, GPUs 0 and " +
				"VRAM 1 GiB, and no machine it may run on provides that in total: a provides cores 64, memory 64 GiB, " +
				"GPUs 0 and VRAM 0 bytes"}}},
		},
		{
			name:    "a video memory request beyond the video memory free waits for vram",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(2, 0, 16*gib, 12*gib)},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 8*gib))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM, Machine: "a"}}},
		},
	})
}
