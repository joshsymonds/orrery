package enginehost

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// gpuRunInfoScript returns the gate script that writes lines, a run info file's printf escapes included, to the file
// $ORRERY_RUN_INFO names, then waits as processRunHeldScript does.
func gpuRunInfoScript(lines string) string {
	return "printf '" + lines + "' > \"$ORRERY_RUN_INFO\"; " + processRunHeldScript
}

// gpuInt64 returns a pointer to v, for the video memory peak of an expected run.
func gpuInt64(v int64) *int64 { return &v }

// gpuHolderCost returns the cost of a holder whose scope's processes used the GPUs: 2 s of GPU time over the run, and a
// video memory peak of 1 GiB, besides the CPU time and memory of gateCostKeptHolderCost.
func gpuHolderCost() *holder.GateCost {
	cost := gateCostKeptHolderCost()
	cost.GPU = &holder.GPUUse{GPUUsec: 2_000_000, PeakVRAMBytes: 1 << 30}
	return cost
}

// TestGPURecordedOnTheProcessRun checks the GPU fields of the process run a gate that ends on its own enters: the holder
// measured its GPU use, so the run keeps GPU busy as its GPU time over its wall time, and records its video memory peak.
// The run-info file of each case replaces the holder's GPU use when it reports one with its cost, and otherwise leaves
// the run with none, or with the holder's when the run stays on the engine host.
func TestGPURecordedOnTheProcessRun(t *testing.T) {
	t.Parallel()
	t.Run("holder's GPU use is recorded", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: &holder.GateCost{
			CPUUsec: 4200, PeakBytes: 8 << 20, GPU: &holder.GPUUse{GPUUsec: 2_000_000, PeakVRAMBytes: 2 << 30},
		}})
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Cost: gateCostKeptWant(), Machine: "engine-a",
			GPU: processRunFloat(0.8), PeakVRAMBytes: gpuInt64(2 << 30),
		})
	})

	t.Run("run-info file's cost and GPU use replace the holder's", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: gpuHolderCost()})
		run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(
			`machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\ngpus=8\nvram_bytes=85899345920\n` +
				`cpu_usec=4200\npeak_bytes=8388608\ngpu_usec=1000000\npeak_vram_bytes=4294967296\n`)}
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
			Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy", MachineCPUs: 64, MachineGPUs: 8,
			MachineVRAMBytes: 85899345920, GPU: processRunFloat(0.4), PeakVRAMBytes: gpuInt64(4294967296),
		})
	})

	t.Run("run-info file with a cost and no GPU use records none", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: gpuHolderCost()})
		run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(
			`machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\ncpu_usec=4200\npeak_bytes=8388608\n`)}
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 4200, PeakBytes: 8388608},
			Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy", MachineCPUs: 64,
		})
	})

	t.Run("run-info file naming another machine records no GPU use", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: gpuHolderCost()})
		run.Argv = []string{"/bin/sh", "-c", gpuRunInfoScript(
			`machine=orrery-gate/64\ninstance=orrery-gate-rdy\ngpus=8\nvram_bytes=85899345920\n`)}
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy",
			MachineGPUs: 8, MachineVRAMBytes: 85899345920,
		})
	})
}
