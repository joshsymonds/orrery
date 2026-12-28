package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func dispatchJob() *job {
	return &job{
		Source: &transport.Source{},
		Attempt: &v1.CommandAttempt{
			Execution: "run",
			Host:      "builder",
			Schedule:  &v1.Schedule{},
			Manifest:  &v1.InputManifest{},
			Placement: &v1.ProcessPlacement{Host: "builder", Fence: 7, Boot: "original"},
		},
	}
}

func TestDispatchStoredReceipt(t *testing.T) {
	dir := t.TempDir()
	j := dispatchJob()
	for name, value := range map[string]any{"request": j, "launch": int64(123)} {
		if err := persist(filepath.Join(dir, name), value); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []receipt{
		{Execution: "run"},
		{Execution: "run", Fence: 6, Boot: "original", Acknowledged: 123},
		{Execution: "run", Fence: 7, Boot: "other", Acknowledged: 123},
		{Execution: "run", Fence: 7, Boot: "original", Acknowledged: 124},
	} {
		if err := persist(filepath.Join(dir, "receipt"), r); err != nil {
			t.Fatal(err)
		}
		q := &wire.CommandWork{Execution: "run", Operation: probeCommand}
		a, err := new(Controller).answerCommand(t.Context(), q, dir, new(wire.CommandAnswer))
		if err == nil && a.GetReceipt().GetResult().GetExitCode() != capture.NoExit {
			t.Errorf("trusted %+v as %v", r, a)
		}
	}
}

func TestDispatchNeverRestages(t *testing.T) {
	f := newCaptureFixture(t)
	var changed atomic.Bool
	f.scheduledHost(
		t,
		fleettest.Options{
			RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
				if q.Operation != sampleCommand && q.Operation != reserveCommand {
					t.Errorf("unexpected control %v", q.Operation)
					return nil, errors.New("unexpected control")
				}
				answer, err := idleNode(ctx, root, scope, q)
				if err == nil && q.Operation == sampleCommand && changed.Load() {
					answer.Sample.Root = "replacement"
				}
				return answer, err
			},
		},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	ctx := t.Context()
	member, err := f.member(ctx, "builder")
	if err != nil {
		t.Fatal(err)
	}
	target, err := f.target("builder")
	if err != nil {
		t.Fatal(err)
	}
	j := dispatchJob()
	j.RootID = member.Target.Root
	j.Attempt.Placement.Boot = member.Target.Boot
	j.Attempt.Manifest.Platform = member.Target.Platform
	run := &flight{
		Target: member.Target,
		Reservation: fleet.Reservation{
			Host:    "builder",
			Boot:    member.Target.Boot,
			Request: fleet.Request{ID: "run"},
			Ticket:  fleet.Ticket{Request: "run", Fence: 7},
		},
	}
	dir := t.TempDir()
	if err := persist(filepath.Join(dir, flightFile), run); err != nil {
		t.Fatal(err)
	}
	if err := mark(dir, "dispatch"); err != nil {
		t.Fatal(err)
	}
	r, err := f.watchNode(ctx, dir, j, target)
	if err != nil || r == nil || r.Missing != "" || r.Result.ExitCode != capture.NoExit || exists(dir, "staged") {
		t.Fatal("attempted install after dispatch", r, err)
	}
	changed.Store(true)
	for _, stop := range []bool{false, true} {
		if err := f.cleanupScheduled(ctx, run, stop); !errors.Is(err, transport.ErrTarget) {
			t.Fatal("contacted replacement", err)
		}
	}
}

func TestDispatchProbeRefreshesPermission(t *testing.T) {
	checkProbeRefresh(t, false)
}

func TestDispatchRotatedBindings(t *testing.T) {
	checkProbeRefresh(t, true)
}

func checkProbeRefresh(t *testing.T, rotate bool) {
	t.Helper()
	f := newCaptureFixture(t)
	var probes atomic.Int32
	f.scheduledHost(
		t,
		fleettest.Options{
			RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
				if q.Operation != probeCommand || probes.Add(1) != 1 {
					return idleNode(ctx, root, scope, q)
				}
				dir := f.flightDir(q.Execution)
				job, err := readRecord[job](filepath.Join(root, "delivery", "commands", q.Execution), "request")
				if err != nil {
					return nil, err
				}
				o, err := readRecord[order](dir, orderFile)
				if err != nil {
					return nil, err
				}
				if rotate {
					job.Profile.Public.Version = "replacement"
				} else {
					job.Profile.Public.Recipe.Scheduling.Hosts = nil
				}
				if err := persist(profilePath(f.root, o.Request.Project), job.Profile.Public); err != nil {
					return nil, err
				}
				return &wire.CommandAnswer{Fence: job.Attempt.Placement.Fence}, nil
			},
		},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	if rotate {
		s := f.state(t)
		recipe := s.Environment.Recipe
		recipe.BindingHosts = []string{"builder"}
		recipe.Scheduling.Hosts[0].Bindings = true
		recipe.Export = []string{"EXAMPLE_VALUE"}
		recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "first"}
		if err := f.configure(t.Context(), s, recipe, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.save(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	f.planning(t)
	if _, err := f.capture(
		t.Context(),
		f.Controller,
		engineer,
		"refresh",
		&v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
	); err != nil {
		t.Fatal(err)
	}
	s := f.advanceUntil(
		t,
		nil,
		func(s *state) bool { return s.attempt("refresh").Ended != 0 && s.attempt("refresh").Placement.Cleaned },
	)
	if probes.Load() != 1 || s.attempt("refresh").Placement.Launches != 0 {
		t.Fatal(probes.Load(), s.attempt("refresh"))
	}
}

func TestDispatchCancelWhilePackBusy(t *testing.T) {
	// After a spool miss, even a retry with no pre-grant reservation must
	// wait for outbound capacity before opening the (absent) source pack.
	c := &Controller{root: t.TempDir()}
	work := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		release, err := beginPackWrite(t.Context(), "other", packWindow, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- c.transferSnapshot(ctx, dispatchJob(), commandTarget{}, work) }()
		synctest.Wait()
		cancel()
		if err = <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestDispatchStaleControl(t *testing.T) {
	stateDir := t.TempDir()
	root := filepath.Join(stateDir, "delivery")
	dir := filepath.Join(root, "commands", "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	j := dispatchJob()
	j.RootID = sourceID(root)
	if err := persist(filepath.Join(dir, "request"), j); err != nil {
		t.Fatal(err)
	}
	stale := encodeJob(j)
	stale.Attempt.Placement.Fence--
	q := &wire.CommandWork{Operation: cancelCommand, Execution: "run", Request: stale}
	if _, err := NodeCommand(t.Context(), stateDir, "", q); err == nil || exists(dir, cancelFile) {
		t.Fatal("worker acted on an older placement", err)
	}
}

func TestDispatchReceiptOutsideSpool(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "receipt")
	if err := persist(outside, &receipt{Execution: "run"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, receiptFile)); err != nil {
		t.Fatal(err)
	}
	if loadWorkerReceipt(dir, "run", new(receipt)) {
		t.Fatal("accepted a receipt from outside the command spool")
	}
}

// Stop after the ledger granted a quiet launch and the Design displayed
// Started, before staging. Neither a new boot nor an amendment may strand it.
func TestQuietGrantRecovery(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	var reboot atomic.Bool
	f.scheduledHost(t, fleettest.Options{
		RunCommand: func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
			if q.Operation == probeCommand || q.Operation == stageCommand {
				return nil, errors.New("unexpected dispatch")
			}
			answer, err := idleNode(ctx, root, scope, q)
			if err == nil && q.Operation == sampleCommand && reboot.Load() {
				answer.Sample.Boot = "new-boot"
			}
			return answer, err
		},
	}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	for _, id := range []string{"reboot", "amend"} {
		q := &v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Quiet: true, Cpus: 1, MemoryMib: 512}}
		if _, err := f.capture(ctx, f.Controller, engineer, id, q); err != nil {
			t.Fatal(err)
		}
		if err := f.advance(ctx, f.state(t)); err != nil {
			t.Fatal(err)
		}
		snap, err := f.ledger.Active(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.syncGrants(ctx, snap); err != nil {
			t.Fatal(err)
		}
		if err = f.observeHost(ctx, "builder"); err != nil {
			t.Fatal(err)
		}
		round, err := f.ledger.Schedule(ctx)
		if err != nil || len(round.Admitted) != 1 {
			t.Fatal(round, err)
		}
		dir := f.spool(f.state(t).attempt(id))
		o, err := readRecord[order](dir, orderFile)
		if err != nil {
			t.Fatal(err)
		}
		// A saturated controller must not consume the worker's runtime.
		release, err := beginPackWrite(ctx, "other", packWindow, nil)
		if err != nil {
			t.Fatal(err)
		}
		poke := make(chan struct{}, 1)
		poke <- struct{}{}
		err = f.drive(ctx, round.Admitted[0], poke)
		release()
		if err != nil || exists(dir, flightFile) {
			t.Fatal("granted before transfer capacity became available", err)
		}
		run, err := f.launchFlight(ctx, dir, o, nil, round.Admitted[0])
		if err != nil || run == nil {
			t.Fatal(run, err)
		}
		if err = f.advance(ctx, f.state(t)); err != nil {
			t.Fatal(err)
		}
		s := f.state(t)
		if s.attempt(id).Started == 0 {
			t.Fatal("missing grant")
		}
		if id == "amend" {
			f.recordAgreement(s, s.agreement(), "amend")
			if err = f.save(ctx, s); err != nil {
				t.Fatal(err)
			}
			if err = f.advance(ctx, f.state(t)); err != nil {
				t.Fatal(err)
			}
		} else {
			reboot.Store(true)
		}
		if err = f.drive(ctx, run.Reservation, nil); err != nil {
			t.Fatal(id, err)
		}
		if err = f.advance(ctx, f.state(t)); err != nil {
			t.Fatal(err)
		}
		a := f.state(t).attempt(id)
		if id == "reboot" && len(a.Placement.Interference) == 0 {
			t.Fatal("lost final quiet observation was not reported")
		}
		if a.Ended == 0 || a.Placement.Launches != 0 || !a.Placement.Cleaned ||
			id == "amend" && a.Cancel != superseded {
			t.Fatal(id, a)
		}
	}
}
