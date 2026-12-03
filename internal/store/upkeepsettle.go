package store

import (
	"context"
	"errors"
	"time"
)

// SetAsideFailure records that the drafting run step set failure item aside for reason, at at. A later task of the
// upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) SetAsideFailure(_ context.Context, _ int64, _, _ string, _ time.Time) error {
	return errors.New("SetAsideFailure: not built yet")
}

// SetAsideFailures returns the failure items of repository that the drafting pass set aside, each with the occurrences
// reported after it was set aside. A later task of the upkeep epic implements it; until then it returns an error saying
// it is not built yet.
func (s *Store) SetAsideFailures(_ context.Context, _ string) ([]UpkeepSetAside, error) {
	return nil, errors.New("SetAsideFailures: not built yet")
}

// SettleUpkeepEpics records the end of each upkeep epic whose epic has ended and returns the epics it settled, at at.
// A later task of the upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) SettleUpkeepEpics(_ context.Context, _ time.Time) ([]UpkeepEpic, error) {
	return nil, errors.New("SettleUpkeepEpics: not built yet")
}
