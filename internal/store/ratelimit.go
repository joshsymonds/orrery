package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// EngineRateLimited stores the latest rejected rate limit of session ID: its status, kind and reset time, with at set
// to the op's now. A later op for the same session replaces the stored row. It appends no event.
type EngineRateLimited struct {
	ID       string
	Status   string
	Kind     string
	ResetsAt time.Time
}

// EngineRateLimitCleared deletes the stored rate limit of session ID, so RateLimit of the session
// reads false until a later EngineRateLimited stores a new row. A session with no row is not an error. It appends no
// event.
type EngineRateLimitCleared struct {
	ID string
}

// RateLimit is the stored rate limit of an engine session. Times are stored at whole seconds.
type RateLimit struct {
	Status   string
	Kind     string
	ResetsAt time.Time
	At       time.Time
}

func (op EngineRateLimited) applyEngine(ctx context.Context, queries *sqlcgen.Queries, now time.Time) error {
	if err := queries.UpsertEngineRateLimit(ctx, sqlcgen.UpsertEngineRateLimitParams{
		SessionID: op.ID, Status: op.Status, Kind: op.Kind, ResetsAt: op.ResetsAt.Unix(), At: now.Unix(),
	}); err != nil {
		return fmt.Errorf("upsert rate limit of session %s: %w", op.ID, err)
	}
	return nil
}

func (op EngineRateLimitCleared) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	if err := queries.DeleteEngineRateLimit(ctx, op.ID); err != nil {
		return fmt.Errorf("delete rate limit of session %s: %w", op.ID, err)
	}
	return nil
}

// RateLimit returns the stored rate limit of session and true. It returns the zero value and false when the session
// has none.
func (s *Store) RateLimit(ctx context.Context, session string) (RateLimit, bool, error) {
	row, err := sqlcgen.New(s.read).GetEngineRateLimit(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return RateLimit{}, false, nil
	}
	if err != nil {
		return RateLimit{}, false, fmt.Errorf("get rate limit of session %s: %w", session, err)
	}
	return rateLimitOf(row), true, nil
}

func rateLimitOf(row sqlcgen.EngineRateLimit) RateLimit {
	return RateLimit{
		Status: row.Status, Kind: row.Kind, ResetsAt: time.Unix(row.ResetsAt, 0), At: time.Unix(row.At, 0),
	}
}
