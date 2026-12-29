package fleet_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestUpgradeSharedDispatch(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	ctx := t.Context()
	h := hostB()
	h.MicrosPerHour = 600000
	y.join(h)
	const limit = 100000
	for _, id := range []string{"design", "session-one", "session-two", "sessions"} {
		y.must(y.SetBudget(ctx, id, limit))
	}
	// Both generations have already spent against this source.
	for _, id := range []string{"session-one", "sessions"} {
		q := job(id, size(2, 2, 0))
		q.Budget = id
		y.enqueue(q)
		r := admitted(t, y.round(), q.ID)
		y.launch(r)
		y.pass(time.Minute)
		y.finish(r, time.Minute)
	}
	q := job("shared", size(2, 2, 0))
	q.Project, q.Budget = "checkout", "design"
	y.enqueue(q)
	r := admitted(t, y.round(), q.ID)
	_, err := y.LaunchFor(ctx, r.Ticket, r.Boot, "session-two")
	y.must(err)
	start := y.clock.now()
	y.pass(time.Minute)
	_, err = y.Interrupt(ctx, r.Host, r.Boot)
	y.must(err)
	project := func(id string) string {
		if id == "checkout" {
			return "orrery"
		}
		return id
	}
	payer := func(id string) string {
		if strings.HasPrefix(id, "session-") {
			return "sessions"
		}
		return id
	}
	before := y.snapshot()
	reader := fleet.New(rejectSave{y.storage}, y.policy, y.clock.now)
	wantErr(t, "failed migration", reader.UpgradeIdentities(ctx, project, payer), errors.ErrUnsupported)
	if s := y.snapshot(); s.Version != before.Version || len(s.Budgets) != len(before.Budgets) {
		t.Fatal(s)
	}
	y.must(y.UpgradeIdentities(ctx, project, payer))
	q.Project = "orrery"
	y.enqueue(q)
	s := y.snapshot()
	want := fleet.BudgetStatus{ID: "sessions", LimitMicros: limit, SpentMicros: 10000, CommittedMicros: limit}
	const accounts = 2
	if len(s.Budgets) != accounts || s.Budgets[1] != want || s.Budgets[0].SpentMicros != 0 {
		t.Fatal(s.Budgets)
	}
	for range 2 {
		y.must(y.UpgradeIdentities(ctx, project, payer))
		got, failure := y.Acknowledge(ctx, r.Ticket, start)
		y.must(failure)
		if got.Request.Budget != "sessions" || got.OriginalBudget != "design" || got.Request.Project != q.Project {
			t.Fatal(got)
		}
		y.enqueue(q)
	}
	after := y.snapshot()
	want.SpentMicros, want.CommittedMicros = 15000, 0
	if after.Version != s.Version+1 || after.Budgets[1] != want || after.Totals.CostMicros != want.SpentMicros ||
		after.Totals.Launches != before.Totals.Launches+1 {
		t.Fatal(after)
	}
}
