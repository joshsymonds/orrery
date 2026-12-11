package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// stallUsec returns a pointer to v, for the longest stall or held time of an expected run.
func stallUsec(v int64) *int64 { return &v }

// longestStallHolderCost returns the cost of a holder whose exit record measured a longest stall of 7 ms and a held time
// of 9 ms, besides the CPU time and memory of gateCostKeptHolderCost.
func longestStallHolderCost() *holder.GateCost {
	cost := gateCostKeptHolderCost()
	cost.LongestStallUsec = stallUsec(7_000)
	cost.HeldUsec = stallUsec(9_000)
	return cost
}

// enterLongestStallRun runs run under req, on a clock the test reads, and returns that clock and the process runs the
// gate entered in the ledger.
func enterLongestStallRun(t *testing.T, run gateRun, req grants.Request) (*processRunClock, []store.ProcessRun) {
	t.Helper()
	clock := newProcessRunClock()
	ledger := &costLedgerFake{}
	run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
	if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
		t.Fatalf("runGrantedGate: %v", err)
	}
	return clock, ledger.runs
}

// TestLongestStallStoredFromTheExitRecord checks the longest stall and the held time of the process run a gate that ends
// on its own enters, with the grant it ran under: a record that measured both keeps both, and one that measured neither
// keeps neither.
func TestLongestStallStoredFromTheExitRecord(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cost  *holder.GateCost
		stall *int64
		held  *int64
	}{
		{
			name:  "record with a longest stall and a held time",
			cost:  longestStallHolderCost(),
			stall: stallUsec(7_000),
			held:  stallUsec(9_000),
		},
		{name: "record with neither", cost: gateCostKeptHolderCost()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: tc.cost})
			req := costLedgerRequest(grants.KindCapture, run.Argv)
			req.Host = "engine-a"
			clock, runs := enterLongestStallRun(t, run, req)
			requireProcessRun(t, runs, store.ProcessRun{
				Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv,
				Workspace: run.Dir, Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000,
				Exit: processRunInt(0), Killed: processRunBool(false), Cost: gateCostKeptWant(),
				Machine: "engine-a", Grant: "grant-1", LongestStallUsec: tc.stall, HeldUsec: tc.held,
			})
		})
	}
}

// TestLongestStallStoredKeptWhenRunInfoReplacesCost checks the process run of a gate whose run-info file replaces the
// holder's cost, or names another machine and gives no cost: each keeps the longest stall of the exit record and loses
// its held time, which was measured for the holder's run and not for the file's.
func TestLongestStallStoredKeptWhenRunInfoReplacesCost(t *testing.T) {
	t.Parallel()
	t.Run("run info replaces the cost", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: longestStallHolderCost()})
		run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(
			`machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\ncpu_usec=4200\npeak_bytes=8388608\n`)}
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock, runs := enterLongestStallRun(t, run, req)
		requireProcessRun(t, runs, store.ProcessRun{
			Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
			Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy", MachineCPUs: 64, Grant: "grant-1",
			LongestStallUsec: stallUsec(7_000),
		})
	})

	t.Run("run info names another machine and gives no cost", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: longestStallHolderCost()})
		run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(
			`machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\n`)}
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock, runs := enterLongestStallRun(t, run, req)
		requireProcessRun(t, runs, store.ProcessRun{
			Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy",
			MachineCPUs: 64, Grant: "grant-1", LongestStallUsec: stallUsec(7_000),
		})
	})
}
