package fleet_test

import (
	"slices"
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

func TestProjectLimitDuringFreeProbe(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	b := hostB()
	b.MicrosPerHour = 600000
	y.join(hostA(), b)
	y.must(y.SetBudget(ctx, "design", 1000000))
	y.enqueue(job("free", size(1, 1, 1)))
	a := admitted(t, y.round(), "free")
	_, err := y.Launch(ctx, a.Ticket, a.Boot)
	y.must(err)
	y.must(y.BeginProbe(ctx, a.Ticket))
	y.must(y.ApplyPolicy(ctx, fleet.PolicyChange{Action: "limit", Project: "vada", Message: "zero", Limit: new(int64)}))
	y.enqueue(job("paid", size(1, 1, 0), chargeDesign, func(q *fleet.Request) { q.Hosts = []string{"b"} }))
	if len(y.round().Admitted) != 0 {
		t.Fatal("paid start after zero ceiling")
	}
}

func TestProjectCommitmentAcrossPayers(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	a, b := hostB(), hostB()
	a.ID = "a"
	a.MicrosPerHour, b.MicrosPerHour = 600000, 600000
	y.join(a, b)
	y.must(y.SetBudget(ctx, "design", 1000000))
	y.must(y.SetBudget(ctx, "other", 1000000))
	y.must(
		y.ApplyPolicy(
			ctx,
			fleet.PolicyChange{Action: "limit", Project: "vada", Message: "cap", Limit: new(int64(150000))},
		),
	)
	y.enqueue(job("first", size(2, 2, 0), chargeDesign, func(q *fleet.Request) { q.Hosts = []string{"a"} }))
	r := admitted(t, y.round(), "first")
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	y.enqueue(job("second", size(2, 2, 0), func(q *fleet.Request) { q.Hosts = []string{"b"}; q.Budget = "other" }))
	check := func() {
		t.Helper()
		s := y.snapshot()
		if s.Relevant(s.Hosts[1]) || y.Probes(s).Relevant(s.Hosts[1]) {
			t.Error("sampling cannot release the project hold")
		}
		d := decision(t, y.round(), "second")
		if d.Action == fleet.ActionBlocked || !slices.Contains(codes(d.Reasons), "b:budget_committed") {
			t.Errorf("temporary hold would split shared work: %+v", d)
		}
	}
	check()
	_, err = y.Interrupt(ctx, r.Host, r.Boot)
	y.must(err)
	check()
	y.must(y.ConfirmUnstarted(ctx, r.Ticket))
	admitted(t, y.round(), "second")
}
