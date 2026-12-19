package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// gapCallTrigger returns the gap trigger with id that gives the turn the gap with key, as a gap round writes it.
func gapCallTrigger(id, key string) store.EpicTrigger {
	return store.EpicTrigger{ID: id, Cause: "gap " + key + ": the reason of " + key + "\nverdicts:"}
}

// gapCallRefusals returns the refusals of raw, a planner return, checked as the planner checks a turn that triggers
// woke.
func gapCallRefusals(raw string, triggers []store.EpicTrigger) []string {
	check := returnCheck(
		context.Background(), store.ChangeRow{}, store.Review{}, testResolver{}, false, triggers,
	)
	return check(context.Background(), json.RawMessage(raw))
}

// gapCallEmptyRaw is a planner return with no task, action, question or unresolvable entry.
const gapCallEmptyRaw = `{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],"actions":[],` +
	`"unresolvable":"","outcome":"wait"}`

// gapCallDeclaringRaw is a planner return with nothing in it but the declaration of test_parsimony's reviewer gap.
const gapCallDeclaringRaw = `{"status":"done","decisions":[],"tasks":[],"verification":"","outline":"o","questions":[],"actions":[],` +
	`"unresolvable":"[{\"gap\":\"reviewer:test_parsimony\",\"reason\":\"the fix needs the owner\",` +
	`\"recommended\":\"correct\"}]","outcome":"wait"}`

// TestRerunReviewIsNeverRefusedForAGapsTurns: a turn woken by a reviewer's gap trigger may rerun that reviewer however
// many gap rounds the gap was given before, and so may a turn woken by no gap trigger.
func TestRerunReviewIsNeverRefusedForAGapsTurns(t *testing.T) {
	t.Parallel()
	for name, triggers := range map[string][]store.EpicTrigger{
		"the gap's trigger": {gapCallTrigger("gap:x", "reviewer:test_parsimony")},
		"no trigger":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkLines(t, gapCallRefusals(rerunOfTestParsimonyRaw, triggers))
		})
	}
}

// TestGapTurnThatChangesNothingIsRefused: a turn given gaps whose return holds no task, action or question and leaves
// a given gap undeclared is refused with one line that names each undeclared gap and what the planner may return. A
// return that declares every given gap passes, and so does an empty return of a turn no gap trigger woke.
func TestGapTurnThatChangesNothingIsRefused(t *testing.T) {
	t.Parallel()
	parsimony := gapCallTrigger("gap:x", "reviewer:test_parsimony")
	task := gapCallTrigger("gap:y", "task:T2")
	line := func(gaps string) string {
		return "unresolvable: this turn was given gap " + gaps + ", and a return with no task, action or question " +
			"leaves it as it is, so the conclusion gives it the same gap round again; plan a task, return " +
			"rerun_review for a review gap whose cause is fixed, send_back or amend_evidence where the contract " +
			"allows, ask a question, or declare each such gap in unresolvable"
	}
	tests := []struct {
		name     string
		raw      string
		triggers []store.EpicTrigger
		want     []string
	}{
		{name: "empty return", raw: gapCallEmptyRaw, triggers: []store.EpicTrigger{parsimony, task},
			want: []string{line("reviewer:test_parsimony, task:T2")}},
		{name: "one of two declared", raw: gapCallDeclaringRaw, triggers: []store.EpicTrigger{parsimony, task},
			want: []string{line("task:T2")}},
		{name: "every given gap declared", raw: gapCallDeclaringRaw, triggers: []store.EpicTrigger{parsimony}},
		{name: "an action", raw: rerunOfTestParsimonyRaw, triggers: []store.EpicTrigger{parsimony, task}},
		{name: "no gap trigger", raw: gapCallEmptyRaw,
			triggers: []store.EpicTrigger{{ID: "workflow:z", Cause: "gap reviewer:x: not a gap trigger"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkLines(t, gapCallRefusals(tc.raw, tc.triggers), tc.want...)
		})
	}
}

// TestGivenGapsReadsEachGapTriggerOnce: givenGaps names each gap a gap trigger gives, once and in trigger order, and
// skips a trigger whose id is not a gap trigger's or whose cause does not start with a gap line.
func TestGivenGapsReadsEachGapTriggerOnce(t *testing.T) {
	t.Parallel()
	triggers := []store.EpicTrigger{
		gapCallTrigger("gap:a", "closure:F1:2"),
		{ID: "T3-gap", Cause: "gap task:T3: not from a gap round"},
		gapCallTrigger("gap:b", "reviewer:floor"),
		{ID: "gap:c", Cause: "no gap line"},
		gapCallTrigger("gap:d", "closure:F1:2"),
	}
	want := []string{"closure:F1:2", "reviewer:floor"}
	if got := givenGaps(triggers); !reflect.DeepEqual(got, want) {
		t.Errorf("givenGaps() = %q, want %q", got, want)
	}
}

// TestAnyGapTurnMayRerunReviewer: a turn woken by test_parsimony's gap trigger gives its rerun_review no refusal while a
// standing wait holds the epic, which keeps its park, so the check of a gap turn reads no count of its turns.
func TestAnyGapTurnMayRerunReviewer(t *testing.T) {
	t.Parallel()
	triggers := []store.EpicTrigger{gapCallTrigger("gap:x", "reviewer:test_parsimony")}
	check := returnCheck(
		context.Background(), store.ChangeRow{}, store.Review{}, testResolver{}, true, triggers,
	)
	checkLines(t, check(t.Context(), json.RawMessage(rerunOfTestParsimonyRaw)))
}

// TestPriorGapTurnsDropsOnlyTheCheckedGapsLastTurn: the turn woken by test_parsimony's gap trigger drops that gap's
// highest turn, turn 2, and keeps the first turn of its gap and every turn of another gap, in order.
func TestPriorGapTurnsDropsOnlyTheCheckedGapsLastTurn(t *testing.T) {
	t.Parallel()
	turns := []store.GapTurn{
		{Gap: "reviewer:test_parsimony", Turn: 1, Reason: "the first turn"},
		{Gap: "reviewer:floor", Turn: 1, Reason: "floor's turn"},
		{Gap: "reviewer:test_parsimony", Turn: 2, Reason: "the second turn"},
		{Gap: "task:T2", Turn: 1, Reason: "a task's turn"},
	}
	triggers := []store.EpicTrigger{gapCallTrigger("gap:x", "reviewer:test_parsimony")}
	want := []store.GapTurn{turns[0], turns[1], turns[3]}
	if got := priorGapTurns(turns, triggers); !reflect.DeepEqual(got, want) {
		t.Errorf("priorGapTurns() = %+v, want %+v", got, want)
	}
}
