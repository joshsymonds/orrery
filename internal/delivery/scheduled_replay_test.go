package delivery

import (
	"crypto/rand"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/reuse"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestReplayShipperBeforeDesignPass(t *testing.T) {
	t.Run("active", func(t *testing.T) { replayStagedShipper(t, false) })
	t.Run("expired", func(t *testing.T) { replayStagedShipper(t, true) })
}

func replayStagedShipper(t *testing.T, expired bool) {
	t.Helper()
	ctx := t.Context()
	y, o, fl := stageJointDelivery(t, true)
	// The previous controller adopted the launch before track, saving only
	// Started and Host. The flight and the staged worker now have the ticket.
	y.edit(o.Design, func(s *state) {
		p := s.attempt(o.Attempt).Placement
		p.Host, p.Boot, p.Fence = "", "", 0
	})
	steps := y.steps
	if expired {
		y.skew += 2 * time.Hour
	}
	y.restart(nil)
	y.ledger = fleet.New(ledgerStorage{y.db}, fleet.DefaultPolicy(), y.Controller.now)
	y.steps = steps
	a := y.state(o.Design).attempt(o.Attempt)
	if a.Started == 0 || a.Host != "builder" || a.Placement.Launches != 0 || a.Placement.Fence != 0 {
		t.Fatal("expected an adoption without a recorded ticket", a)
	}
	snap := schedulerSnapshot(t, y.Controller)
	if err := y.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Host: a.Host, Revision: snap.Hosts[0].Owner.Revision, Message: "exclude",
		Action: "exclude", Project: o.Request.Project,
	}); err != nil {
		t.Fatal(err)
	}
	if err := y.drive(ctx, fl.Reservation, nil); err != nil {
		t.Fatal(err)
	}
	r, err := readReceipt(y.spool(a))
	if err != nil || r.Acknowledged != 0 || r.Fence != fl.Reservation.Ticket.Fence {
		t.Fatal(r, err)
	}
	y.pass(o.Design)
	next := y.state(o.Design).attempt(o.Attempt)
	if expired {
		if r.Replace != "" || !strings.HasPrefix(r.Limit, "delivery authority withdrawn") || next.Ended == 0 {
			t.Fatal("replanned without a mandate", r, next)
		}
		return
	}
	if r.Replace != replaceNever || !strings.Contains(r.Limit, "owner excluded project "+o.Request.Project) ||
		next.Ended != 0 || next.Started != 0 || next.Execution == a.Execution || next.Placement.Launches != 0 {
		t.Fatal("expected replacement after exclusion", r, next)
	}
	y.pass(o.Design)
	snap = schedulerSnapshot(t, y.Controller)
	if len(snap.Queue) != 1 || snap.Queue[0].Request.ID != next.Execution || len(snap.Live) != 0 ||
		snap.Totals.Launches != 0 {
		t.Fatal("expected only the replacement queued", snap)
	}
}

func replayCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Rebuild opt-in claims under the approved worktree key, before ordinary
// commands on that source shared one spending account.
func replayJoin(t *testing.T) (*captureFixture, *order, *order) {
	t.Helper()
	ctx := t.Context()
	f := scheduledPair(t, &v1.SchedulingPolicy{BudgetMicros: new(int64(100))})
	f.closeSharing(ctx)
	store, err := reuse.Open(filepath.Join(f.root, "results"), legacySharing{sharing{f.Controller}}, reuse.Options{
		Now: f.now, Retain: keepResults, History: keepReceipts, MaxBytes: resultBytes, MaxAttempts: resultCount,
	})
	replayCheck(t, err)
	f.shared = store
	schedule := &v1.Schedule{Cpus: 1, MemoryMib: 512, Seconds: 60, Reuse: true}
	argv := []string{"true"}
	_, err = f.capture(ctx, f.Controller, engineer, "producer", &v1.Capture{Argv: argv, Schedule: schedule})
	replayCheck(t, err)
	s := f.state(t)
	plan, err := f.planSession(ctx, "@run-subscriber", "actor", f.host, f.repo,
		&v1.RunCommandRequest{OperationId: "subscriber", Argv: argv, Schedule: schedule})
	replayCheck(t, err)
	a, b := s.attempt("producer"), plan.sessionPlan.Attempt
	for _, attempt := range []*v1.CommandAttempt{a, b} {
		dir := f.spool(attempt)
		o, failure := readRecord[order](dir, orderFile)
		replayCheck(t, failure)
		o.Request.Project = policyKey(o.Request)
		o.Request.Budget = o.Request.Project + "/" + o.Design
		replayCheck(t, persist(filepath.Join(dir, orderFile), o))
	}
	replayCheck(t, f.advanceAttempt(ctx, s, a))
	replayCheck(t, f.resumePlan(ctx, plan.id))
	plan, err = f.placementOwner(ctx, plan.id)
	replayCheck(t, err)
	if p := plan.sessionPlan.Attempt.Placement; p.Outcome != joinedRun || p.Original != a.Execution {
		t.Fatal("missing ordinary Join", p)
	}
	f.legacyQueue(t)
	o, err := readRecord[order](f.spool(a), orderFile)
	replayCheck(t, err)
	sub, err := readRecord[order](f.spool(b), orderFile)
	replayCheck(t, err)
	return f, o, sub
}

func replayReserve(t *testing.T, c *Controller) fleet.Reservation {
	t.Helper()
	round, err := c.ledger.Schedule(t.Context())
	replayCheck(t, err)
	return choosePaidStart(t.Context(), t, c, round)
}

func replaySpend(t *testing.T, f *captureFixture, q fleet.Request, accounts ...string) {
	t.Helper()
	ctx := t.Context()
	now := f.now().Add(-2 * time.Minute)
	f.ledger = fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), func() time.Time { return now })
	_, err := f.ledger.Withdraw(ctx, q.ID)
	replayCheck(t, err)
	h := fleet.Host{ID: "local", Platform: q.Platform, Capacity: resources(1, 8192, 1024, nil), MicrosPerHour: 1800}
	replayCheck(t, f.ledger.SetHost(ctx, h))
	observe := func() {
		_, err := f.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: "boot", At: now})
		replayCheck(t, err)
	}
	for _, id := range accounts {
		observe()
		prior := q
		prior.ID, prior.Design, prior.Submitted, prior.Budget = rand.Text(), id, now, q.Project+"/"+id
		replayCheck(t, f.ledger.SetBudget(ctx, prior.Budget, 100))
		replayCheck(t, f.ledger.Enqueue(ctx, prior))
		r := replayReserve(t, f.Controller)
		_, err = f.ledger.Launch(ctx, r.Ticket, r.Boot)
		replayCheck(t, err)
		_, err = f.ledger.Started(ctx, r.Ticket)
		replayCheck(t, err)
		now = now.Add(time.Minute)
		_, err = f.ledger.Finish(
			ctx,
			fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: now, Outcome: fleet.OutcomeSucceeded},
		)
		replayCheck(t, err)
		done, err := f.ledger.Release(ctx, r.Ticket)
		if err != nil || done.CostMicros != 30 {
			t.Fatal(done, err)
		}
	}
	observe()
	replayCheck(t, f.ledger.Enqueue(ctx, q))
}

