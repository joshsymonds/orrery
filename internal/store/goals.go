package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GoalWrite commits a revision alongside the opening prompt or independently.
type GoalWrite struct {
	Launch  bool
	ID      string
	Version int64
	Active  bool
	Resumed bool
	Data    []byte
}

func (g GoalWrite) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	var n int64
	var err error
	if g.Version == 1 {
		n, err = q.CreateGoal(ctx, sqlcgen.CreateGoalParams{SessionID: g.ID, Data: g.Data, Active: g.Active})
	} else {
		n, err = q.SaveGoal(
			ctx,
			sqlcgen.SaveGoalParams{SessionID: g.ID, Version: g.Version, Data: g.Data, Active: g.Active},
		)
	}
	if err != nil {
		return fmt.Errorf("write goal: %w", err)
	}
	if n != 1 {
		return errors.New("goal changed, read it again")
	}
	fields := map[string]string{"goalRevision": fmt.Sprint(g.Version)}
	if g.Version == 1 {
		fields["goalLaunch"] = fmt.Sprint(g.Launch)
	}
	if g.Resumed {
		fields["goalResumed"] = "true"
	}
	return appendEnginePayload(
		ctx,
		q,
		g.ID,
		EventEngineChanged,
		engineChangedPayload{Fields: fields},
		now,
	)
}

// Goal reads the saved snapshot or nil.
func (s *Store) Goal(ctx context.Context, id string) ([]byte, error) {
	b, err := sqlcgen.New(s.read).GetGoal(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return b, errors.Join(err)
}

// GoalSnapshots reads the saved Goals for a set of sessions, omitting missing ones.
func (s *Store) GoalSnapshots(ctx context.Context, ids []string) ([]sqlcgen.GoalSnapshotsRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := sqlcgen.New(s.read).GoalSnapshots(ctx, ids)
	return rows, errors.Join(err)
}

// GoalSessions lists active executions or all retained records.
func (s *Store) GoalSessions(ctx context.Context, all bool) ([]string, error) {
	ids, err := sqlcgen.New(s.read).GoalSessions(ctx, all)
	return ids, errors.Join(err)
}

// GoalCursor marks the last event before establishment.
func (s *Store) GoalCursor(ctx context.Context, id string) (int64, error) {
	seq, err := sqlcgen.New(s.read).GoalCursor(ctx, id)
	return seq, errors.Join(err)
}

// GoalEvents returns input, interruption and turn boundaries in order.
func (s *Store) GoalEvents(ctx context.Context, id string, after int64) ([]sqlcgen.GoalEventsRow, error) {
	rows, err := sqlcgen.New(s.read).GoalEvents(ctx, sqlcgen.GoalEventsParams{SessionID: id, Seq: after})
	return rows, errors.Join(err)
}

// ManagedGoals identifies a session created with controller-owned continuation.
// A missing launch record cannot establish the launch policy of an older holder.
func (s *Store) ManagedGoals(ctx context.Context, id string) (bool, error) {
	data, err := sqlcgen.New(s.read).GoalLaunch(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("goal launch: %w", err)
	}
	var launch engineAddedPayload
	if err = json.Unmarshal([]byte(data), &launch); err != nil {
		return false, fmt.Errorf("launch metadata: %w", err)
	}
	return launch.ManagedGoals, nil
}

// GoalInstructionWrite identifies the exact owner instruction authorized at establishment.
func (s *Store) GoalInstructionWrite(ctx context.Context, id string, seq int64) (string, error) {
	write, err := sqlcgen.New(s.read).GoalInstructionWrite(ctx, sqlcgen.GoalInstructionWriteParams{
		SessionID: id, Seq: seq,
	})
	if err != nil {
		return "", fmt.Errorf("goal instruction: %w", err)
	}
	return write, nil
}

// GoalTurnDeltaRow contains only the attribution metadata for a new event or pending write.
type GoalTurnDeltaRow = sqlcgen.GoalTurnDeltaRow

// GoalTurnDelta refreshes pending writes and advances through newly committed events.
func (s *Store) GoalTurnDelta(
	ctx context.Context,
	id string,
	after int64,
	pending []string,
) ([]GoalTurnDeltaRow, error) {
	rows, err := sqlcgen.New(s.read).GoalTurnDelta(ctx, sqlcgen.GoalTurnDeltaParams{
		SessionID: id, AfterSeq: after, Pending: pending,
	})
	if err != nil {
		return nil, fmt.Errorf("goal turn delta: %w", err)
	}
	return rows, nil
}
