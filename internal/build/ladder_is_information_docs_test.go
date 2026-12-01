package build

import (
	"os"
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
