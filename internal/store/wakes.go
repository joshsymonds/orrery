package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// WakeWrite commits the schedule, its covered caller receipts and (when
// present in the same ApplyEngine) the corresponding Goal transition together.
type WakeWrite struct {
	Key, Session  string
	Version       int64
	Data          []byte
	Results       []string
	Hold, Release []string
	Finished      bool
}

func (w WakeWrite) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	var n int64
	var err error
	if w.Version == 1 {
		n, err = q.InsertSchedulingRecord(ctx, sqlcgen.InsertSchedulingRecordParams{Key: w.Key, Data: w.Data})
	} else {
		n, err = q.ReplaceSchedulingRecord(
			ctx,
			sqlcgen.ReplaceSchedulingRecordParams{Key: w.Key, Data: w.Data, Version: w.Version},
		)
	}
	if err == nil && n == 1 && w.Finished {
		n, err = q.FinishWake(ctx, sqlcgen.FinishWakeParams{Key: w.Key, Version: w.Version})
	}
	if err != nil {
		return fmt.Errorf("save wake: %w", err)
	}
	if n != 1 {
		return ErrSchedulingConflict
	}
	if len(w.Hold) > 0 {
		if err = q.HoldWakeSteps(ctx, w.Hold); err != nil {
			return fmt.Errorf("hold selected steps: %w", err)
		}
	}
	if len(w.Release) > 0 {
		if err = q.ReleaseWakeSteps(ctx, w.Release); err != nil {
			return fmt.Errorf("release selected steps: %w", err)
		}
	}
	if len(w.Results) > 0 {
		return (CallerReceipts{Session: w.Session, Events: w.Results}).applyEngine(ctx, q, now)
	}
	return nil
}

// OpenWakes reads only live schedules. Stable IDs can still look up settled ones.
func (s *Store) OpenWakes(
	ctx context.Context,
	prefix string,
	cached map[string]int64,
) ([]sqlcgen.ListOpenWakesRow, error) {
	// Both global and per-actor prefixes end in a slash.
	args := sqlcgen.ListOpenWakesParams{StartKey: prefix, EndKey: prefix[:len(prefix)-1] + "0"}
	for k, v := range cached {
		args.Keys = append(args.Keys, k)
		args.Versions = append(args.Versions, v)
	}
	rows, err := sqlcgen.New(s.read).ListOpenWakes(ctx, args)
	return rows, errors.Join(err)
}

// WakeStep includes the child Goal only when it can signal a blocker.
type WakeStep struct {
	StepRow
	ChildGoal []byte
}

// WakeSteps reads the caller's outcomes and optional Goal snapshots in one statement.
func (s *Store) WakeSteps(ctx context.Context, caller string, ids []string, watchBlockers bool) ([]WakeStep, error) {
	rows, err := sqlcgen.New(s.read).WakeSteps(ctx, sqlcgen.WakeStepsParams{
		Caller: caller, Ids: ids, WatchBlockers: watchBlockers,
	})
	if err != nil {
		return nil, fmt.Errorf("wake steps: %w", err)
	}
	out := make([]WakeStep, 0, len(rows))
	for _, r := range rows {
		checks, e := decodeStepChecks(r.Checks)
		if e != nil {
			return nil, e
		}
		var ended time.Time
		if r.EndValue != "" {
			ended = time.Unix(r.Ended, max(r.Millis, 0)*int64(time.Millisecond)).UTC()
		}
		step := StepRow{
			ID:            r.ID,
			Caller:        caller,
			End:           r.EndValue,
			Status:        r.Status,
			DoneValue:     r.DoneValue,
			Ended:         ended,
			EndSecondOnly: r.EndValue != "" && r.Millis < 0,
			LoopStage:     r.LoopStage,
			LoopHeld:      r.LoopHeld,
			LoopLimited:   r.LoopLimited,
			LoopRound:     int(r.LoopRound),
			Checks:        checks,
		}
		out = append(out, WakeStep{StepRow: step, ChildGoal: r.ChildGoal})
	}
	return out, nil
}

// SettledStepWakes reads aggregate receipts for one caller at restart.
func (s *Store) SettledStepWakes(ctx context.Context, prefix string) ([][]byte, error) {
	rows, err := sqlcgen.New(s.read).SettledStepWakes(ctx, prefix)
	return rows, errors.Join(err)
}

// CallerReceipts repairs marks from a durable schedule without a new delivery.
type CallerReceipts struct {
	Session string
	Events  []string
}

func (m CallerReceipts) applyEngine(ctx context.Context, q *sqlcgen.Queries, now time.Time) error {
	return errors.Join(
		q.MarkWakeResults(
			ctx,
			sqlcgen.MarkWakeResultsParams{Session: m.Session, Refs: wakeReceiptRefs(m.Events), At: now.Unix()},
		),
	)
}

// MissingStepMarks includes ends reserved by live waits. An overlapping
// settled wait may already have consumed them before a receipt was lost.
func (s *Store) MissingStepMarks(ctx context.Context) (map[string][]string, error) {
	rows, err := sqlcgen.New(s.read).MissingStepMarks(ctx)
	if err != nil {
		return nil, fmt.Errorf("missing step receipts: %w", err)
	}
	callers := make(map[string][]string)
	for _, row := range rows {
		callers[row.Caller] = append(callers[row.Caller], row.ID)
	}
	return callers, nil
}
