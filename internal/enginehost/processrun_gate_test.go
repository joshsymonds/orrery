package enginehost

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// processRunHeldScript waits until $RELEASE exists, then exits 0. A gate that runs it is held until the test releases it.
const processRunHeldScript = `until [ -e "$RELEASE" ]; do sleep 0.01; done; exit 0`

// processRunInfoScript writes the machine information of a gate's run to the file $ORRERY_RUN_INFO names, then waits as
// processRunHeldScript does.
const processRunInfoScript = `printf 'machine=orrery-gate/64\ninstance=orrery-gate-rdy\nload_start=12.5\nload_end=40\n' > "$ORRERY_RUN_INFO"; ` +
	processRunHeldScript

// programHost is a Host whose launches run processRunHeldScript in place of the program a gate names. It runs a gate
// that names orrery's own release step, which the test binary cannot run.
type programHost struct {
	hostexec.Host
}

// Launch launches the gate on the Host it wraps, with the shell script in place of the gate's program.
func (h programHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	cfg.Path = "/bin/sh"
	cfg.Args = []string{"-c", processRunHeldScript}
	return h.Host.Launch(ctx, cfg)
}

// processRunLoads is a load func that returns its loads in turn, one for each read, and records the host of each read.
// Its reads run on the test's goroutine, where a gate's start and end are read. err, when not nil, is what each read
// returns in place of a load.
type processRunLoads struct {
	loads []float64
	err   error
	hosts []string
}

// read is the load func of a gateLedger for the fake.
func (f *processRunLoads) read(_ context.Context, host string) (node.Load, error) {
	f.hosts = append(f.hosts, host)
	if f.err != nil {
		return node.Load{}, f.err
	}
	if len(f.loads) == 0 {
		return node.Load{}, errors.New("processRunLoads: no load left")
	}
	load := f.loads[0]
	f.loads = f.loads[1:]
	return node.Load{LoadPercent: load}, nil
}

// processRunClock is the fake clock a gate test runs on. It reads queued until the gate's grant holds, launched as the
// gate launches, and ended once the gate is attached and running. Its times are fixed, so a test reads no real time.
type processRunClock struct {
	queued, launched, ended time.Time
	now                     time.Time
}

// newProcessRunClock returns a clock that reads its queued time first.
func newProcessRunClock() *processRunClock {
	queued := time.Unix(1700000000, 0)
	launched := queued.Add(10 * time.Second)
	return &processRunClock{
		queued:   queued,
		launched: launched,
		ended:    launched.Add(2*time.Second + 500*time.Millisecond),
		now:      queued,
	}
}

// timed sets run's hooks so the clock reads launched as the gate launches and ended once it is running, and returns the
// clock's reader, which is the ledger's clock.
func (c *processRunClock) timed(run *gateRun) func() time.Time {
	run.Started = func(context.Context, string, string) error {
		c.now = c.launched
		return nil
	}
	launched := run.launched
	run.launched = func() {
		launched()
		c.now = c.ended
	}
	return func() time.Time { return c.now }
}

// processRunInt returns a pointer to v, for the exit of an expected run.
func processRunInt(v int) *int { return &v }

// processRunBool returns a pointer to v, for the killed flag of an expected run.
func processRunBool(v bool) *bool { return &v }

// processRunFloat returns a pointer to v, for a load of an expected run.
func processRunFloat(v float64) *float64 { return &v }

// requireProcessRun fails unless runs holds exactly one process run, and it is want. The start and end are compared as
// instants, and the rest of the run as a whole.
func requireProcessRun(t *testing.T, runs []store.ProcessRun, want store.ProcessRun) {
	t.Helper()
	if len(runs) != 1 {
		t.Fatalf("process runs entered = %d, want 1", len(runs))
	}
	got := runs[0]
	if !got.Started.Equal(want.Started) || !got.Ended.Equal(want.Ended) {
		t.Errorf("run from %v to %v, want from %v to %v", got.Started, got.Ended, want.Started, want.Ended)
	}
	got.Started, got.Ended = time.Time{}, time.Time{}
	want.Started, want.Ended = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("process run = %+v, want %+v", got, want)
	}
}

