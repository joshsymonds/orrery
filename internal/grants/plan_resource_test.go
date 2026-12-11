package grants

import "testing"

// gpuReading is the read host a with 64 CPUs and 64 GiB available, and gpus GPUs with gpuBusy of them in use, and vram
// bytes of video memory with vramUsed bytes of it in use.
func gpuReading(gpus int, gpuBusy float64, vram, vramUsed uint64) HostView {
	return HostView{Host: "a", Read: true, State: HostState{
		PressureRead: true, MemAvailable: 64 * gib, CPUs: 64,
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
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitGPU}}},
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
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitGPU}}},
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
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM}}},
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
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM}}},
		},
	})
}

func TestPlanResourceGPURequestPlacedOnlyWhereAGPUIsFree(t *testing.T) {
	hosts := []HostView{
		{Host: "a", Read: true, State: HostState{PressureRead: true, MemAvailable: 64 * gib, CPUs: 64}},
		{Host: "vermissian", Read: true, State: HostState{
			PressureRead: true, MemAvailable: 64 * gib, CPUs: 32, GPUs: 2, GPUBusy: 2,
		}},
	}
	machines := []MachineSize{{Machine: "gnomon", CPUs: 16, MemBytes: 64 * gib, GPUs: 4}}
	candidates := []Candidate{requestingCandidate(), fixedCandidate(), gnomonCandidate()}
	runAdmitCases(t, []admitCase{
		{
			name:     "a GPU request is placed on the instance with a GPU free, past the requesting host with more cores",
			pools:    placePool(),
			hosts:    hosts,
			machines: machines,
			waiting:  []Waiting{placeRequest("r1", gpuExp(1, 0), candidates...)},
			want:     Decision{Grants: []Assignment{placedGrant("r1", "x1", gnomonCandidate())}},
		},
		{
			name:     "a GPU request no machine has the GPUs free for waits for gpu",
			pools:    placePool(),
			hosts:    hosts,
			machines: machines,
			waiting:  []Waiting{placeRequest("r1", gpuExp(5, 0), candidates...)},
			want:     Decision{Waits: []Wait{{Request: "r1", Reason: WaitGPU}}},
		},
	})
}

func TestPlanResourceVRAMRequestRefusedWithoutRoom(t *testing.T) {
	runAdmitCases(t, []admitCase{
		{
			name:    "a video memory request on a machine with no video memory waits for vram",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(0, 0, 0, 0)},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 1*gib))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM}}},
		},
		{
			name:    "a video memory request beyond the video memory free waits for vram",
			pools:   placePool(),
			hosts:   []HostView{gpuReading(2, 0, 16*gib, 12*gib)},
			waiting: []Waiting{placeRequest("r1", gpuExp(0, 8*gib))},
			want:    Decision{Waits: []Wait{{Request: "r1", Reason: WaitVRAM}}},
		},
	})
}
