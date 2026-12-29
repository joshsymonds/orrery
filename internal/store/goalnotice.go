package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GoalNotice writes the router's initial pending row in the same transaction
// as the Goal revision. The router has already allocated the id.
type GoalNotice NoticeRow

func (n GoalNotice) applyEngine(ctx context.Context, q *sqlcgen.Queries, _ time.Time) error {
	if err := q.UpsertPendingNotice(ctx, sqlcgen.UpsertPendingNoticeParams{
		ID: n.ID, Session: n.Session, State: n.State, Time: n.Time, Phase: n.Phase, Due: n.Due,
		SourceKind: n.SourceKind, Source: n.Source, AlertID: n.AlertID,
	}); err != nil {
		return fmt.Errorf("store Goal notice: %w", err)
	}
	if err := q.RaiseNoticeIDFloor(ctx, n.ID); err != nil {
		return fmt.Errorf("reserve Goal notice id: %w", err)
	}
	return nil
}
