package fleet_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestStorageHoldAcrossEnrollment(t *testing.T) {
	t.Parallel()
	y := newYard(t)
	h := hostB()
	h.Capacity.Storage = 8 << 20
	y.must(y.SetHost(t.Context(), h))
	o := fleet.Observation{Host: h.ID, Boot: "same"}
	o.Unmanaged.Storage = h.Capacity.Storage
	y.report(o)
	q := job("pack", size(1, 1, 0))
	q.SetupStorage = 1 << 20
	y.enqueue(q)
	h.SetupOnly, h.Capacity.Storage = true, 1<<52
	y.must(y.SetHost(t.Context(), h))
	wantPlaced(t, y.round(), map[string]string{})
	o.Unmanaged.Storage = h.Capacity.Storage - q.SetupStorage
	y.report(o)
	admitted(t, y.round(), q.ID)
}