// TestProcessRunRecordedGate checks the process run a gate that ends on its own enters in the ledger: each field the
// gate's identity, request, clock, exit, cost, loads and machine supplies, whatever kind of gate it is.
func TestProcessRunRecordedGate(t *testing.T) {
	t.Parallel()
	t.Run("measured gate's run carries every field", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost()})
		req := costLedgerRequest(grants.KindStepGate, run.Argv)
		req.Epic = "epic-1"
		req.Host = "engine-a"
		run.Run = store.ProcessRun{
			Task: "task-1", Step: "step-1", Gate: "gate-1", Round: 3, Revision: "rev-1", Output: "output/1",
		}
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
		if err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		if result.Run != 1 {
			t.Errorf("result Run = %d, want the id of the run entered, 1", result.Run)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunStepGate, Repository: "orrery", Epic: "epic-1", Task: "task-1", Step: "step-1",
			Gate: "gate-1", Round: 3, Host: "engine-a", Argv: run.Argv, Workspace: run.Dir, Revision: "rev-1",
			Output: "output/1", Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000,
			Exit: processRunInt(0), Killed: processRunBool(false), Cost: gateCostKeptWant(), Machine: "engine-a",
		})
	})

	t.Run("host load at start and end comes from the load func", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		loads := &processRunLoads{loads: []float64{25, 75}}
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, load: loads.read, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Machine: "engine-a",
			HostLoadStart: processRunFloat(25), HostLoadEnd: processRunFloat(75),
		})
		if want := []string{"engine-a", "engine-a"}; !reflect.DeepEqual(loads.hosts, want) {
			t.Errorf("load read for hosts %v, want %v", loads.hosts, want)
		}
	})

	t.Run("failed host load read is logged and leaves the load nil", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
		req := costLedgerRequest(grants.KindCapture, run.Argv)
		req.Host = "engine-a"
		loads := &processRunLoads{err: errors.New("load unavailable")}
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		var logs bytes.Buffer
		run.Ledger = gateLedger{
			ledger: ledger, load: loads.read, logger: slog.New(slog.NewTextHandler(&logs, nil)),
			now: clock.timed(&run),
		}
		result, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run)
		if err != nil {
			t.Fatalf("runGrantedGate with a failed load read: %v", err)
		}
		if result.Run != 1 {
			t.Errorf("result Run = %d, want the run entered, 1", result.Run)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant: "grant-1",
			Kind:  store.ProcessRunCapture, Repository: "orrery", Host: "engine-a", Argv: run.Argv, Workspace: run.Dir,
			Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000, Exit: processRunInt(0),
			Killed: processRunBool(false), Machine: "engine-a",
		})
		if !strings.Contains(logs.String(), "gate host load not read") {
			t.Errorf("log = %q, want the failed load read logged", logs.String())
		}
	})

	t.Run("machine and loads from the run's run-info file", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
		run.Argv = []string{"/bin/sh", "-c", processRunInfoScript}
		req := costLedgerRequest(grants.KindNodeCheck, run.Argv)
		req.Host = "engine-a"
		clock := newProcessRunClock()
		ledger := &costLedgerFake{}
		run.Ledger = gateLedger{ledger: ledger, now: clock.timed(&run)}
		if _, err := runGrantedGate(t.Context(), &fakeGatePools{}, req, run); err != nil {
			t.Fatalf("runGrantedGate: %v", err)
		}
		requireProcessRun(t, ledger.runs, store.ProcessRun{
			Grant:            "grant-1",
			Kind:             store.ProcessRunNodeCheck,
			Repository:       "orrery",
			Host:             "engine-a",
			Argv:             run.Argv,
			Workspace:        run.Dir,
			Started:          clock.launched,
			Ended:            clock.ended,
			RunUsec:          2_500_000,
			Exit:             processRunInt(0),
			Killed:           processRunBool(false),
			Machine:          "orrery-gate/64",
			MachineInstance:  "orrery-gate-rdy",
			MachineLoadStart: processRunFloat(12.5),
			MachineLoadEnd:   processRunFloat(40),
		})
	})

	t.Run("engine host is the machine when no run-info file is written", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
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
			Killed: processRunBool(false), Machine: "engine-a",
		})
	})

	t.Run("unmeasured gate is entered with a nil cost", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, costedHost{Host: gateTestHost()})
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
			Killed: processRunBool(false), Machine: "engine-a",
		})
	})

	t.Run("killed gate is entered killed", func(t *testing.T) {
		t.Parallel()
		host := costedHost{Host: gateTestHost(), cost: gateCostKeptHolderCost(), memoryKills: 1}
		run := costLedgerHeldGate(t, host)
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
			Killed: processRunBool(true), Cost: gateCostKeptWant(), Machine: "engine-a",
		})
	})

	t.Run("orrery release-step argv is entered as a release step", func(t *testing.T) {
		t.Parallel()
		run := costLedgerHeldGate(t, programHost{Host: costedHost{Host: gateTestHost()}})
		run.Argv = []string{hostexec.Orrery, releasestep.Command}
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
			Kind:  store.ProcessRunReleaseStep, Repository: "orrery", Host: "engine-a", Argv: run.Argv,
			Workspace: run.Dir, Started: clock.launched, Ended: clock.ended, RunUsec: 2_500_000,
			Exit: processRunInt(0), Killed: processRunBool(false), Machine: "engine-a",
		})
	})
}
