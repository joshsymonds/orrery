package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// gapBoundTrigger returns the trigger with id whose cause is cause.
func gapBoundTrigger(id, cause string) store.EpicTrigger {
	return store.EpicTrigger{ID: id, Cause: cause}
}

// gapBoundRefusals returns the refusals of the rerun_review return of test_parsimony, checked as the planner checks a
// turn woken by that reviewer's gap trigger.
func gapBoundRefusals() []string {
	check := returnCheck(context.Background(), store.EpicRow{}, store.Review{}, testResolver{}, false, false)
	return check(json.RawMessage(rerunOfTestParsimonyRaw))
}

// TestAnyGapTurnMayRerunReviewer: a turn woken by test_parsimony's gap trigger gives its rerun_review no refusal, however
// many planner turns the gap has had: the check reads no count of gap turns, so a gap is never sent to the owner for one.
func TestAnyGapTurnMayRerunReviewer(t *testing.T) {
	t.Parallel()
	checkLines(t, gapBoundRefusals())
}

// TestPriorGapTurnsDropsOnlyTheCheckedTurnGapBound: the turn woken by test_parsimony's gap trigger drops that gap's
// highest turn, turn 2, and keeps the first turn of its gap and every turn of another gap, in order.
func TestPriorGapTurnsDropsOnlyTheCheckedTurnGapBound(t *testing.T) {
	t.Parallel()
	turns := []store.GapTurn{
		{Gap: "reviewer:test_parsimony", Turn: 1, Reason: "the first turn"},
		{Gap: "reviewer:floor", Turn: 1, Reason: "floor's turn"},
		{Gap: "reviewer:test_parsimony", Turn: 2, Reason: "the second turn"},
		{Gap: "task:T2", Turn: 1, Reason: "a task's turn"},
	}
	triggers := []store.EpicTrigger{gapBoundTrigger(
		"gap:x", "gap reviewer:test_parsimony: reviewer test_parsimony: gave no verdict twice\nverdicts:",
	)}
	want := []store.GapTurn{turns[0], turns[1], turns[3]}
	if got := priorGapTurns(turns, triggers); !reflect.DeepEqual(got, want) {
		t.Errorf("priorGapTurns() = %+v, want %+v", got, want)
	}
}
