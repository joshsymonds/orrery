//go:build orrery_private_delivery

package ordinary

import "testing"

// TestEnabledTagged: the private build opts in only for the exact launch setting its isolated supervisor supplies.
func TestEnabledTagged(t *testing.T) {
	t.Setenv("ORRERY_PRIVATE_DELIVERY", "ordinary-v1")
	if !Enabled() {
		t.Fatal("the private build ignored ORRERY_PRIVATE_DELIVERY=ordinary-v1")
	}
	for _, value := range []string{"", "ordinary-v2", "ordinary-v1 ", "ORDINARY-V1", "1"} {
		t.Setenv("ORRERY_PRIVATE_DELIVERY", value)
		if Enabled() {
			t.Errorf("the private build enabled delivery with ORRERY_PRIVATE_DELIVERY=%q", value)
		}
	}
}
