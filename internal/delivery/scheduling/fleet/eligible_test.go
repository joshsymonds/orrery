package fleet_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestProbeRequiresSetupStorage(t *testing.T) {
	t.Parallel()
	h := hostB()
	h.Capacity.Storage = 2 * gib
	h.Protected.Storage = gib
	q := job("checkout", size(1, 1, 0))
	q.SetupStorage = gib + 1
	snap := fleet.Snapshot{At: epoch(), Queue: []fleet.Queued{{Request: q}}}
	if snap.Relevant(fleet.HostStatus{Host: h}) {
		t.Error("would probe a host without enough room for setup")
	}
	snap.Queue[0].Request.SetupStorage = gib
	if !snap.Relevant(fleet.HostStatus{Host: h}) {
		t.Error("ignored host with exactly enough room for setup")
	}
}
