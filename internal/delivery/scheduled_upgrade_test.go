package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Reconstruct the old spool and ledger independently of the current enqueue path.
func (f *captureFixture) legacyQueue(t *testing.T) fleet.Request {
	t.Helper()
	ctx := t.Context()
	old := fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), f.now)
	snap, err := old.Active(ctx)
	if err != nil || len(snap.Queue) != 1 {
		t.Fatal(snap, err)
	}
	q := snap.Queue[0].Request
	if _, err = old.Withdraw(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	dir := f.flightDir(q.ID)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	q.Project = policyKey(q)
	q.Budget = q.Project + "/" + q.Design
	o.Request = q
	if err = persist(filepath.Join(dir, orderFile), o); err != nil {
		t.Fatal(err)
	}
	policy, err := f.policyOf(q.Project)
	if err != nil {
		t.Fatal(err)
	}
	if err = old.SetBudget(ctx, q.Budget, policy.GetBudgetMicros()); err != nil {
		t.Fatal(err)
	}
	if err = old.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	f.ledger = old
	return q
}

func TestLegacyStagedPolicy(t *testing.T) {
	for _, action := range []string{"only", "exclude", "pending"} {
		t.Run(action, func(t *testing.T) {
			checkLegacyProbe(t, action, false)
		})
		t.Run("restore-"+action, func(t *testing.T) {
			checkLegacyProbe(t, action, true)
		})
	}
}

