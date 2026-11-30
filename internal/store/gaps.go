package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GapDeclaration is one gap a planner turn declared it cannot resolve without the owner: the gap's id, the reason the
// planner cannot resolve it, and what the planner recommends the owner do, release or correct.
type GapDeclaration struct {
	Gap, Reason, Recommended string
}

// ReviewRerun is a rerun of an epic's review that a rerun_review action carried out: the reviewer whose verdict the review
// runs again for, the action's turn and 1-based position in the turn's return, and when the action was carried out.
type ReviewRerun struct {
	Reviewer       string
	Turn, Position int64
	Created        time.Time
}

// kickPrefix heads the id of a kick a maker other than the owner made, such as a conversation, as KickEpic records it.
const kickPrefix = "kick:"

// GapTurn is a turn a gap was given: the gap, the turn, the reason, the stored base the epic held when the turn's gap
// round started, the gap's signature then, what the gap was with no free text in it, when it was recorded, and the
// counts of the StallMark the epic had then. Turn is the number n of the conclude gap round G<n> that gave it, as
// StartGapRound records it, and is not a planner turn seq. Mark holds the counts of tasks, node runs and actions (see
// StallMark.Counts) that the store reads as it writes the turn, so a Mark a caller sets on a turn it writes is ignored.
type GapTurn struct {
	Gap       string
	Turn      int64
	Reason    string
	Base      string
	Signature string
	Created   time.Time
	Mark      StallMark
}

// IsKick reports whether the decision is a kick: a decision that is no answer to a question, and whose id is an owner's
// kick or another maker's, as KickEpic names them. A kick wakes the planner without moving the epic's StallMark.
func (d EpicDecision) IsKick() bool {
	return d.Question == 0 && (strings.HasPrefix(d.ID, ownerKickPrefix) || strings.HasPrefix(d.ID, kickPrefix))
}

// checkGapDeclarations returns an error naming the first declaration whose recommendation is not release or correct.
func checkGapDeclarations(gaps []GapDeclaration) error {
	for _, gap := range gaps {
		if gap.Recommended != "release" && gap.Recommended != "correct" {
			return fmt.Errorf("gap %s: recommended %q is not release or correct", gap.Gap, gap.Recommended)
		}
	}
	return nil
}

// insertUnresolvable stores gaps as the gaps turn of epic declared it cannot resolve, at their 1-based positions, in the
// caller's write.
func insertUnresolvable(
	ctx context.Context, queries *sqlcgen.Queries, epic string, turn int64, gaps []GapDeclaration,
) error {
	return insertInOrder(gaps, func(position int64, gap GapDeclaration) error {
		return queries.InsertPlannerUnresolvable(ctx, sqlcgen.InsertPlannerUnresolvableParams{
			Epic: epic, Turn: turn, Position: position, Gap: gap.Gap, Reason: gap.Reason, Recommended: gap.Recommended,
		})
	})
}

// UnresolvableGaps returns the gaps the epic's highest-seq succeeded turn declared it cannot resolve without the owner, in
// the order they were declared, or nil when that turn declared none.
func (s *Store) UnresolvableGaps(ctx context.Context, epic string) ([]GapDeclaration, error) {
	return readUnresolvable(ctx, sqlcgen.New(s.read), epic)
}

// readUnresolvable returns the gaps the epic's highest-seq succeeded turn declared it cannot resolve as queries read
// them, in the order they were declared, or nil when that turn declared none.
func readUnresolvable(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]GapDeclaration, error) {
	rows, err := queries.ListUnresolvableOfLastTurn(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list unresolvable gaps of epic %s: %w", epic, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return mapInOrder(rows, func(row sqlcgen.PlannerUnresolvable) GapDeclaration {
		return GapDeclaration{Gap: row.Gap, Reason: row.Reason, Recommended: row.Recommended}
	}), nil
}

// rerunReview records, in the caller's write, that the epic's review runs again for the action's reviewer. An action that
// names no reviewer, or a reviewer the epic's stored review holds no verdict by, is a RefusalError and writes nothing.
func rerunReview(ctx context.Context, queries *sqlcgen.Queries, action PlannerAction, at time.Time) error {
	if action.Reviewer == "" {
		return RefusalError(fmt.Sprintf("rerun review of epic %s names no reviewer", action.Epic))
	}
	verdicts, err := queries.ListEpicReviewVerdicts(ctx, action.Epic)
	if err != nil {
		return fmt.Errorf("list verdicts of epic %s: %w", action.Epic, err)
	}
	if !slices.ContainsFunc(verdicts, func(verdict sqlcgen.EpicReviewVerdict) bool {
		return verdict.Reviewer == action.Reviewer
	}) {
		return RefusalError(fmt.Sprintf("epic %s's review holds no verdict by %s", action.Epic, action.Reviewer))
	}
	if err = queries.InsertEpicReviewRerun(ctx, sqlcgen.InsertEpicReviewRerunParams{
		Epic: action.Epic, Reviewer: action.Reviewer, Turn: action.Turn, Position: action.Position, Created: at.Unix(),
	}); err != nil {
		return fmt.Errorf("insert rerun of reviewer %s of epic %s: %w", action.Reviewer, action.Epic, err)
	}
	return nil
}

