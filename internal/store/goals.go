package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GoalWrite commits a revision alongside the opening prompt or independently.
type GoalWrite struct {
	ID      string
	Version int64
	Active  bool
	Data    []byte
}

func (g GoalWrite) applyEngine(ctx context.Context, q *sqlcgen.Queries, _ time.Time) error {
	var n int64
	var err error
	if g.Version == 1 {
		n, err = q.CreateGoal(ctx, sqlcgen.CreateGoalParams{SessionID: g.ID, Data: g.Data, Active: g.Active})
	} else {
		n, err = q.SaveGoal(ctx, sqlcgen.SaveGoalParams{SessionID: g.ID, Version: g.Version, Data: g.Data, Active: g.Active})
	}
	if err != nil {
		return fmt.Errorf("write goal: %w", err)
	}
	if n != 1 {
		return errors.New("goal changed, read it again")
	}
	return nil
}

func (s *Store) Goal(ctx context.Context, id string) ([]byte, error) {
	b, err := sqlcgen.New(s.read).GetGoal(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, errors.Join(err)
}

func (s *Store) GoalSessions(ctx context.Context, all bool) ([]string, error) {
	ids, err := sqlcgen.New(s.read).GoalSessions(ctx, all)
	return ids, errors.Join(err)
}

func (s *Store) GoalCursor(ctx context.Context, id string) (int64, error) {
	seq, err := sqlcgen.New(s.read).GoalCursor(ctx, id)
	return seq, errors.Join(err)
}

func (s *Store) GoalEvents(ctx context.Context, id string, after int64) ([]sqlcgen.GoalEventsRow, error) {
	rows, err := sqlcgen.New(s.read).GoalEvents(ctx, sqlcgen.GoalEventsParams{SessionID: id, Seq: after})
	return rows, errors.Join(err)
}
