package store

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// RecordDecision appends decision to the decisions of epic, made by orreryd, in one write. It moves no task: it records
// a ruling that leaves every build as it is, such as a ruling that lets an exceptional run go on. A ruling that ends a
// try writes its decision with the try instead (EndTry).
func (s *Store) RecordDecision(ctx context.Context, epic string, decision TaskDecision, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		_, err := appendDecision(ctx, queries, epic, decision.ID, decision.Text, 0, Maker{By: MakerOrreryd}, "", at)
		return err
	})
}
