package enginehost

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/store"
)

// reportedCostBoxScript writes a box run's machine information to the file $ORRERY_RUN_INFO names, with the run's own
// run time, its scope's CPU time and memory peak, and the box's CPUs and memory, then waits as processRunHeldScript does.
const reportedCostBoxScript = `printf 'machine=orrery-gate/64\ninstance=orrery-gate-rdy\nload_start=12.5\nrun_usec=1234000\n` +
	`cpu_usec=9000\npeak_bytes=4096\ncpus=64\nmem_bytes=1048576\nload_end=40\n' > "$ORRERY_RUN_INFO"; ` +
	processRunHeldScript

// reportedCostNoCostScript writes a box run's machine and run time to the file $ORRERY_RUN_INFO names, with no cost, then
// waits as processRunHeldScript does.
const reportedCostNoCostScript = `printf 'machine=orrery-gate/64\ninstance=orrery-gate-rdy\nrun_usec=1234000\n' > "$ORRERY_RUN_INFO"; ` +
	processRunHeldScript

// reportedCostSizeScript writes a box run's machine, with the box's CPUs and memory, to the file $ORRERY_RUN_INFO names,
// with no cost, then waits as processRunHeldScript does.
const reportedCostSizeScript = `printf 'machine=orrery-gate/64\ninstance=orrery-gate-rdy\ncpus=64\nmem_bytes=1048576\n' > "$ORRERY_RUN_INFO"; ` +
	processRunHeldScript

// timedGrantPools is a PoolCommands that grants each request as fakeGatePools does, with the grant's queued and granted
// times set to queued and granted. The stock fake's grants carry no times.
type timedGrantPools struct {
	*fakeGatePools
	queued  time.Time
	granted time.Time
}

// Acquire implements PoolCommands: it runs the stock fake's Acquire, and stamps each grant it sends with the times.
func (p timedGrantPools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	return p.fakeGatePools.Acquire(ctx, req, func(ev grants.Event) error {
		if ev.Grant != nil {
			grant := *ev.Grant
			grant.QueuedAt, grant.GrantedAt = p.queued, p.granted
			ev.Grant = &grant
		}
		return send(ev)
	})
}

// TestReportedCost checks what a box run's reported machine information does to the cost, the work and the machine size
// of the process run the gate's end enters in the ledger.
func TestReportedCost(t *testing.T) {
	t.Parallel()
	t.Run("a box run reporting a cost records it, with its run time as work", func(t *testing.T) {
		t.Parallel()
		host := costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost()}
		run := costLedgerHeldGate(t, host)
		run.Argv = []string{"/bin/sh", "-c", reportedCostBoxScript}
		req := costLedgerRequest(grants.KindStepGate, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunStepGate, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Cost: &store.GateCost{CPUUsec: 9000, PeakBytes: 4096},
			WorkUsec: 1_234_000, Machine: "orrery-gate/64", MachineInstance: "orrery-gate-rdy",
			MachineLoadStart: processRunFloat(12.5), MachineLoadEnd: processRunFloat(40),
			MachineCPUs: 64, MachineMemBytes: 1 << 20,
		})
	})

	t.Run("a box run reporting no cost records no cost", func(t *testing.T) {
		t.Parallel()
		host := costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost()}
		run := costLedgerHeldGate(t, host)
		run.Argv = []string{"/bin/sh", "-c", reportedCostNoCostScript}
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
		})
	})

	t.Run("reported cpus and mem_bytes passed on in the entry", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
		run.Argv = []string{"/bin/sh", "-c", reportedCostSizeScript}
		req := costLedgerRequest(grants.KindNodeCheck, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant:           "grant-1",
			Kind:            store.ProcessRunNodeCheck,
			Repository:      "orrery",
			Host:            "engine-a",
			Argv:            run.Argv,
			Workspace:       run.Dir,
			Started:         clock.launched,
			Ended:           clock.ended,
			RunUsec:         2_500_000,
			Exit:            processRunInt(0),
			Killed:          processRunBool(false),
			Machine:         "orrery-gate/64",
			MachineInstance: "orrery-gate-rdy",
			MachineCPUs:     64,
			MachineMemBytes: 1 << 20,
		})
	})
}

// TestRunQueuedRecordedFromItsGrant checks that the process run a gate enters carries the queued and granted times of the
// grant the gate ran under: a fresh gate its grant's own times, and a re-adopted gate its granted time from the grant's
// start, with no queued time.
func TestRunQueuedRecordedFromItsGrant(t *testing.T) {
	t.Parallel()
	t.Run("fresh gate records its grant's queued and granted times", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
		req := costLedgerRequest(grants.KindStepGate, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		queued := clock.queued
		granted := queued.Add(5 * time.Second)
		pools := timedGrantPools{fakeGatePools: &fakeGatePools{}, queued: queued, granted: granted}
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), pools, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		if len(ledger.runs) != 1 {
			t.Fatalf("process runs entered = %d, want 1", len(ledger.runs))
		}
		got := ledger.runs[0]
		if !got.QueuedAt.Equal(queued) {
			t.Errorf("QueuedAt = %v, want the grant's %v", got.QueuedAt, queued)
		}
		if !got.GrantedAt.Equal(granted) {
			t.Errorf("GrantedAt = %v, want the grant's %v", got.GrantedAt, granted)
		}
	})

	t.Run("re-adopted gate records its granted time with no queued time", func(t *testing.T) {
		t.Parallel()
		stateDir := gateShortStateDir(t)
		name := "queued-readopt"
		exit := holder.Exit{Reason: holder.ReasonExited, Code: 0}
		costLedgerEndedHolder(t, stateDir, name, exit)
		argv := []string{"/bin/sh", "-c", "exit 0"}
		req := costLedgerRequest(grants.KindCapture, argv)
		clock := newProcessRunClock()
		granted := clock.queued.Add(3 * time.Second)
		ledger := &costLedgerFake{granted: map[string]time.Time{"grant-1": granted}}
		ends := func() time.Time { return clock.ended }
		run := gateRun{
			Host: gateTestHost(), Argv: argv, Dir: t.TempDir(), Limit: time.Minute, Name: name,
			StateDir: stateDir, Environ: gateEnv(), Ledger: gateLedger{ledger: ledger, now: ends},
		}
		if _, err := readoptGrantedGate(t.Context(), &fakeGatePools{}, req, run, "grant-1"); err != nil {
			t.Fatalf("readoptGrantedGate: %v", err)
		}
		if len(ledger.runs) != 1 {
			t.Fatalf("process runs entered = %d, want 1", len(ledger.runs))
		}
		got := ledger.runs[0]
		if !got.GrantedAt.Equal(granted) {
			t.Errorf("GrantedAt = %v, want the grant's start %v", got.GrantedAt, granted)
		}
		if !got.QueuedAt.IsZero() {
			t.Errorf("QueuedAt = %v, want none for a re-adopted gate", got.QueuedAt)
		}
		if !got.Started.Equal(granted) {
			t.Errorf("Started = %v, want the grant's start %v", got.Started, granted)
		}
	})
}
