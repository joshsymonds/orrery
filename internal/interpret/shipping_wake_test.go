package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestShippingWakeDuringDrive(t *testing.T) {
	t.Parallel()
	r := &Runner{
		shippingPeers: map[string][]string{"publishing": {"waiting"}},
		woken:         make(map[string]struct{}),
		drives:        map[string]chan struct{}{"publishing": make(chan struct{})},
	}
	r.shippingWakes([]string{"waiting"}, map[string]store.ChangeRow{"publishing": {Phase: store.PhaseReleasing}})
	if got := r.takeWoken(); len(got) != 0 {
		t.Fatalf("concurrent drive %v", got)
	}
	delete(r.drives, "publishing")
	if got := r.takeWoken(); len(got) != 1 || got[0] != "publishing" {
		t.Fatalf("lost wake %v", got)
	}
}
