package build

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The tests in this file show that the docs describe a task's tries and the decisions on them, not a ladder of rungs: the
// orchestrator's prompt, the planner's role and the contract say so in prose, and a try that repeats an earlier one at the
// same tree parks the task for the planner with its status still open, never as a gap. The epic, task and steps are
// invented, and the clock is passClock.

// ladderInfoWord matches the words rung and ladder, singular or plural, wherever they stand as words.
var ladderInfoWord = regexp.MustCompile(`(?i)\b(rungs?|ladders?)\b`)

// ladderInfoCodeSpan matches one code span on a line. The docs quote identifiers, proto fields, table columns and the
// labels the engine prints in code spans, so the words inside them name those things as they are and are not prose.
var ladderInfoCodeSpan = regexp.MustCompile("`[^`\n]*`")

// ladderInfoProse returns text with each code span blanked, so only its prose is left to read.
func ladderInfoProse(text string) string {
	return ladderInfoCodeSpan.ReplaceAllString(text, "``")
}

// ladderInfoDoc is a doc the tests read by its path relative to this package, and the sentences it must hold to say that
// a task's tries and the decisions on them are its work.
type ladderInfoDoc struct {
	path    string
	phrases []string
}

// ladderInfoDocList returns the docs the orchestrator, the planner and the contract's readers read the tries from.
func ladderInfoDocList() []ladderInfoDoc {
	return []ladderInfoDoc{
		{
			path: "orchestrator.md",
			phrases: []string{
				"the tries of the task so far",
				"rerun, grant or re_brief starts the next try in the same worktree",
				"fail ends the task's try and hands the task to the planner",
			},
		},
		{
			path: "../planner/role.md",
			phrases: []string{
				"Every failure the work causes records a try",
				"Only that turn's decision starts the next try",
				"Only a planner action makes a gap",
				"fail_task names an open task by its number and ends it as a gap",
			},
		},
		{
			path: "../../docs/contract.md",
			phrases: []string{
				"An ended try or a started try writes no trigger, since the orchestrator decides the next try",
				"A `fail_task` that ends a task as a gap sets its status to `gap`",
				"stores the change of approach of the task it names, on whatever try the task is on",
			},
		},
	}
}

// TestLadderIsInformationDocsSayTriesAndDecisions reads the orchestrator's doc, the planner's role and the contract by
// their relative paths: none of them uses the words rung or ladder in its prose, and each says what a task's tries are and
// that the decision on a try starts the next one.
func TestLadderIsInformationDocsSayTriesAndDecisions(t *testing.T) {
	t.Parallel()
	for _, doc := range ladderInfoDocList() {
		raw, err := os.ReadFile(doc.path)
		if err != nil {
			t.Fatalf("read %s: %v", doc.path, err)
		}
		text := string(raw)
		for _, match := range ladderInfoWord.FindAllString(ladderInfoProse(text), -1) {
			t.Errorf("%s uses the word %q in its prose, want tries and decisions only", doc.path, match)
		}
		if !strings.Contains(text, "decision") || !strings.Contains(text, "try") {
			t.Errorf("%s does not describe tries and decisions", doc.path)
		}
		for _, phrase := range doc.phrases {
			if !strings.Contains(text, phrase) {
				t.Errorf("%s lacks %q, which says what a try is and what decides the next one", doc.path, phrase)
			}
		}
	}
}

// ladderInfoHeldForPlanner fails the test unless task 1 is open and held parked, its epic is parked for the planner as a
// task park, no gap trigger is pending, and no try of the task ended as a gap.
func ladderInfoHeldForPlanner(f *passFixture) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Held != HeldParked {
		f.t.Fatalf("task status %q held %q, want open and held parked for the planner", task.Status, task.Build.Held)
	}
	if epic := f.epic(); epic.ParkClass != store.ParkClassTask || epic.Parked == "" {
		f.t.Fatalf("epic park %q class %q, want a task park for the planner", epic.Parked, epic.ParkClass)
	}
	if got := f.pendingTriggers(); slices.Contains(got, "T1-gap") {
		f.t.Fatalf("pending triggers %v name a gap, want none: only a planner action makes a gap", got)
	}
	for _, try := range task.Rungs {
		if try.Outcome == store.RungGapped {
			f.t.Fatalf("try %d ended as a gap, want the task held for the planner", try.Rung)
		}
	}
}

