package suite

import (
	"slices"
	"testing"
)

func TestGroupHoldSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-group-hold", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("delivery-group-hold: %v", err)
	}
	for _, name := range []string{"held-peer", "solo-authority", "publication", "delivery-work", "verification-work", "go-test-invocations"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}