func TestReplayJoinAfterRefusedTakeover(t *testing.T) {
	ctx := t.Context()
	f, o, sub := replayJoin(t)
	replaySpend(t, f, o.Request, "@run-one", "@run-two")
	r := replayReserve(t, f.Controller)
	if r.CeilingMicros != 60 || r.Request.Budget != o.Request.Budget {
		t.Fatal(r)
	}
	dir := f.flightDir(o.Request.ID)
	fl, err := f.prepareFlight(ctx, dir, o, r, transport.Target{Host: r.Host, Boot: r.Boot})
	replayCheck(t, err)
	s := f.state(t)
	a := s.attempt(o.Attempt)
	cancelAttempt(a, stopped)
	replayCheck(t, f.withdrawPlaced(ctx, s, a, o))
	f.closeSharing(ctx)
	f.Controller = f.restarted()
	f.openSharing(ctx)
	denied, err := f.grantFlight(ctx, dir, o, fl, r.Boot)
	if err != nil || denied != nil {
		t.Fatal("merged spending must prevent launch", denied, err)
	}
	round, err := f.ledger.Schedule(ctx)
	replayCheck(t, err)
	snap := schedulerSnapshot(t, f.Controller)
	payer := budgetOf(o.Request.Project, sub.Design)
	if len(snap.Live) != 0 || len(snap.Queue) != 1 || snap.Queue[0].Request.Budget != payer ||
		snap.Totals.CostMicros != 60 || snap.Totals.Launches != 2 || len(round.Decisions) != 1 ||
		round.Decisions[0].Action != fleet.ActionBlocked || len(round.Decisions[0].Reasons) != 1 ||
		round.Decisions[0].Reasons[0].Code != fleet.ReasonBudget {
		t.Fatal("expected blocked takeover without a charge", snap, round)
	}
	f.publishRound(round, snap)
	replayCheck(t, f.resumePlan(ctx, sub.Design))
	plan, err := f.placementOwner(ctx, sub.Design)
	replayCheck(t, err)
	b := plan.sessionPlan.Attempt
	if b.Execution != sub.Request.ID || b.Placement.Original != o.Request.ID || b.Placement.Outcome != joinedRun ||
		b.Status.Phase != waiting || !slices.Equal(f.shared.Subscribers(o.Request.ID), []string{sub.consumer()}) {
		t.Fatal("lost subscription to run blocked on its own account", b, f.subscribers(o.Request.ID))
	}

	recipe := s.Environment.Recipe
	recipe.Scheduling.BudgetMicros = new(int64(120))
	replayCheck(t, f.configure(ctx, s, recipe, ""))
	replayCheck(t, f.save(ctx, s))
	replayCheck(t, f.resumePlan(ctx, sub.Design))
	r = replayReserve(t, f.Controller)
	if r.Request.ID != o.Request.ID || r.Request.Budget != payer {
		t.Fatal("expected the same run on the subscriber's account", r)
	}
	fl, err = f.prepareFlight(ctx, dir, o, r, transport.Target{Host: r.Host, Boot: r.Boot})
	replayCheck(t, err)
	fl, err = f.grantFlight(ctx, dir, o, fl, r.Boot)
	if err != nil || fl == nil || fl.Bearer != sub.consumer() || fl.Reservation.Request.Budget != payer {
		t.Fatal("subscription did not resume", fl, err)
	}
}

func TestReplayJoinBlockedOnProducer(t *testing.T) {
	ctx := t.Context()
	f, o, sub := replayJoin(t)
	replaySpend(t, f, o.Request, o.Design, o.Design)
	f.closeSharing(ctx)
	f.Controller = f.restarted()
	f.openSharing(ctx)
	round, err := f.ledger.Schedule(ctx)
	replayCheck(t, err)
	if len(round.Decisions) != 1 || round.Decisions[0].Action != fleet.ActionBlocked ||
		len(round.Decisions[0].Reasons) != 1 || round.Decisions[0].Reasons[0].Code != fleet.ReasonBudget {
		t.Fatal("expected producer's account to block the run", round)
	}
	f.publishRound(round, schedulerSnapshot(t, f.Controller))
	replayCheck(t, f.resumePlan(ctx, sub.Design))
	replayCheck(t, f.resumePlan(ctx, sub.Design))
	plan, err := f.placementOwner(ctx, sub.Design)
	replayCheck(t, err)
	b := plan.sessionPlan.Attempt
	if b.Execution == sub.Request.ID || b.Placement.Outcome != ranHere ||
		!slices.Equal(f.shared.Subscribers(o.Request.ID), []string{o.consumer()}) {
		t.Fatal("subscriber did not leave the blocked producer", b, f.subscribers(o.Request.ID))
	}
	r := replayReserve(t, f.Controller)
	if r.Request.ID != b.Execution || r.Request.Budget != budgetOf(o.Request.Project, sub.Design) {
		t.Fatal("expected independent allowance for the subscriber", r)
	}
}