// TestLadderIsInformationSameTreeRepeatParksForPlanner drives a try that repeats the first try's failure at the same tree:
// the task is held parked for the planner with its status still open, and it stays so across further passes, which start
// no turn and write no gap.
func TestLadderIsInformationSameTreeRepeatParksForPlanner(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	repeatRoles(f)
	repeatTurnStarted(f, repeatFail(f, 1, testOutput("TestInvoiceTotals", "0.03"), "the model wanted more"))
	ladderNextTry(f, writerImplementer)
	before := repeatFail(f, 2, testOutput("TestInvoiceTotals", "7.41"), "the model wrote something else")
	ladderInfoHeldForPlanner(f)
	for range 3 {
		f.pass()
	}
	ladderInfoHeldForPlanner(f)
	repeatNoTurn(f, before)
	if got := f.task().Build.Attempt; got != 2 {
		t.Errorf("task on try %d, want the repeat as try 2, held for the planner", got)
	}
	if got := len(f.task().Rungs); got != 2 {
		t.Errorf("task holds %d tries, want the two that ran", got)
	}
}

// ladderInfoWakes returns how many triggers the fixture's epic has stored that match, in any state: triggers are never
// removed, so a count above one is a second wake of the planner.
func ladderInfoWakes(t *testing.T, f *passFixture, match func(store.EpicTrigger) bool) int {
	t.Helper()
	history, err := f.store.EpicHistory(f.ctx, passEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	n := 0
	for _, trigger := range history.Triggers {
		if match(trigger) {
			n++
		}
	}
	return n
}

// TestLadderIsInformationPlannerFailTaskEndsAGapThatStaysOne: the planner's fail_task on a task the orchestrator held for
// the planner ends it as a gap on its try, with the planner's reason as the cause, and wakes the planner once with the gap
// trigger. The passes after it start no step, store no further gap trigger and leave the task a gap.
func TestLadderIsInformationPlannerFailTaskEndsAGapThatStaysOne(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: ladderInfoCause(1), Park: "the planner decides the task"})
	ladderClimbEndedAt(f, 1)

	const gapCause = "the invented task cannot run as it stands"
	ladderRungTurn(t, f, store.EpicPlan{
		Outline: "The task ends as a gap", Outcome: "work",
		Actions: []store.EpicActionInput{{Kind: store.ActionFailTask, Task: 1, Reason: gapCause}},
	})
	ladderRungCarryApproach(t, f)
	task := f.task()
	if task.Status != store.TaskGap {
		t.Fatalf("task status %q after the planner's fail_task, want %q", task.Status, store.TaskGap)
	}
	if rungs := task.Rungs; len(rungs) != 1 || rungs[0].Outcome != store.RungGapped || rungs[0].Reason != gapCause {
		t.Fatalf("rungs = %+v, want try 1 ended as a gap with the planner's cause", rungs)
	}
	isGap := func(trigger store.EpicTrigger) bool { return strings.HasPrefix(trigger.ID, "T1-gap") }
	if n := ladderInfoWakes(t, f, isGap); n != 1 {
		t.Fatalf("gap triggers stored = %d after the fail_task, want one wake of the planner", n)
	}

	before := task.Build
	started := len(f.steps.starts)
	for range 3 {
		f.pass()
	}
	if got := f.task(); got.Status != store.TaskGap || !reflect.DeepEqual(got.Build, before) {
		t.Errorf("task %q build %+v after the passes, want it still a gap with build %+v",
			got.Status, got.Build, before)
	}
	if got := len(f.steps.starts); got != started {
		t.Errorf("the runner started %d steps for a gap, want none", got-started)
	}
	if n := ladderInfoWakes(t, f, isGap); n != 1 {
		t.Errorf("gap triggers stored = %d after the passes, want one", n)
	}
}

// TestLadderIsInformationApproachHoldWakesPlannerOnce: a task the orchestrator holds for its change of approach stores one
// park trigger for the planner, with the park's reason as its cause. The passes while the task waits start no step and
// store no second trigger, and the task stays open and held parked.
func TestLadderIsInformationApproachHoldWakesPlannerOnce(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
	f.setBuild(store.TaskBuild{Stage: StageImplement, Base: f.base, Attempt: 1, Revision: f.base})
	const park = "the planner writes the change of approach"
	ladderClimbExecute(f, Action{Kind: ActFail, Reason: ladderInfoCause(1), Park: park})
	ladderClimbEndedAt(f, 1)

	isWake := func(trigger store.EpicTrigger) bool { return trigger.Cause == park }
	if n := ladderInfoWakes(t, f, isWake); n != 1 {
		t.Fatalf("park triggers stored = %d after the hold, want one wake of the planner", n)
	}
	started := len(f.steps.starts)
	for range 3 {
		f.pass()
	}
	if task := f.task(); task.Status != taskOpen || task.Build.Held != HeldParked {
		t.Errorf("task status %q held %q after the passes, want open and held parked for the change of approach",
			task.Status, task.Build.Held)
	}
	if got := len(f.steps.starts); got != started {
		t.Errorf("the runner started %d steps while the task waits for its change of approach, want none", got-started)
	}
	if n := ladderInfoWakes(t, f, isWake); n != 1 {
		t.Errorf("park triggers stored = %d after the passes, want one", n)
	}
}
