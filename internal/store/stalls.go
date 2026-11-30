package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// StallMark is the progress of an epic that a stall check compares between its passes: its task count, its node run
// count with their attempts, its action count, the seq of its latest park row, 0 for none, and its stored base.
type StallMark struct {
	Tasks, Runs, Actions int64
	Park                 int64
	Base                 string
}

// Counts returns m with only its tasks, node runs and actions, the counts a gap turn's mark holds (see GapTurn).
func (m StallMark) Counts() StallMark {
	return StallMark{Tasks: m.Tasks, Runs: m.Runs, Actions: m.Actions}
}

// SameStructure reports whether m and other hold the same structure: the same tasks, node runs with their attempts,
// park and stored base. Planner actions are left out, since an action, taken or refused, that moves none of them moves
// the epic nowhere.
func (m StallMark) SameStructure(other StallMark) bool {
	return m.Tasks == other.Tasks && m.Runs == other.Runs && m.Park == other.Park && m.Base == other.Base
}

// EpicStall is a stall the stall check found in an epic: its seq, when it was found, the StallMark the epic had then,
// whether the epic parked for it, and whether it halted: found the structure of an earlier stall of the same park and
// woke no one but the steerer (HaltStall).
type EpicStall struct {
	Seq    int64
	At     time.Time
	Mark   StallMark
	Parked bool
	Halted bool
}

// StallMark returns the StallMark of epic as the store holds it now.
func (s *Store) StallMark(ctx context.Context, epic string) (StallMark, error) {
	counts, err := sqlcgen.New(s.read).CountEpicStallMark(ctx, epic)
	if err != nil {
		return StallMark{}, fmt.Errorf("count stall mark of epic %s: %w", epic, err)
	}
	return StallMark{
		Tasks: counts.Tasks, Runs: counts.Runs, Actions: counts.Actions, Park: counts.Park, Base: counts.Base,
	}, nil
}

// LatestStall returns the stall with the highest seq of epic, and whether epic has any stall.
func (s *Store) LatestStall(ctx context.Context, epic string) (EpicStall, bool, error) {
	row, err := sqlcgen.New(s.read).LatestEpicStall(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return EpicStall{}, false, nil
	}
	if err != nil {
		return EpicStall{}, false, fmt.Errorf("read latest stall of epic %s: %w", epic, err)
	}
	return stallOf(row), true, nil
}

// StallsOfPark returns the stalls of epic found while it held the park whose row is seq park, in seq order.
func (s *Store) StallsOfPark(ctx context.Context, epic string, park int64) ([]EpicStall, error) {
	rows, err := sqlcgen.New(s.read).
		ListEpicStallsOfPark(ctx, sqlcgen.ListEpicStallsOfParkParams{Epic: epic, Park: park})
	if err != nil {
		return nil, fmt.Errorf("list stalls of park %d of epic %s: %w", park, epic, err)
	}
	return mapInOrder(rows, stallOf), nil
}

// HaltStall records a halted stall row of epic with mark and adds tell as a tell for the steerer (TellSteerer), in one
// write, and adds no trigger: the stall check found the structure of an earlier stall of the park the epic holds, so
// waking the planner again would change nothing, and the steerer is told what moves the epic.
func (s *Store) HaltStall(ctx context.Context, epic, tell string, mark StallMark, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := insertStallRow(ctx, queries, epic, mark, false, true, at); err != nil {
			return err
		}
		return insertTellTo(ctx, queries, epic, CapTurnText(tell), TellSteerer, at)
	})
}

// WakeStall records a stall row and adds the pending trigger `stall:<seq>` with cause, in one write.
func (s *Store) WakeStall(ctx context.Context, epic, cause string, mark StallMark, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		seq, err := insertStall(ctx, queries, epic, mark, false, at)
		if err != nil {
			return err
		}
		return insertTriggerOnce(ctx, queries, epic, stallTriggerID(seq), cause, at)
	})
}

// ParkStall records a parked stall row and parks the epic with ParkClassStall and reason, in one write. A stall park is
// a planner park: it is stored as a row of epic_parks with no subject, so the stall parks of an epic form one chain
// whose history the planner's turn reads, and its pending park trigger wakes the planner with reason as its cause.
func (s *Store) ParkStall(ctx context.Context, epic, reason string, mark StallMark, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := insertStall(ctx, queries, epic, mark, true, at); err != nil {
			return err
		}
		return parkEpicAs(ctx, queries, epic, ParkClassStall, "", reason, at)
	})
}

// stallTriggerID returns the id of the pending trigger that wakes the planner for the stall numbered seq.
func stallTriggerID(seq int64) string {
	return fmt.Sprintf("stall:%d", seq)
}

// insertStall adds a stall row to epic at the next seq, with mark and parked as given, in the caller's write, and
// returns that seq. The first stall of an epic is seq 1. An unknown epic is ErrNoEpic and writes nothing.
func insertStall(
	ctx context.Context, queries *sqlcgen.Queries, epic string, mark StallMark, parked bool, at time.Time,
) (int64, error) {
	return insertStallRow(ctx, queries, epic, mark, parked, false, at)
}

// insertStallRow adds a stall row as insertStall does, halted when halted is set.
func insertStallRow(
	ctx context.Context, queries *sqlcgen.Queries, epic string, mark StallMark, parked, halted bool, at time.Time,
) (int64, error) {
	if _, err := epicHead(ctx, queries, epic); err != nil {
		return 0, err
	}
	// On no stall yet, LatestEpicStall gives its zero row, so the next seq is 1.
	latest, err := queries.LatestEpicStall(ctx, epic)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read latest stall of epic %s: %w", epic, err)
	}
	seq := latest.Seq + 1
	var parkedFlag int64
	if parked {
		parkedFlag = 1
	}
	err = queries.InsertEpicStall(ctx, sqlcgen.InsertEpicStallParams{
		Epic: epic, Seq: seq, At: at.Unix(), Tasks: mark.Tasks, Runs: mark.Runs, Actions: mark.Actions,
		Parked: parkedFlag, Park: mark.Park, Base: mark.Base, Halted: boolInt(halted),
	})
	if err != nil {
		return 0, fmt.Errorf("insert stall %d of epic %s: %w", seq, epic, err)
	}
	return seq, nil
}

// stallOf returns the EpicStall row reads as.
func stallOf(row sqlcgen.EpicStall) EpicStall {
	return EpicStall{
		Seq: row.Seq,
		At:  time.Unix(row.At, 0),
		Mark: StallMark{
			Tasks: row.Tasks, Runs: row.Runs, Actions: row.Actions, Park: row.Park, Base: row.Base,
		},
		Parked: row.Parked != 0,
		Halted: row.Halted != 0,
	}
}
