package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// CompleteTurnEndingWait stores a fresh complete plan with no action. A taken
// action ends a wait itself. Older turns retain their original semantics.
func (s *Store) CompleteTurnEndingWait(
	ctx context.Context, epic string, turn int64, plan PlannerTurnResult, at time.Time,
) error {
	if plan.Outcome != PlanOutcomeComplete || len(plan.Actions) != 0 || len(plan.Questions) != 0 {
		return s.CompleteTurn(ctx, epic, turn, plan, at)
	}
	if err := checkPlan(plan); err != nil {
		return err
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		wait, found, err := standingWaitRow(ctx, queries, epic)
		if err != nil {
			return err
		}
		if found {
			current, readErr := canFinishWait(ctx, queries, epic, turn)
			if readErr != nil {
				return readErr
			}
			if !current {
				return endTurn(
					ctx,
					queries,
					epic,
					turn,
					"free",
					"the Change or its decisions moved on while waiting",
					at,
				)
			}
			by := fmt.Sprintf("planner turn %d (plan complete)", turn)
			if err = endStandingWait(ctx, queries, epic, by, at); err != nil {
				return err
			}
			plan.Outline += fmt.Sprintf(" · ended wait for %q", wait.Words)
		}
		rows, err := queries.CompleteEpicTurn(ctx, sqlcgen.CompleteEpicTurnParams{
			Outline: plan.Outline, Outcome: plan.Outcome, Ended: at.Unix(), Epic: epic, Seq: turn,
		})
		if err != nil {
			return fmt.Errorf("complete turn %d of epic %s: %w", turn, epic, err)
		}
		if rows == 0 {
			return fmt.Errorf("turn %d of epic %s: %w", turn, epic, ErrTurnNotRunning)
		}
		if err = clearProbeBlind(ctx, queries, dueKindEpic, epic); err != nil {
			return err
		}
		return storePlanRows(ctx, queries, epic, turn, plan, at)
	})
}

// An answer can install or renew a wait while the planner runs, even in
// the same second. Let a new turn see the decision before ending the wait.
func canFinishWait(ctx context.Context, queries *sqlcgen.Queries, epic string, turn int64) (bool, error) {
	running, err := queries.GetRunningEpicTurn(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && running.Seq != turn) {
		return false, fmt.Errorf("turn %d of epic %s: %w", turn, epic, ErrTurnNotRunning)
	}
	if err != nil {
		return false, fmt.Errorf("read running turn of %s: %w", epic, err)
	}
	head, err := epicHead(ctx, queries, epic)
	if err != nil || !LivePhase(head.Phase) || head.Parked != "" || head.Paused != 0 {
		return false, err
	}
	latest, err := queries.MaxEpicDecisionSeq(ctx, epic)
	if err != nil {
		return false, fmt.Errorf("read latest decision of %s: %w", epic, err)
	}
	return latest == running.Seen, nil
}
