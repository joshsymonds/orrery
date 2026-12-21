package suite

import (
	"slices"
	"testing"
)

func TestMeasurementJourneys(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"witness-direct", "witness-token", "witness-forged", "witness-ambiguous", "witness-pause"} {
		cases, err := selectCases("case-"+name, true)
		if err != nil || len(cases) != 1 || cases[0].Name != name || cases[0].Smoke {
			t.Errorf("expected one isolated %s case, got %d (%v)", name, len(cases), err)
			continue
		}
		for _, check := range []string{"begin", "ordinary-acceptance", "measurement-evidence", "measurement-work", "go-test-invocations"} {
			if !slices.Contains(cases[0].Required, check) {
				t.Errorf("%s missing %s", name, check)
			}
		}
	}
}
