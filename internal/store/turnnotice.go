package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// NoticePrompt identifies a write answered by a turn contributing to a done
// notice. Unknown writes have an empty sender and prompt ID.
type NoticePrompt = sqlcgen.NoticePromptsRow

// NoticePrompts lists the writes answered since the previous settled state,
// newest turn first. A prompt already queued for another turn is excluded.
func (s *Store) NoticePrompts(ctx context.Context, id string) ([]NoticePrompt, error) {
	rows, err := sqlcgen.New(s.read).NoticePrompts(ctx, id)
	return rows, errors.Join(err)
}

// DeferredReply returns the last main reply of the turn ending at turnSeq.
func (s *Store) DeferredReply(ctx context.Context, id string, turnSeq int64) (string, error) {
	body, err := sqlcgen.New(s.read).DeferredReply(ctx, sqlcgen.DeferredReplyParams{ID: id, TurnSeq: turnSeq})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read deferred reply: %w", err)
	}
	return body, nil
}
