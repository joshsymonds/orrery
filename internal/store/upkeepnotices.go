package store

import (
	"context"
	"errors"
	"time"
)

// UpkeepNotices returns the upkeep notices not yet told to the owner, in the order they were made. A later task of the
// upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) UpkeepNotices(_ context.Context) ([]UpkeepNotice, error) {
	return nil, errors.New("UpkeepNotices: not built yet")
}

// MarkUpkeepNoticeTold records that the owner was told the upkeep notice id at at. A later task of the upkeep epic
// implements it; until then it returns an error saying it is not built yet.
func (s *Store) MarkUpkeepNoticeTold(_ context.Context, _ int64, _ time.Time) error {
	return errors.New("MarkUpkeepNoticeTold: not built yet")
}
