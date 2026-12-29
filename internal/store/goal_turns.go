package store

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GoalTurnWrites lists prompt and answer identities from the turn in which
// the Goal was established, including writes carried over a restart.
func (s *Store) GoalTurnWrites(ctx context.Context, id, revision string) ([]sqlcgen.GoalTurnWritesRow, error) {
	rows, err := sqlcgen.New(s.read).
		GoalTurnWrites(ctx, sqlcgen.GoalTurnWritesParams{SessionID: id, Revision: revision})
	if err != nil {
		return nil, fmt.Errorf("goal turn writes: %w", err)
	}
	return rows, nil
}
