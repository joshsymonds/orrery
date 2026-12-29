package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/wake"
)

func (c *Goals) stepResults(ctx context.Context, w *wakeSchedule, ids []string) ([]wake.Result, error) {
	out := make([]wake.Result, 0, len(ids))
	rows, err := c.DB.WakeSteps(ctx, w.Actor, ids, w.OrBlocked || w.Outcome == goalBlocked)
	if err != nil {
		return nil, fmt.Errorf("wake results: %w", err)
	}
	if len(rows) != len(ids) {
		return nil, errors.New("select steps you commissioned")
	}
	for _, row := range rows {
		result := wake.StepResult(row.StepRow)
		if len(row.ChildGoal) != 0 {
			var child goal.State
			if e := json.Unmarshal(row.ChildGoal, &child); e != nil {
				return nil, fmt.Errorf("wake child Goal %q: %w", row.ID, e)
			}
			if childBlocked(&child, result.Terminal) {
				result.Blocked = true
				if !result.Terminal {
					result.Phase = goalBlocked
				}
			}
		}
		out = append(out, result)
	}
	return out, nil
}

// A blocked Goal can finish its step with a failure or a checked non-success
// return. Goals.retire then cancels it. Only the state immediately before that
// retirement counts, so a prior blocker cleared by resume stays cleared.
func childBlocked(child *goal.State, terminal bool) bool {
	if child.Status == goalBlocked {
		return true
	}
	if !terminal || child.Status != goalCancelled {
		return false
	}
	// Late evidence can append further cancelled entries.
	for i := len(child.History) - 1; i > 0; i-- {
		entry := child.History[i]
		if entry.ID != child.ID || entry.Status != goalCancelled {
			return false
		}
		if entry.Reason == "step ended" {
			prior := child.History[i-1]
			return prior.ID == child.ID && prior.Status == goalBlocked
		}
	}
	return false
}

// Steps already have durable outcomes. Only a change to the command
// snapshot needs a result write while the wait is still pending.
func (w *wakeSchedule) commandsChanged(results []wake.Result) bool {
	if len(w.Commands) == 0 {
		return false
	}
	if len(w.Steps) == 0 {
		return !slices.Equal(w.Results, results)
	}
	return !slices.Equal(commandResults(w.Results), commandResults(results))
}

func commandResults(results []wake.Result) []wake.Result {
	var commands []wake.Result
	for _, r := range results {
		if strings.HasPrefix(r.Ref, "command:") {
			commands = append(commands, r)
		}
	}
	return commands
}

// A pending inspection owns a freshly decoded view, separate from the
// scheduler cache. Refresh its step slots in place before command filtering.
// Registration and every subsequent write include one slot per step.
func (c *Goals) refreshPendingSteps(ctx context.Context, w *wakeSchedule) error {
	results, err := c.stepResults(ctx, w, w.Steps)
	if err != nil {
		return err
	}
	results = append(results, commandResults(w.Results)...)
	if len(results) != len(w.Results) {
		return errors.New("incomplete pending wake snapshot")
	}
	slices.SortFunc(results, compareCompletion)
	copy(w.Results, results)
	return nil
}
