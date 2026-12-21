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

func TestDeliveryDetourVariants(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"required", "restart", "long"} {
		cases, err := selectCases("case-delivery-detour-"+suffix, true)
		if err != nil || len(cases) != 1 || !slices.Contains(cases[0].Required, "detour-"+suffix) {
			t.Errorf("missing %s control: %v", suffix, err)
		}
	}
}
