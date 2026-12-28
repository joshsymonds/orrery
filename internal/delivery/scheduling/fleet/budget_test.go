package fleet_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestProbeRespectsUnansweredBudget(t *testing.T) {
	t.Parallel()
	for _, limitHost := range []bool{false, true} {
		name := "design"
		if limitHost {
			name = "host"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newYard(t)
			ctx := t.Context()
			h := hostB()
			h.MicrosPerHour = 600000
			budget := int64(100000)
			if limitHost {
				h.BudgetMicros = budget
				budget *= 2
			}
			y.join(h)
			y.must(y.SetBudget(ctx, "design", budget))
			y.enqueue(job("lost", size(2, 2, 0), chargeDesign))
			a := admitted(t, y.round(), "lost")
			_, err := y.Launch(ctx, a.Ticket, a.Boot)
			y.must(err)
			_, err = y.Interrupt(ctx, h.ID, a.Boot)
			y.must(err)
			y.report(fleet.Observation{Host: h.ID, Boot: "second"})
			y.enqueue(job("next", size(2, 2, 0), chargeDesign))
			s := y.snapshot()
			if s.Relevant(s.Hosts[0]) {
				t.Error("would probe despite unanswered commitment")
			}
			d := decision(t, y.round(), "next")
			if len(d.Reasons) != 1 || d.Reasons[0].Code != fleet.ReasonCommitted ||
				!strings.Contains(
					d.Reasons[0].Detail,
					"unanswered",
				) || strings.Contains(d.Reasons[0].Detail, "running work") {
				t.Errorf("waiting on an unanswered dispatch with no running work: %+v", d.Reasons)
			}
			y.must(y.ConfirmUnstarted(ctx, a.Ticket))
			s = y.snapshot()
			if !s.Relevant(s.Hosts[0]) {
				t.Error("ignored host after hold was released")
			}
		})
	}
}
