package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestDeliveryDetourSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-detour", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing detour journey: %v", err)
	}
	sc := cases[0]
	for _, name := range []string{"recovery-progress", "report-overlap", "accounting-consumer",
		"independent-review", "publication", "assessment-reads", "delivery-work", "verification-work",
		"go-test-invocations", "warden-work"} {
		if sc.Smoke || !slices.Contains(sc.Required, name) {
			t.Errorf("missing focused check %s", name)
		}
		for _, c := range sc.Verdict([]journeys.Event{budgetExample("start/warden")}) {
			if c.Name == name && c.Pass {
				t.Errorf("missing evidence passed %s", name)
			}
		}
	}
}
