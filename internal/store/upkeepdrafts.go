package store

import (
	"context"
	"errors"
	"time"
)

// UpkeepSlot reports whether repository's drafting slot is held, and by which step when it is. The slot is held while
// a drafting run over the repository is running. A later task of the upkeep epic implements it; until then it returns
// an error saying it is not built yet.
func (s *Store) UpkeepSlot(_ context.Context, _ string) (held bool, by string, err error) {
	return false, "", errors.New("UpkeepSlot: not built yet")
}

// UpkeepLedgerMark returns the mark of repository's open failure ledger items, which a drafting run records so that a
// run over an unchanged ledger is not repeated. A later task of the upkeep epic implements it; until then it returns an
// error saying it is not built yet.
func (s *Store) UpkeepLedgerMark(_ context.Context, _ string) (string, error) {
	return "", errors.New("UpkeepLedgerMark: not built yet")
}

// StartUpkeepDraft records the start of a drafting run. A later task of the upkeep epic implements it; until then it
// returns an error saying it is not built yet.
func (s *Store) StartUpkeepDraft(_ context.Context, _ UpkeepDraft) error {
	return errors.New("StartUpkeepDraft: not built yet")
}

// EndUpkeepDraft records that the drafting run step ended at at with outcome, one of the UpkeepDraft constants, and
// why. A later task of the upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) EndUpkeepDraft(_ context.Context, _, _, _ string, _ time.Time) error {
	return errors.New("EndUpkeepDraft: not built yet")
}

// RunningUpkeepDrafts returns every drafting run that has not ended, in the order they started. A later task of the
// upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) RunningUpkeepDrafts(_ context.Context) ([]UpkeepDraft, error) {
	return nil, errors.New("RunningUpkeepDrafts: not built yet")
}

// LastUpkeepDraft returns the newest drafting run over repository and true, or false, and no error, when there is none.
// A later task of the upkeep epic implements it; until then it returns an error saying it is not built yet.
func (s *Store) LastUpkeepDraft(_ context.Context, _ string) (UpkeepDraft, bool, error) {
	return UpkeepDraft{}, false, errors.New("LastUpkeepDraft: not built yet")
}

// RecordUpkeepEpic records epic as an upkeep epic of repository, made under authorization at at, to fix the failure
// ledger items. A later task of the upkeep epic implements it; until then it returns an error saying it is not built
// yet.
func (s *Store) RecordUpkeepEpic(
	_ context.Context, _, _ string, _ int64, _ []int64, _ time.Time,
) error {
	return errors.New("RecordUpkeepEpic: not built yet")
}
