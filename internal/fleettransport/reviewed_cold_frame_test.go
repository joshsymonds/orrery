package fleettransport

import (
	"testing"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// TestFleetR9_ReviewedColdFrame drives the real owner authority with the frames
// a cold bootstrap actually sends: the fenced Inspect that protects bootstrap
// custody, and any launch-shaped frame against the preparation fence.
func TestFleetR9_ReviewedColdFrame(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("approved-preparation-inspect-admitted", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		if err := c.admit(); err != nil {
			t.Fatalf("approved cold preparation refused on its inspect frame: %v", err)
		}
	})

	t.Run("approved-preparation-launch-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		coldPreparation(t, c)
		frame := &wire.Frame{
			Version:   ProtocolVersion,
			Fence:     c.fence,
			Operation: &wire.Frame_Launch{Launch: &wire.Launch{}},
		}
		if _, err := c.auth.Authorize(t.Context(), frame); err == nil {
			t.Fatal("launch frame admitted against a reviewed preparation manifest")
		}
	})

	t.Run("stale-preparation-replayed-after-promotion-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		prep := coldPreparation(t, c)
		prepFence := c.fence
		c.intent, c.fence = prep, prep.Plan.Fence
		c.access.Policy.Cold, c.access.Policy.BuildInput = false, ""
		if err := c.admit(); err != nil {
			t.Fatalf("promoted final plan refused: %v", err)
		}
		c.fence = prepFence
		if err := c.admit(); err == nil {
			t.Fatal("stale preparation fence replayed after promotion was admitted")
		}
	})
}
