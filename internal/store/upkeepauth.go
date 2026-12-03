package store

import (
	"context"
	"errors"
	"time"
)

// GrantUpkeep records the owner's standing upkeep authorization for repository's failure ledger, granted with words at
// at, and returns it. A repository that holds a live authorization is ErrUpkeepGranted. A later task of the upkeep epic
// implements it; until then it returns an error saying it is not built yet.
func (s *Store) GrantUpkeep(
	_ context.Context, _, _ string, _ time.Time,
) (UpkeepAuthorization, error) {
	return UpkeepAuthorization{}, errors.New("GrantUpkeep: not built yet")
}

// RevokeUpkeep revokes repository's live upkeep authorization with words at at, and returns it as revoked. A repository
// with no live authorization is ErrNoUpkeepAuthorization. A later task of the upkeep epic implements it; until then it
// returns an error saying it is not built yet.
func (s *Store) RevokeUpkeep(
	_ context.Context, _, _ string, _ time.Time,
) (UpkeepAuthorization, error) {
	return UpkeepAuthorization{}, errors.New("RevokeUpkeep: not built yet")
}

// UpkeepAuthorizations returns every upkeep authorization, live and revoked, in the order they were granted, each with
// the upkeep epics made under it. A later task of the upkeep epic implements it; until then it returns an error saying
// it is not built yet.
func (s *Store) UpkeepAuthorizations(_ context.Context) ([]UpkeepAuthorization, error) {
	return nil, errors.New("UpkeepAuthorizations: not built yet")
}

// LiveUpkeepAuthorization returns repository's live upkeep authorization and true, or false, and no error, when it
// holds none. A later task of the upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) LiveUpkeepAuthorization(
	_ context.Context, _ string,
) (UpkeepAuthorization, bool, error) {
	return UpkeepAuthorization{}, false, errors.New("LiveUpkeepAuthorization: not built yet")
}
