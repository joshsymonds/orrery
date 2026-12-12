package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TellReviewStop stores the held stop of the stopped review step of epic and, only when it stored the hold, adds reason
// as an owner's tell, in one write. It never pauses epic: the part of the step tries again on the next pass, and the
// owner pauses the epic with change_pause to stop it trying. A step already held changes nothing, so the tell is added
// once per stopped step.
func (s *Store) TellReviewStop(ctx context.Context, epic, step, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		stored, err := queries.InsertEpicReviewHold(ctx, sqlcgen.InsertEpicReviewHoldParams{Epic: epic, Step: step})
		if err != nil {
			return fmt.Errorf("hold step %s of epic %s: %w", step, epic, err)
		}
		if stored == 0 {
			return nil
		}
		return insertTell(ctx, queries, epic, reason, at)
	})
}
