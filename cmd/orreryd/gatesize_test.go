package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// gateSizeProject is the project the gate size tests record their runs in and size their gates for.
const gateSizeProject = "orrery"

// gateSizeEpic is the epic whose gates the gate size tests size.
const gateSizeEpic = "orrery-1/fit"

// gateSizeStore returns a new store under t.TempDir(), closed when the test ends.
func gateSizeStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return st
}

// gateSizeRun records run in st as a step gate of gateSizeProject that vermissian ran, was not killed, and ended offset
// seconds after a fixed time. A run that names no held time held none of its time.
func gateSizeRun(t *testing.T, st *store.Store, run store.ProcessRun, offset int64) {
	t.Helper()
	killed := false
	run.Kind, run.Repository, run.Host, run.Killed = store.ProcessRunStepGate, gateSizeProject, "vermissian", &killed
	run.Ended = time.Unix(1_800_000_000+offset, 0)
	idle := 50.0
	run.HostLoadStart, run.HostLoadEnd = &idle, &idle
	if run.HeldUsec == nil {
		run.HeldUsec = gateSizePtr[int64](0)
	}
	if _, err := st.RecordProcessRun(t.Context(), run); err != nil {
		t.Fatalf("RecordProcessRun %v: %v", run.Argv, err)
	}
}

// wantGateSize fails the test unless the broker's Expect over st expects want of the step gate argv of task in
// gateSizeEpic.
func wantGateSize(t *testing.T, st *store.Store, task string, argv []string, want grants.Expectation) {
	t.Helper()
	got, err := gateExpect(st)(t.Context(), gateSizeProject, gateSizeEpic, task, grants.KindStepGate, argv)
	if err != nil {
		t.Fatalf("expectation of %v for task %q: %v", argv, task, err)
	}
	if got != want {
		t.Errorf("expectation of %v for task %q = %+v, want %+v", argv, task, got, want)
	}
}

// TestSizeOfGateFromItsTaskRun checks the size orreryd gives the broker for a gate, read from the store's process runs.
func TestSizeOfGateFromItsTaskRun(t *testing.T) {
	t.Parallel()
	t.Run("two tasks running one argv are each sized from their own run", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "check-changed"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, RunUsec: 3_000_000,
			Cost: &store.GateCost{CPUUsec: 2_000_000, PeakBytes: 200},
		}, 100)
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T2", Argv: argv, RunUsec: 8_000_000,
			Cost: &store.GateCost{CPUUsec: 9_000_000, PeakBytes: 900},
		}, 200)
		wantGateSize(t, st, "T1", argv, grants.Expectation{
			PeakBytes: 200, CPUUsec: 2_000_000, RunUsec: 3_000_000, Measured: true, Machine: "vermissian",
		})
		wantGateSize(t, st, "T2", argv, grants.Expectation{
			PeakBytes: 900, CPUUsec: 9_000_000, RunUsec: 8_000_000, Measured: true, Machine: "vermissian",
		})
	})

	t.Run("a box run recorded before this release gives no size and names its machine", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "remote-check"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, Machine: "orrery-gate/64", RunUsec: 6_000_000,
			Cost: &store.GateCost{CPUUsec: 4_000_000, PeakBytes: 400},
		}, 100)
		wantGateSize(t, st, "T1", argv, grants.Expectation{Machine: "orrery-gate"})
		wantGateSize(t, st, "T2", argv, grants.Expectation{Machine: "orrery-gate"})
	})

	t.Run("a box run's work and machine are mapped, and its cores are its CPU time over its work", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "remote-check"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: gateSizeEpic, Task: "T1", Argv: argv, Machine: "orrery-gate/64", RunUsec: 60_000_000,
			WorkUsec: 20_000_000, Cost: &store.GateCost{CPUUsec: 480_000_000, PeakBytes: 400},
		}, 100)
		want := grants.Expectation{
			PeakBytes: 400, CPUUsec: 480_000_000, RunUsec: 60_000_000, WorkUsec: 20_000_000, Measured: true,
			Machine: "orrery-gate",
		}
		wantGateSize(t, st, "T1", argv, want)
		if got := want.Cores(); got != 24 {
			t.Errorf("cores of %+v = %v, want 24", want, got)
		}
	})

	t.Run("a task with no measured run of its own is sized from its project's latest", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		argv := []string{"just", "remote-check"}
		gateSizeRun(t, st, store.ProcessRun{
			Epic: "orrery-1/earlier", Task: "T4", Argv: argv, Machine: "orrery-gate/64", RunUsec: 60_000_000,
			WorkUsec: 20_000_000, Cost: &store.GateCost{CPUUsec: 480_000_000, PeakBytes: 400},
		}, 100)
		wantGateSize(t, st, "T1", argv, grants.Expectation{
			PeakBytes: 400, CPUUsec: 480_000_000, RunUsec: 60_000_000, WorkUsec: 20_000_000, Measured: true,
			Machine: "orrery-gate",
		})
	})

	t.Run("a command never run has no size and no machine", func(t *testing.T) {
		t.Parallel()
		st := gateSizeStore(t)
		wantGateSize(t, st, "T1", []string{"just", "check"}, grants.Expectation{})
	})
}
