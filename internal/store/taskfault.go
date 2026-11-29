package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TaskFault is the infrastructure failure a task's build last reran its unit for, free: a start the engine could not
// make, or a step the engine ended failed with a StepFault. Position is where the rerun moved the build, as the build
// names it. Keys are the keys of the failures the unit's free reruns followed since the build last moved off it, oldest
// first, the last being the one this rerun followed, each the unit's stage, the fault's kind and, when read, its
// worktree's tree: a free rerun's start is the only move that keeps them. At is when the last was
// recorded and Wait how long after At the rerun starts. The zero TaskFault is none. The store keeps it beside the
// build, not in it, so the build's compare-and-set writes do not read it.
type TaskFault struct {
	Position string
	Keys     []string
	At       time.Time
	Wait     time.Duration
}

// storedFault is a TaskFault as epic_tasks.fault holds it: At in unix seconds and Wait in whole seconds.
type storedFault struct {
	Position string   `json:"position"`
	Keys     []string `json:"keys"`
	At       int64    `json:"at"`
	Wait     int64    `json:"wait"`
}

// encodeTaskFault returns fault as epic_tasks.fault holds it: "" for none, and its JSON object otherwise.
func encodeTaskFault(fault TaskFault) (string, error) {
	if fault.Position == "" && len(fault.Keys) == 0 && fault.At.IsZero() && fault.Wait == 0 {
		return "", nil
	}
	raw, err := json.Marshal(storedFault{
		Position: fault.Position, Keys: fault.Keys, At: fault.At.Unix(), Wait: int64(fault.Wait / time.Second),
	})
	if err != nil {
		return "", fmt.Errorf("encode task fault: %w", err)
	}
	return string(raw), nil
}

// decodeTaskFault returns the TaskFault epic_tasks.fault holds as stored: none for "", and its JSON object otherwise.
func decodeTaskFault(stored string) (TaskFault, error) {
	if stored == "" {
		return TaskFault{}, nil
	}
	var fault storedFault
	if err := json.Unmarshal([]byte(stored), &fault); err != nil {
		return TaskFault{}, fmt.Errorf("decode task fault: %w", err)
	}
	return TaskFault{
		Position: fault.Position, Keys: fault.Keys, At: time.Unix(fault.At, 0),
		Wait: time.Duration(fault.Wait) * time.Second,
	}, nil
}

// SetTaskBuildFault stores to as the build of task seq of epic and fault as the failure its unit reruns for, in one
// compare-and-set write: it writes only when the task is open and its stored build equals from. A task that is not
// stored, is not open, or whose build differs from from is ErrTaskMoved and writes nothing.
func (s *Store) SetTaskBuildFault(
	ctx context.Context, epic string, seq int64, from, to TaskBuild, fault TaskFault,
) error {
	encoded, err := encodeTaskFault(fault)
	if err != nil {
		return fmt.Errorf("fault of task %d of epic %s: %w", seq, epic, err)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if moveErr := moveTask(ctx, queries, epic, seq, from, to); moveErr != nil {
			return moveErr
		}
		if setErr := queries.SetEpicTaskFault(ctx, sqlcgen.SetEpicTaskFaultParams{
			Fault: encoded, Epic: epic, Seq: seq,
		}); setErr != nil {
			return fmt.Errorf("set fault of task %d of epic %s: %w", seq, epic, setErr)
		}
		return nil
	})
}

// SetTaskBuildWaking stores to as the build of task seq of epic and adds each of triggers as a pending trigger of epic,
// in one compare-and-set write: it writes only when the task is open and its stored build equals from. A trigger takes
// its id, or the first of id-2, id-3 and so on that no trigger of epic holds (insertClimbTrigger), so each write wakes
// the planner. A task that is not stored, is not open, or whose build differs from from is ErrTaskMoved and writes
// nothing.
func (s *Store) SetTaskBuildWaking(
	ctx context.Context, epic string, seq int64, from, to TaskBuild, triggers []NodeTrigger, at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
			return err
		}
		for _, trigger := range triggers {
			if err := insertClimbTrigger(ctx, queries, epic, trigger.ID, trigger.Cause, at); err != nil {
				return err
			}
		}
		return nil
	})
}
