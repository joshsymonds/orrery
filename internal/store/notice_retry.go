package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// NoticeSnapshot reads a pending notice through the engine writer when
// ordinary reads fail. Queue it before the next turn end and read its result
// only after Commit succeeds. A nonzero TurnSeq requests the deferred body
// of a known turn instead of the latest turn's audience.
type NoticeSnapshot struct {
	ID      string
	TurnSeq int64
	Prompts []NoticePrompt
	Body    string
}

func (s *NoticeSnapshot) applyEngine(ctx context.Context, q *sqlcgen.Queries, _ time.Time) error {
	if s.TurnSeq == 0 {
		prompts, err := q.NoticePrompts(ctx, s.ID)
		if err != nil {
			return fmt.Errorf("snapshot notice prompts: %w", err)
		}
		s.Prompts = prompts
		return nil
	}
	body, err := q.DeferredReply(ctx, sqlcgen.DeferredReplyParams{ID: s.ID, TurnSeq: s.TurnSeq})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("snapshot deferred reply: %w", err)
	}
	s.Body = body
	return nil
}
