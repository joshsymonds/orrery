package main

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// gateSizePtr returns a pointer to a copy of v.
func gateSizePtr[T any](v T) *T {
	return &v
}

// TestGateExpectResourceCarriesGPUVRAMAndInstance checks that the expectation a gate is sized with carries the GPU and
// video memory of its runs and the instance of its newest run. The GPU is that of the run with the most cores, the
// video memory the largest of the runs, and the instance the one the newest run ran on.
func TestGateExpectResourceCarriesGPUVRAMAndInstance(t *testing.T) {
	t.Parallel()
	t.Run("a measured gate carries its runs' GPU and video memory and its newest run's instance", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "gpu-check"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, RunUsec: 3_000_000, MachineInstance: "i-1",
			Cost: &store.GateCost{CPUUsec: 2_000_000, PeakBytes: 200}, GPU: gateSizePtr(1.0),
			PeakVRAMBytes: gateSizePtr[int64](1 << 30),
		}, 100)
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, RunUsec: 8_000_000, MachineInstance: "i-2",
			Cost: &store.GateCost{CPUUsec: 9_000_000, PeakBytes: 900}, GPU: gateSizePtr(0.5),
			PeakVRAMBytes: gateSizePtr[int64](512 << 20),
		}, 200)
		wantGateSize(t, st, "T1", argv, grants.Expectation{
			PeakBytes: 900, CPUUsec: 9_000_000, RunUsec: 8_000_000, Measured: true, Machine: "vermissian",
			GPU: 0.5, VRAMBytes: 1 << 30, Instance: "i-2",
		})
	})
	t.Run("an unmeasured gate carries its newest run's instance, not a machine it did not record", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "gpu-check"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, RunUsec: 3_000_000, MachineInstance: "i-3",
		}, 100)
		wantGateSize(t, st, "T1", argv, grants.Expectation{Instance: "i-3"})
	})
}
