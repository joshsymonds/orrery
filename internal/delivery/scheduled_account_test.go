package delivery

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestScheduledAccountAfterBothDetach(t *testing.T) {
	c := claimedPair(t)
	c.recoverClaims(t)
	ctx := t.Context()
	s := c.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir := c.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	h := fleet.Host{
		ID:       "local",
		Platform: o.Request.Platform,
		Capacity: resources(4, 8192, 1024, nil),
		Projects: []string{o.Request.Project},
	}
	if err = c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: "boot", At: c.now()}); err != nil {
		t.Fatal(err)
	}
	round, err := c.ledger.Schedule(ctx)
	if err != nil || len(round.Admitted) != 1 {
		t.Fatal(round, err)
	}
	r := round.Admitted[0]
	f, err := c.prepareFlight(ctx, dir, o, r, transport.Target{Host: h.ID, Boot: r.Boot})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := c.ledger.Launch(ctx, r.Ticket, r.Boot)
	if err != nil {
		t.Fatal(err)
	}
	// Recover the gap after grant, before the driver records it.
	cancelAttempt(a, stopped)
	if err = c.withdrawPlaced(ctx, s, a, o); err != nil {
		t.Fatal(err)
	}
	cancelAttempt(b, stopped)
	if _, err = c.leaveShared(ctx, s, b); err != nil {
		t.Fatal(err)
	}
	if err = c.begin(dir, f, grant.Reservation); err != nil {
		t.Fatal(err)
	}
	if err = c.withdrawPlaced(ctx, s, b, o); err != nil {
		t.Fatal(err)
	}
	if err = c.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	if a.Placement.Launches != 0 || b.Placement.Launches != 0 {
		t.Fatal("grant counted before acknowledgment", a.Placement, b.Placement)
	}
	if err = c.acknowledgeLaunch(ctx, dir, f, c.now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	end := fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: c.now(), Outcome: fleet.OutcomeStopped}
	if _, err = c.ledger.Finish(ctx, end); err != nil {
		t.Fatal(err)
	}
	released, err := c.ledger.Release(ctx, r.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	f.Cleaned = true
	if err = c.closeFlight(dir, o, f, released); err != nil {
		t.Fatal(err)
	}
	if err = c.advance(ctx, s); err != nil {
		t.Fatal(err)
	}
	snap, err := c.ledger.Snapshot(ctx)
	if err != nil || snap.Totals.Launches != 1 || len(snap.Live) != 0 {
		t.Fatal(snap, err)
	}
	s = c.state(t)
	a, b = s.attempt("first"), s.attempt("second")
	if a.Ended == 0 || b.Ended == 0 || !a.Placement.Cleaned || a.Placement.Launches != 1 ||
		b.Placement.Launches != 0 || c.openAccount(a) || c.openAccount(b) {
		t.Fatal(a.Placement, b.Placement)
	}
}

func TestScheduledAccountAfterReplacement(t *testing.T) {
	c := claimedPair(t)
	c.recoverClaims(t)
	ctx := t.Context()
	s := c.state(t)
	a := s.attempt("first")
	dir := c.spool(a)
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	old := &flight{
		Bearer:      o.consumer(),
		Closed:      true,
		Reservation: fleet.Reservation{Request: o.Request, Host: "lost", LaunchedAt: c.now(), Phase: fleet.Interrupted},
	}
	if err = persist(filepath.Join(dir, flightFile), old); err != nil {
		t.Fatal(err)
	}
	if err = c.replaceRun(ctx, s, a, o, &receipt{Replace: replaceLost}); err != nil {
		t.Fatal(err)
	}
	next, err := readRecord[order](c.spool(a), orderFile)
	if err != nil {
		t.Fatal(err)
	}
	f := &flight{
		Bearer:      next.consumer(),
		Launch:      "second",
		Closed:      true,
		Cleaned:     true,
		Reservation: fleet.Reservation{Request: next.Request, Host: "other", LaunchedAt: c.now(), CostMicros: 7},
	}
	if err = c.track(c.spool(a), f, f.Reservation); err != nil {
		t.Fatal(err)
	}
	c.showFlight(a)
	a.Ended = c.now().UnixMilli()
	if a.Placement.Launches != 1 || a.Placement.CostMicros != 7 || c.openAccount(a) {
		t.Fatal(a.Placement)
	}
	old.Launch, old.Cleaned, old.Reservation.CostMicros = "first", true, 13
	if err = persist(filepath.Join(dir, flightFile), old); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = c.advance(ctx, s); err != nil {
			t.Fatal(err)
		}
		if a.Placement.Launches != 2 || a.Placement.CostMicros != 20 || a.Placement.Host != "other" ||
			!a.Placement.Cleaned ||
			c.openAccount(a) {
			t.Fatal(a.Placement)
		}
	}

	retry := &v1.ActRequest{OperationId: "retry", Action: &v1.ActRequest_RetryAttempt{RetryAttempt: a.Id}}
	out := &v1.ActResponse{}
	if err = c.retryAttempt(ctx, s, s.invocation(engineer), retry, out); err != nil {
		t.Fatal(err)
	}
	if p := out.Attempt.Placement; p.Launches != 0 || p.CostMicros != 0 {
		t.Fatal("independent retry inherited charges", p)
	}
}

func TestScheduledSessionSpending(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "priced", Cpus: 1, MemoryMib: 2048, HourlyMicros: 3600},
	)
	s := f.state(t)
	// The first request fits exactly, counting the minute of cleanup.
	recipe := &v1.ProjectRecipe{Activate: hostTools, Scheduling: &v1.SchedulingPolicy{BudgetMicros: new(int64(120))}}
	if err := f.configure(ctx, s, recipe, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	submit := func(id string) fleet.Round {
		t.Helper()
		q := &v1.RunCommandRequest{
			OperationId: id,
			Argv:        []string{"true"},
			Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 256, Seconds: 60},
		}
		got, err := f.runCommand(ctx, "actor", f.host, f.repo, q)
		if err != nil || got.Placement.GetOutcome() != ranHere {
			t.Fatal(got, err)
		}
		if err = f.observeHost(ctx, "priced"); err != nil {
			t.Fatal(err)
		}
		round, err := f.ledger.Schedule(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return round
	}
	r := choosePaidStart(ctx, t, f.Controller, submit("one"))
	if _, err := f.ledger.Launch(ctx, r.Ticket, r.Boot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Started(ctx, r.Ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ledger.Finish(
		ctx,
		fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: f.now(), Outcome: fleet.OutcomeSucceeded},
	); err != nil {
		t.Fatal(err)
	}
	done, err := f.ledger.Release(ctx, r.Ticket)
	if err != nil || done.CostMicros <= 0 {
		t.Fatal(done, err)
	}
	next := submit("new-id")
	if len(next.Admitted) != 0 || len(next.Decisions) != 1 ||
		!slices.ContainsFunc(
			next.Decisions[0].Reasons,
			func(r fleet.Reason) bool { return r.Code == fleet.ReasonBudget },
		) {
		t.Fatal(next)
	}
}

func choosePaidStart(ctx context.Context, t *testing.T, c *Controller, round fleet.Round) fleet.Reservation {
	t.Helper()
	if round.Offer != nil {
		for _, option := range round.Offer.Options {
			if len(option.Start) == 1 {
				admitted, err := c.ledger.Choose(ctx, fleet.Choice{Offer: round.Offer.ID, Option: option.ID})
				if err != nil {
					t.Fatal(err)
				}
				round.Admitted = admitted
				break
			}
		}
	}
	if len(round.Admitted) != 1 {
		t.Fatal(round)
	}
	return round.Admitted[0]
}
