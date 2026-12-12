package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestHeldTimeRunInfoHeldUsecStored checks that a gate whose run-info file gives a cost stores the file's held time,
// not the holder's: the holder's exit record measured 9 ms held, and the file gives 750 ms with its cost.
func TestHeldTimeRunInfoHeldUsecStored(t *testing.T) {
	t.Parallel()
	cost := gateCostKeptHolderCost()
	cost.HeldUsec = stallUsec(9_000)
	run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: cost})
	lines := `machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\n` +
		`cpu_usec=4200\npeak_bytes=8388608\nheld_usec=750000\n`
	run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(lines)}
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	req.Host = "engine-a"
	clock, runs := enterLongestStallRun(t, run, req)
	requireProcessRun(t, runs, store.ProcessRun{
		Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
		Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
		Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
		Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy", MachineCPUs: 64, Grant: "grant-1",
		HeldUsec: stallUsec(750_000),
	})
}

// TestHeldTimeRunInfoCostWithoutHeldStoresNone checks that a gate whose run-info file gives a cost but no held_usec
// stores no held time, even though the holder's exit record measured 9 ms held. Its longest stall is the holder's.
func TestHeldTimeRunInfoCostWithoutHeldStoresNone(t *testing.T) {
	t.Parallel()
	run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: longestStallHolderCost()})
	run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(`cpu_usec=4200\npeak_bytes=8388608\n`)}
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	req.Host = "engine-a"
	clock, runs := enterLongestStallRun(t, run, req)
	requireProcessRun(t, runs, store.ProcessRun{
		Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
		Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
		Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
		Machine: "engine-a", Grant: "grant-1", LongestStallUsec: stallUsec(7_000),
	})
}

// TestHeldTimeSentRunKeepsLongestStall checks that a sent run whose run-info file replaces its cost keeps the longest
// stall of its exit record, while its held time is the file's.
func TestHeldTimeSentRunKeepsLongestStall(t *testing.T) {
	t.Parallel()
	run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: longestStallHolderCost()})
	lines := `machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\n` +
		`cpu_usec=4200\npeak_bytes=8388608\nheld_usec=750000\n`
	run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(lines)}
	req := costLedgerRequest(grants.KindCapture, run.Argv)
	req.Host = "engine-a"
	clock, runs := enterLongestStallRun(t, run, req)
	requireProcessRun(t, runs, store.ProcessRun{
		Kind: store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
		Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
		Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
		Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy", MachineCPUs: 64, Grant: "grant-1",
		LongestStallUsec: stallUsec(7_000), HeldUsec: stallUsec(750_000),
	})
}
