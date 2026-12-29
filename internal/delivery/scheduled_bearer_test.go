package delivery

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestSharedLaunchChargesRemainingDesign(t *testing.T) {
	c := claimedPair(t)
	c.recoverClaims(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s := c.state(t)
	a, b := s.attempt("first"), s.attempt("second")
	dir := c.spool(a)
	o, err := readRecord[order](dir, orderFile)
	must(err)
	q := o.Request
	// Recover subscriptions from disk with the second claim in another Design.
	c.closeSharing(ctx)
	c.Controller = c.restarted()
	other, err := c.load(ctx, "subscriber")
	must(err)
	other.Generation, other.Execution = s.Generation, active
	other.Agreements = []*v1.AgreeRequest{{DesignId: other.id, Repository: c.repo, Base: c.base}}
	other.Attempts = []*v1.CommandAttempt{b}
	must(c.save(ctx, other))
	second, err := readRecord[order](c.spool(b), orderFile)
	must(err)
	second.Design, second.Request.Design = other.id, other.id
	second.Request.Budget = budgetOf(sourceKey(s.Environment), other.id)
	must(persist(filepath.Join(c.spool(b), orderFile), second))

	h := fleet.Host{
		ID:            "local",
		Platform:      q.Platform,
		Capacity:      resources(4, 8192, 1024, nil),
		Projects:      []string{q.Project},
		MicrosPerHour: 14400,
	}
	must(c.ledger.SetHost(ctx, h))
	_, err = c.ledger.Observe(ctx, fleet.Observation{Host: h.ID, Boot: "boot", At: c.now()})
	must(err)
	must(c.ledger.SetBudget(ctx, q.Budget, 1000000))
	reserve := func() fleet.Reservation {
		t.Helper()
		round, err := c.ledger.Schedule(ctx)
		must(err)
		if round.Offer != nil {
			for _, option := range round.Offer.Options {
				if len(option.Start) == 1 {
					round.Admitted, err = c.ledger.Choose(ctx, fleet.Choice{Offer: round.Offer.ID, Option: option.ID})
					must(err)
					break
				}
			}
		}
		if len(round.Admitted) != 1 {
			t.Fatal(round)
		}
		return round.Admitted[0]
	}
	r := reserve()
	f, err := c.prepareFlight(ctx, dir, o, r, transport.Target{Host: h.ID, Boot: r.Boot})
	must(err)
	cancelAttempt(a, stopped)
	must(c.withdrawPlaced(ctx, s, a, o))
	// The project initially allows no spending by the remaining Design.
	denied, err := c.grantFlight(ctx, dir, o, f, r.Boot)
	must(err)
	snap, err := c.ledger.Snapshot(ctx)
	must(err)
	if denied != nil || len(snap.Live) != 0 || len(snap.Queue) != 1 ||
		snap.Queue[0].Request.Budget != second.Request.Budget {
		t.Fatal(denied, snap)
	}
	recipe := s.Environment.Recipe
	recipe.Scheduling.BudgetMicros = new(int64(1000000))
	must(c.configure(ctx, s, recipe, ""))
	must(c.save(ctx, s))
	must(c.ledger.SetBudget(ctx, second.Request.Budget, 1000000))
	r = reserve()
	f, err = c.prepareFlight(ctx, dir, o, r, transport.Target{Host: h.ID, Boot: r.Boot})
	must(err)
	f, err = c.grantFlight(ctx, dir, o, f, r.Boot)
	must(err)
	if f == nil || f.Bearer != second.consumer() || f.Reservation.Request.Budget != second.Request.Budget {
		t.Fatal(f)
	}
	must(c.acknowledgeLaunch(ctx, dir, f, c.now().UnixMilli()))
	_, err = c.ledger.Finish(
		ctx,
		fleet.Receipt{Ticket: r.Ticket, Boot: r.Boot, At: c.now(), Outcome: fleet.OutcomeSucceeded},
	)
	must(err)
	done, err := c.ledger.Release(ctx, r.Ticket)
	must(err)
	must(c.track(dir, f, done))
	c.showFlight(b)
	snap, err = c.ledger.Snapshot(ctx)
	must(err)
	if done.CostMicros <= 0 || b.Placement.CostMicros != done.CostMicros || b.Placement.Launches != 1 ||
		len(snap.Budgets) != 2 ||
		snap.Budgets[0].SpentMicros != 0 ||
		snap.Budgets[1].SpentMicros != done.CostMicros {
		t.Fatal(done, b.Placement, snap.Budgets)
	}
}
