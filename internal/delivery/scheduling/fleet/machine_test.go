package fleet_test

import (
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

func TestMachineTypeBudget(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	h := hostB()
	h.Pool = "ec2-small"
	h.MicrosPerHour = 600000
	h.BudgetMicros = 200000
	h.ForProject = "vada"
	h.SourceOnly = true
	a := h
	a.ID = "a"
	y.join(a, h)
	y.must(y.SetBudget(ctx, "design", 900000))
	y.enqueue(job("one", size(4, 8, 0), chargeDesign), job("two", size(4, 8, 0), chargeDesign))
	round := y.round()
	if len(round.Admitted) != 1 {
		t.Fatal("one account must cover both machines", round)
	}
	r := round.Admitted[0]
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	y.pass(time.Minute)
	_, err = y.Interrupt(ctx, r.Host, r.Boot)
	y.must(err)
	y.must(y.RemoveHost(ctx, r.Host))
	if len(y.round().Admitted) != 0 {
		t.Fatal("lost hold on disappearance")
	}
	_, err = y.Acknowledge(ctx, r.Ticket, epoch())
	y.must(err)
	s := y.snapshot()
	if s.Hosts[0].SpentMicros == 0 || len(y.round().Admitted) != 0 {
		t.Fatal("lost recovered charge after removal", s.Hosts)
	}
}

func TestMachineAccess(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.ForProject = "vada"
	h.SourceOnly = true
	h.Trust = []string{"old"}
	y.join(h)
	y.enqueue(
		job("wrong", size(1, 1, 0), func(q *fleet.Request) { q.Project = "other" }),
		job("private", size(1, 1, 0), func(q *fleet.Request) { q.Trust = h.Trust }),
	)
	if len(y.round().Admitted) != 0 || y.CheckTransfer(t.Context(), h.ID, "other") == nil {
		t.Fatal("machine grant widened")
	}
}

func TestSchedulingProjectCeiling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	a, b := hostB(), hostB()
	a.ID = "a"
	a.MicrosPerHour, b.MicrosPerHour = 600000, 600000
	y.join(a, b)
	y.must(y.SetBudget(ctx, "design", 1000000))
	y.must(y.SetBudget(ctx, "other", 1000000))
	change := fleet.PolicyChange{Action: "limit", Project: "vada", Message: "first", Limit: new(int64(200000))}
	y.must(y.ApplyPolicy(ctx, change))
	y.enqueue(
		job("one", size(4, 8, 0), chargeDesign),
		job("two", size(4, 8, 0), func(q *fleet.Request) { q.Budget = "other" }),
	)
	round := y.round()
	if len(round.Admitted) != 1 {
		t.Fatal("project must cover both accounts", round)
	}
	r := round.Admitted[0]
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	y.must(
		y.ApplyPolicy(
			ctx,
			fleet.PolicyChange{
				Action:  "limit",
				Project: "vada",
				Message: "second",
				Prior:   "first",
				Limit:   new(int64(0)),
			},
		),
	)
	if y.BeginProbe(ctx, r.Ticket) == nil || y.ApplyPolicy(ctx, change) == nil {
		t.Fatal("stale decision or start superseded zero limit")
	}
}