// The fleet must remain usable while one approval is unavailable. Restoring
// it must repair the existing ledger without another controller restart.
func restoreLegacyApproval(t *testing.T, c *Controller, key string, check func()) {
	t.Helper()
	path := profilePath(c.root, key)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ledger.Active(t.Context()); err != nil {
		t.Fatal(err)
	}
	if check != nil {
		check()
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
}

func checkLegacyProbe(t *testing.T, action string, restore bool) {
	t.Helper()
	f := newCaptureFixture(t)
	ctx := t.Context()
	var probes atomic.Int32
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if action == "pending" && q.Operation == reserveCommand {
			return nil, errors.New("pending probe tried to reserve a worker spool")
		}
		if q.Operation == probeCommand {
			probes.Add(1)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	q := &v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}}
	if _, err := f.capture(ctx, f.Controller, engineer, "run", q); err != nil {
		t.Fatal(err)
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	old := f.legacyQueue(t)
	dir, o, fl, target, snap := grantAuthorityFlight(t, f.Controller, f.flightDir(old.ID))
	a := o.workerAttempt(fl)
	if action == "pending" {
		if err := f.ledger.BeginProbe(ctx, fl.Reservation.Ticket); err != nil {
			t.Fatal(err)
		}
	} else {
		j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
		if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
			t.Fatal(r, err)
		}
	}
	c := f.restarted()
	c.steps = f.steps
	change := fleet.PolicyChange{
		Host: "builder", Revision: snap.Hosts[0].Owner.Revision, Message: "rule",
		Action: "exclude", Project: projectOf(f.state(t).Environment),
	}
	if restore {
		restoreLegacyApproval(t, c, old.Project, func() {
			if action != "pending" {
				return
			}
			if err := c.ledger.BeginProbe(ctx, fl.Reservation.Ticket); !errors.Is(err, fleet.ErrFenced) {
				t.Fatalf("restarted an unresolved probe: %v", err)
			}
			if err := c.ledger.ApplyPolicy(ctx, change); !errors.Is(err, fleet.ErrBusy) {
				t.Fatalf("exclusion bypassed unresolved probe: %v", err)
			}
		})
	}
	if action == "pending" {
		if err := c.ledger.ApplyPolicy(ctx, change); !errors.Is(err, fleet.ErrBusy) {
			t.Fatalf("exclusion bypassed uncertain start: %v", err)
		}
		// An unidentified probe would block even an unrelated exclusion.
		change.Project, change.Message = "other", "exclude-other"
		if err := c.ledger.ApplyPolicy(ctx, change); err != nil {
			t.Fatalf("pending probe blocked an unrelated exclusion: %v", err)
		}
		return
	}
	if action == "only" {
		change.Action = action
		if err := c.ledger.ApplyPolicy(ctx, change); err != nil {
			t.Fatal(err)
		}
	}
	if r, err := c.beforeProbe(ctx, dir, a, target, fl); err != nil || r != nil {
		t.Fatal("eligible project refused", r, err)
	}
	if action == "only" {
		if err := c.ledger.BeginProbe(ctx, fl.Reservation.Ticket); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := c.ledger.ApplyPolicy(ctx, change); err != nil {
		t.Fatal(err)
	}
	r, err := c.sendScheduled(ctx, dir, a, target, fl)
	if err != nil || probes.Load() != 0 || r == nil || r.Replace != replaceNever {
		t.Fatal("exclusion after check", probes.Load(), r, err)
	}
}

func TestLegacySessionRecovery(t *testing.T) {
	for _, phase := range []string{"queued", "reserved", "pending", "running", "settled", "pruned"} {
		t.Run(phase, func(t *testing.T) {
			checkLegacyAccount(t, phase, false)
		})
	}
	for _, phase := range []string{"queued", "settled"} {
		t.Run("restore-"+phase, func(t *testing.T) {
			checkLegacyAccount(t, phase, true)
		})
	}
}

func checkLegacyAccount(t *testing.T, phase string, restore bool) {
	t.Helper()
	f := newCaptureFixture(t)
	ctx := t.Context()
	f.scheduledHost(t, fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 1, MemoryMib: 2048, HourlyMicros: 3600})
	s := f.state(t)
	recipe := &v1.ProjectRecipe{Activate: hostTools, Scheduling: &v1.SchedulingPolicy{BudgetMicros: new(int64(120))}}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	submit := func(c *Controller, id string) {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: id, Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 256, Seconds: 60},
		}
		got, err := c.runCommand(ctx, "actor", f.host, f.repo, q)
		if err != nil || got.Placement.GetOutcome() != ranHere {
			t.Fatal(got, err)
		}
	}
	submit(f.Controller, "one")
	old := f.legacyQueue(t)
	if err := f.observeHost(ctx, "builder"); err != nil {
		t.Fatal(err)
	}
	seed := f.advanceLegacyAccount(t, phase)
	var pending *flight
	if phase == "pending" {
		pending = &flight{Reservation: seed}
		pending.Target.Host = seed.Host
	}
	want := old
	want.Project = projectOf(s.Environment)
	want.Budget = budgetOf(old.Project, old.Design)
	for i := range 2 {
		c := f.restarted()
		c.steps = f.steps
		if restore && i == 0 {
			restoreLegacyApproval(t, c, old.Project, nil)
		}
		if phase == "queued" || phase == "reserved" {
			submit(c, "one")
		}
		if pending != nil {
			o, err := readRecord[order](c.flightDir(old.ID), orderFile)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.launchPermission(ctx, pending, o); err != nil {
				t.Fatal(err)
			}
			if err = c.ledger.BeginProbe(ctx, pending.Reservation.Ticket); err != nil {
				t.Fatal(err)
			}
		}
		checkRecoveredAccount(t, c, phase, want, seed)
		if phase == "settled" || phase == "pruned" {
			submit(c, "two")
			round, err := c.ledger.Schedule(ctx)
			if err != nil || len(round.Admitted) != 0 || round.Offer != nil || len(round.Decisions) != 1 ||
				len(round.Decisions[0].Reasons) == 0 || round.Decisions[0].Reasons[0].Code != fleet.ReasonBudget {
				t.Fatal("fresh operation replenished paid allowance", round, err)
			}
		}
	}
}

