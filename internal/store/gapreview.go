package store

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FreezeGapReview freezes the review of epic at revision and gives the running run at path of epic at attempt the frozen
// revision, in one write, as FreezeReview does. It does not set the epic's phase: a gap round reruns the reviews it holds
// while the epic keeps its phase. A stored frozen revision wins over revision, and a run that has a revision, a run at
// another attempt and a run that is not running change nothing.
func (s *Store) FreezeGapReview(
	ctx context.Context,
	epic, path string,
	attempt int64,
	revision string,
	_ time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		_, err := freezeReview(ctx, queries, epic, path, attempt, revision)
		return err
	})
}

// EndGapReview ends the running run at path of epic at attempt as passed with output, and stores verdicts and ledger as
// the review's verdicts and ledger, in one write, as EndReview does. It does not set the epic's phase: the gap round
// that reruns a review ends while the epic keeps its phase. A run at another attempt and a run that is not running change
// nothing, so a repeat stores nothing twice.
func (s *Store) EndGapReview(
	ctx context.Context,
	epic, path string,
	attempt int64,
	output string,
	verdicts []ReviewVerdict,
	ledger []LedgerFinding,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		_, err := endReview(ctx, queries, epic, path, attempt, output, verdicts, ledger, at)
		return err
	})
}
