package grants

import "github.com/joshsymonds/orrery/internal/fleet"

// CapacityBarrier serializes with both candidate selection and publication of
// assignments. CloseCapacity latches the slot shut and returns all existing
// owners, holds and unresolved use in the same critical section. It neither
// cancels them nor waits for them. CapacityOwners samples without changing it.
// Only OpenCapacity with a newer, verified reuse decision may lift the latch;
// never a list refresh, restore or late assignment. No provider, journal or
// wake callback runs under the barrier lock.
type CapacityBarrier interface {
	CloseCapacity(fleet.CapacitySnapshot) (fleet.CapacityBarrierState, error)
	CapacityOwners(fleet.CapacitySlot) (fleet.CapacityBarrierState, error)
	OpenCapacity(fleet.CapacitySnapshot) error
}

var _ CapacityBarrier = (*Broker)(nil)

// CloseCapacity fails without claiming to have fenced any placements.
func (*Broker) CloseCapacity(fleet.CapacitySnapshot) (fleet.CapacityBarrierState, error) {
	return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
}

// CapacityOwners cannot establish idle until managed placement is implemented.
func (*Broker) CapacityOwners(fleet.CapacitySlot) (fleet.CapacityBarrierState, error) {
	return fleet.CapacityBarrierState{}, fleet.ErrCapacityUnavailable
}

// OpenCapacity never admits work or changes legacy placement in this stub.
func (*Broker) OpenCapacity(fleet.CapacitySnapshot) error {
	return fleet.ErrCapacityUnavailable
}
