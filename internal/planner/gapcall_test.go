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
		context.Background(), store.EpicRow{}, store.Review{}, testResolver{}, givenGaps(triggers), false,
	)
	return check(json.RawMessage(raw))
}

// gapCallEmptyRaw is a planner return with no task, action, question or unresolvable entry.
const gapCallEmptyRaw = `{"status":"done","decisions":[],"tasks":[],"outline":"o","questions":[],"actions":[],` +
	`"unresolvable":"","outcome":"wait"}`

// gapCallDeclaringRaw is a planner return with nothing in it but the declaration of test_parsimony's reviewer gap.
const gapCallDeclaringRaw = `{"status":"done","decisions":[],"tasks":[],"outline":"o","questions":[],"actions":[],` +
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
			"leaves it as it is, so the conclusion gives it the same gap round again; plan a task for a task gap, " +
			"return rerun_review for a review gap whose cause is fixed or amend_evidence where the contract allows, " +
			"or declare each such gap in unresolvable"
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

// TestGivenGapsReadsEachGapTriggerOnce: givenGaps names each gap a gap trigger gives, once and in trigger order, marks
// one whose cause's second line says no progress as stalled, and skips a trigger whose id is not a gap trigger's or
// whose cause does not start with a gap line.
func TestGivenGapsReadsEachGapTriggerOnce(t *testing.T) {
	t.Parallel()
	triggers := []store.EpicTrigger{
		gapCallTrigger("gap:a", "closure:F1:2"),
		{ID: "T3-gap", Cause: "gap task:T3: not from a gap round"},
		gapCallTrigger("gap:b", "reviewer:floor"),
		{ID: "gap:c", Cause: "no gap line"},
		gapCallTrigger("gap:d", "closure:F1:2"),
		{
			ID:    "gap:e",
			Cause: "gap task:T4: T4 ended as a gap\nno progress: gap round G1 gave this gap a turn\nverdicts:",
		},
	}
	want := []givenGap{{key: "closure:F1:2"}, {key: "reviewer:floor"}, {key: "task:T4", stalled: true}}
	if got := givenGaps(triggers); !reflect.DeepEqual(got, want) {
		t.Errorf("givenGaps() = %+v, want %+v", got, want)
	}
}

// TestStalledGapIsNotAnsweredByARerunAlone: a turn given a gap whose cause says the round before made no progress on
// it is refused a return whose only action reruns the reviewer, with a line that names the gap and what the planner
// may return. The same return passes for a gap that is not stalled, and a return that declares the stalled gap, or
// that holds another action, passes.
func TestStalledGapIsNotAnsweredByARerunAlone(t *testing.T) {
	t.Parallel()
	stalled := store.EpicTrigger{
		ID: "gap:x", Cause: "gap reviewer:test_parsimony: the reason\nno progress: gap round G1 gave this gap a turn",
	}
	line := "unresolvable: gap reviewer:test_parsimony made no progress in the gap round before, where a rerun " +
		"gave it again at the same stored base, so rerun_review alone leaves it as it is; plan the task that fixes " +
		"its cause, send back or amend evidence where the contract allows, or declare it in unresolvable"
	const retryEpicRaw = `{"status":"done","decisions":[],"tasks":[],"outline":"o","questions":[],` +
		`"actions":[{"kind":"rerun_review","args":"{\"reviewer\":\"test_parsimony\"}","reason":"r"},` +
		`{"kind":"retry_epic","args":"{}","reason":"the park is cleared"}],"outcome":"wait"}`
	checkLines(t, gapCallRefusals(rerunOfTestParsimonyRaw, []store.EpicTrigger{stalled}), line)
	checkLines(t, gapCallRefusals(rerunOfTestParsimonyRaw,
		[]store.EpicTrigger{gapCallTrigger("gap:x", "reviewer:test_parsimony")}))
	checkLines(t, gapCallRefusals(gapCallDeclaringRaw, []store.EpicTrigger{stalled}))
	checkLines(t, gapCallRefusals(retryEpicRaw, []store.EpicTrigger{stalled}))
}
