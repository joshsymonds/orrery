package fleet_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestInterruptedCostWithinAuthorization(t *testing.T) {
	for _, when := range []string{"before", "recovered"} {
		t.Run(when, func(t *testing.T) {
			y := newYard(t)
			ctx := t.Context()
			h := hostB()
			h.MicrosPerHour = 7200000
			h.BudgetMicros = 3000
			y.join(h)
			y.must(y.SetBudget(ctx, "design", 3000))
			q := job("lost", size(2, 2, 0), lasting(time.Second, 2*time.Second))
			q.Cleanup = time.Second
			q.Budget, q.MaxMicros = "design", 3000
			y.enqueue(q)
			r := admitted(t, y.round(), q.ID)
			_, err := y.Launch(ctx, r.Ticket, r.Boot)
			y.must(err)
			if when == "before" {
				_, err = y.Started(ctx, r.Ticket)
				y.must(err)
			}
			y.pass(time.Minute)
			_, err = y.Interrupt(ctx, h.ID, r.Boot)
			y.must(err)
			if when == "recovered" {
				for range 2 {
					_, err = y.Acknowledge(ctx, r.Ticket, epoch())
					y.must(err)
				}
			}
			s := y.snapshot()
			if s.Totals.Launches != 1 || s.Totals.CostMicros != 3000 || s.Hosts[0].SpentMicros != 3000 ||
				s.Budgets[0].SpentMicros != 3000 ||
				s.Budgets[0].CommittedMicros != 0 {
				t.Errorf(
					"ceiling %d, totals %+v, host spent %d, budgets %+v",
					r.CeilingMicros,
					s.Totals,
					s.Hosts[0].SpentMicros,
					s.Budgets,
				)
			}
		})
	}
}

func TestLaunchForSharedBearer(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(strconv.FormatBool(allowed), func(t *testing.T) {
			y := newYard(t)
			ctx := t.Context()
			h := hostB()
			h.MicrosPerHour = 600000
			y.join(h)
			y.must(y.SetBudget(ctx, "origin", 100000))
			y.must(y.SetBudget(ctx, "subscriber", 100000))
			q := job("shared", size(2, 2, 0))
			q.Budget = "origin"
			y.enqueue(q)
			r := admitted(t, y.round(), q.ID)
			if !allowed {
				y.must(y.SetBudget(ctx, "subscriber", 99999))
			}
			g, err := y.LaunchFor(ctx, r.Ticket, r.Boot, "subscriber")
			if !allowed {
				var denied *fleet.IneligibleError
				s := y.snapshot()
				if !errors.As(err, &denied) || len(s.Live) != 0 || len(s.Queue) != 1 || s.Totals.Launches != 0 {
					t.Fatal("expected refusal and requeue", err, s)
				}
				if s.Queue[0].Request.Budget != "subscriber" {
					t.Fatal(s.Queue)
				}
				y.enqueue(q)
				if next := y.round(); len(next.Admitted) != 0 {
					t.Fatal(next)
				}
				y.must(y.SetBudget(ctx, "subscriber", 100000))
				r = admitted(t, y.round(), q.ID)
				y.enqueue(q)
				g, err = y.LaunchFor(ctx, r.Ticket, r.Boot, "subscriber")
			}
			y.must(err)
			if !g.First || g.Reservation.Request.Budget != "subscriber" {
				t.Fatal(g)
			}
			y.enqueue(q)
			again, err := y.Launch(ctx, r.Ticket, r.Boot)
			y.must(err)
			if again.First || again.Reservation.Request.Budget != "subscriber" {
				t.Fatal(again)
			}
			if b := y.snapshot().Budgets; b[0].CommittedMicros != 0 || b[1].CommittedMicros != 100000 {
				t.Fatal(b)
			}
			y.must(y.CheckStart(ctx, r.Ticket))
			y.pass(time.Minute)
			_, err = y.Interrupt(ctx, h.ID, r.Boot)
			y.must(err)
			if b := y.snapshot().Budgets; b[0].CommittedMicros != 0 || b[1].CommittedMicros != 100000 {
				t.Fatal(b)
			}
			_, err = y.Acknowledge(ctx, r.Ticket, epoch())
			y.must(err)
			y.enqueue(q)
			if b := y.snapshot().Budgets; b[0].SpentMicros != 0 || b[1].SpentMicros != 5000 ||
				b[1].CommittedMicros != 0 {
				t.Fatal(b)
			}
		})
	}
}

func TestSharedLaunchRechecksSpentAndCommitted(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	h := hostB()
	h.MicrosPerHour = 600000
	y.join(h)
	y.must(y.SetBudget(ctx, "origin", 100000))
	y.must(y.SetBudget(ctx, "subscriber", 100000))
	prior := job("prior", size(2, 2, 0))
	prior.Budget = "subscriber"
	q := job("shared", size(2, 2, 0))
	q.Budget = "origin"
	y.enqueue(prior, q)
	round := y.round()
	running := admitted(t, round, prior.ID)
	shared := admitted(t, round, q.ID)
	y.launch(running)
	_, err := y.LaunchFor(ctx, shared.Ticket, shared.Boot, prior.Budget)
	var denied *fleet.IneligibleError
	if !errors.As(err, &denied) || len(denied.Reasons) != 1 || denied.Reasons[0].Code != fleet.ReasonCommitted {
		t.Fatal(err)
	}
	y.pass(prior.Limit)
	y.finish(running, prior.Limit)
	y.enqueue(q)
	if next := y.round(); len(next.Admitted) != 0 {
		t.Fatal(next)
	}
	s := y.snapshot()
	if len(s.Queue) != 1 || s.Queue[0].Request.Budget != prior.Budget || s.Budgets[0].SpentMicros != 0 ||
		s.Budgets[1].SpentMicros != 100000 {
		t.Fatal(s)
	}
}
