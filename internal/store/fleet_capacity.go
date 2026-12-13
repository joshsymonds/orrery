package store

import (
	"context"

	"github.com/joshsymonds/orrery/internal/fleet"
)

var _ fleet.CapacityJournal = (*Store)(nil)

// ReadCapacity will read the history and outstanding ownership in one snapshot.
func (*Store) ReadCapacity(context.Context, fleet.CapacitySlot) (fleet.CapacityHistory, error) {
	return fleet.CapacityHistory{}, fleet.ErrCapacityUnavailable
}

// ReclaimCapacity must not report an empty fleet before recovery is implemented.
func (*Store) ReclaimCapacity(context.Context) ([]fleet.CapacityHistory, error) {
	return nil, fleet.ErrCapacityUnavailable
}

// CommitCapacity is the single transaction boundary for capacity and R1. Do
// not implement this by calling AppendFleetRecords in a separate transaction.
func (*Store) CommitCapacity(context.Context, fleet.CapacityCommit) (fleet.CapacityCommitResult, error) {
	return fleet.CapacityCommitResult{}, fleet.ErrCapacityUnavailable
}
