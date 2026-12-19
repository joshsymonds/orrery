//go:build !orrery_private_delivery

package ordinary

import "testing"

// TestEnabledUntagged: a normal build never selects the private delivery, whatever its launch environment says.
func TestEnabledUntagged(t *testing.T) {
	for _, value := range []string{"ordinary-v1", "", "1", "true"} {
		t.Setenv("ORRERY_PRIVATE_DELIVERY", value)
		if Enabled() {
			t.Errorf("an untagged build enabled private delivery with ORRERY_PRIVATE_DELIVERY=%q", value)
		}
	}
}