func (f *captureFixture) advanceLegacyAccount(t *testing.T, phase string) fleet.Reservation {
	t.Helper()
	if phase == "queued" {
		return fleet.Reservation{}
	}
	ctx := t.Context()
	round, err := f.ledger.Schedule(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r := choosePaidStart(ctx, t, f.Controller, round)
	if phase == "reserved" {
		return r
	}
	grant, err := f.ledger.Launch(ctx, r.Ticket, r.Boot)
	if err != nil {
		t.Fatal(err)
	}
	if phase == "pending" {
		return grant.Reservation
	}
	started, err := f.ledger.Started(ctx, r.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	if phase == "running" {
		return started
	}
	end := fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: f.now(), Outcome: fleet.OutcomeSucceeded}
	if _, err = f.ledger.Finish(ctx, end); err != nil {
		t.Fatal(err)
	}
	done, err := f.ledger.Release(ctx, r.Ticket)
	if err != nil || done.CostMicros <= 0 {
		t.Fatal(done, err)
	}
	if phase == "pruned" {
		if n, failure := f.ledger.Prune(ctx, done.ReleasedAt.Add(1)); failure != nil || n != 1 {
			t.Fatal(n, failure)
		}
	}
	return done
}

func checkRecoveredAccount(t *testing.T, c *Controller, phase string, want fleet.Request, seed fleet.Reservation) {
	t.Helper()
	const limit = 120
	var spent int64
	if phase == "settled" || phase == "pruned" {
		spent = seed.CostMicros
	}
	ctx := t.Context()
	snap, err := c.ledger.Snapshot(ctx)
	if err != nil || len(snap.Budgets) != 1 || snap.Totals.CostMicros != spent {
		t.Fatal(snap.Budgets, snap.Totals, err)
	}
	b := snap.Budgets[0]
	if b.ID != want.Budget || b.SpentMicros != spent || b.LimitMicros != limit ||
		b.CommittedMicros != int64(len(snap.Live))*limit {
		t.Fatal(b)
	}
	if phase == "pruned" {
		return
	}
	if err = c.queueRun(ctx, want); err != nil {
		t.Fatal("replay", err)
	}
	var q fleet.Request
	switch phase {
	case "queued":
		q = snap.Queue[0].Request
	case "settled":
		q = snap.Settled[0].Request
	default:
		if len(snap.Live) != 1 {
			t.Fatalf("got %d live reservations, want 1", len(snap.Live))
		}
		got := snap.Live[0]
		if got.Phase != seed.Phase || got.Ticket != seed.Ticket || !got.StartedAt.Equal(seed.StartedAt) {
			t.Fatalf("recovered %s ticket %+v started at %v, want %s ticket %+v started at %v",
				got.Phase, got.Ticket, got.StartedAt, seed.Phase, seed.Ticket, seed.StartedAt)
		}
		q = got.Request
	}
	if q.Project != want.Project || q.Budget != want.Budget || q.ID != want.ID {
		t.Fatal(q)
	}
}

func TestLegacyPartialRecovery(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	s := f.state(t)
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: hostTools}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	key := sourceKey(s.Environment)
	// This second approval still points at the path, but the checkout changed.
	replaced := sourceWithIDs(s.Environment, "prior", "prior")
	if err := persist(profilePath(f.root, replaced), s.Environment); err != nil {
		t.Fatal(err)
	}
	old := fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), f.now)
	for _, project := range []string{key, replaced} {
		q := fleet.Request{
			ID: project, Project: project, Platform: "linux/amd64", Limit: time.Minute, Need: resources(1, 512, 0, nil),
		}
		if err := old.Enqueue(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	c := f.restarted()
	restoreLegacyApproval(t, c, key, nil)
	stop := errors.New("lost migration write")
	f.writes.FailStatement(func(query string) bool { return query == "ReplaceSchedulingRecord" }, stop)
	if _, err := c.ledger.Active(ctx); !errors.Is(err, stop) {
		t.Fatalf("migration did not attempt to save the restored project: %v", err)
	}
	snap, err := c.ledger.Active(ctx)
	if err != nil || len(snap.Queue) != 2 || snap.Queue[0].Request.Project != projectOf(s.Environment) ||
		snap.Queue[1].Request.Project != replaced {
		t.Fatal(snap.Queue, err)
	}
	before := f.writes.Reads("GetFleetParts")
	if _, err = c.ledger.Active(ctx); err != nil {
		t.Fatal(err)
	}
	if reads := f.writes.Reads("GetFleetParts") - before; reads != 1 {
		t.Fatalf("unresolved checkout caused %d ledger reads, want one", reads)
	}
}