// ReviewReruns returns the reruns of the epic's review that its rerun_review actions carried out, in turn then position
// order.
func (s *Store) ReviewReruns(ctx context.Context, epic string) ([]ReviewRerun, error) {
	return readReviewReruns(ctx, sqlcgen.New(s.read), epic)
}

// readReviewReruns returns the reruns of the epic's review that its rerun_review actions carried out as queries read
// them, in turn then position order.
func readReviewReruns(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]ReviewRerun, error) {
	rows, err := queries.ListEpicReviewReruns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list review reruns of epic %s: %w", epic, err)
	}
	return mapInOrder(rows, func(row sqlcgen.EpicReviewRerun) ReviewRerun {
		return ReviewRerun{
			Reviewer: row.Reviewer, Turn: row.Turn, Position: row.Position, Created: time.Unix(row.Created, 0),
		}
	}), nil
}

// RecordGapTurn records in one write turn, a turn of a gap of epic, at at; its Created is not read. Recording a gap
// and turn that are already recorded changes nothing and returns nil.
func (s *Store) RecordGapTurn(ctx context.Context, epic string, turn GapTurn, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return insertGapTurn(ctx, queries, epic, turn, at)
	})
}

// insertGapTurn records turn, a turn of a gap of epic, at at, in the caller's write. A gap and turn that are recorded
// already change nothing and return nil. The turn is stored with the epic's StallMark as the write reads it, so a mark
// the write moved first is the one stored.
func insertGapTurn(ctx context.Context, queries *sqlcgen.Queries, epic string, turn GapTurn, at time.Time) error {
	given, err := queries.ListEpicGapTurnsOf(ctx, sqlcgen.ListEpicGapTurnsOfParams{Epic: epic, Gap: turn.Gap})
	if err != nil {
		return fmt.Errorf("list turns of gap %s of epic %s: %w", turn.Gap, epic, err)
	}
	if slices.ContainsFunc(given, func(row sqlcgen.EpicGapTurn) bool { return row.Turn == turn.Turn }) {
		return nil
	}
	mark, err := stallMarkIn(ctx, queries, epic)
	if err != nil {
		return err
	}
	if err = queries.InsertEpicGapTurn(ctx, sqlcgen.InsertEpicGapTurnParams{
		Epic: epic, Gap: turn.Gap, Turn: turn.Turn, Reason: turn.Reason, Base: turn.Base, Signature: turn.Signature,
		Created: at.Unix(), Tasks: mark.Tasks, Runs: mark.Runs, Actions: mark.Actions,
	}); err != nil {
		return fmt.Errorf("insert turn %d of gap %s of epic %s: %w", turn.Turn, turn.Gap, epic, err)
	}
	return nil
}

// stallMarkIn returns the StallMark of epic as the caller's write reads it.
func stallMarkIn(ctx context.Context, queries *sqlcgen.Queries, epic string) (StallMark, error) {
	counts, err := queries.CountEpicStallMark(ctx, epic)
	if err != nil {
		return StallMark{}, fmt.Errorf("count stall mark of epic %s: %w", epic, err)
	}
	return StallMark{Tasks: counts.Tasks, Runs: counts.Runs, Actions: counts.Actions}, nil
}

// EpicPlannerActions returns every planner action of epic, pending or carried out, in turn then position order.
func (s *Store) EpicPlannerActions(ctx context.Context, epic string) ([]PlannerAction, error) {
	rows, err := sqlcgen.New(s.read).ListEpicPlannerActions(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list planner actions of epic %s: %w", epic, err)
	}
	return convertInOrder(rows, plannerActionOf)
}

// GapTurns returns the planner turns each gap of the epic was given, in gap then turn order.
func (s *Store) GapTurns(ctx context.Context, epic string) ([]GapTurn, error) {
	return readGapTurns(ctx, sqlcgen.New(s.read), epic)
}

// readGapTurns returns the turns each gap of the epic was given as queries read them, in gap then turn order.
func readGapTurns(ctx context.Context, queries *sqlcgen.Queries, epic string) ([]GapTurn, error) {
	rows, err := queries.ListEpicGapTurns(ctx, epic)
	if err != nil {
		return nil, fmt.Errorf("list gap turns of epic %s: %w", epic, err)
	}
	return mapInOrder(rows, func(row sqlcgen.EpicGapTurn) GapTurn {
		return GapTurn{
			Gap: row.Gap, Turn: row.Turn, Reason: row.Reason, Base: row.Base, Signature: row.Signature,
			Created: time.Unix(row.Created, 0), Mark: StallMark{Tasks: row.Tasks, Runs: row.Runs, Actions: row.Actions},
		}
	}), nil
}
