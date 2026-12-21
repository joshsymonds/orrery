package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// closureConclusion is the conclusion of a closure item in these tests.
const closureConclusion = "the findings this task corrects are closed"

// closureRolePara is the paragraph role.md gives the planner on when a task may carry evidence of kind closure.
const closureRolePara = "A task planned for a ledger trigger whose correction only changes tests, such as deleting, " +
	"merging, renaming or re-timing tests for a reviewer's finding about the tests, and whose files are all test files, may " +
	"carry evidence of kind closure: its conclusion names the findings it corrects, and every other field is empty. " +
	"A closure task changes only tests, and its reviewers read its change. A closure task runs no red and no green; " +
	"it moves from its gate to review, and the round's closure check settles it. The check refuses kind closure " +
	"outside a correction round and on a Requirement's or an amendment's item."

func TestCheckClosureEvidenceKind(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	t.Run("the planner check refuses the kind outside a correction round with a message naming the rule",
		func(t *testing.T) {
			t.Parallel()
			task := Task{
				Title:       "T",
				Deliverable: "a deliverable",
				Files:       []string{"internal/x/x_test.go"},
				Evidence:    evidence.Item{Kind: evidence.KindClosure, Conclusion: closureConclusion},
			}
			const line = `tasks[0] "T" evidence.kind: closure is only for a task planned in a correction round; ` +
				`this epic is in phase accepted`
			checkLines(t, checkClosureTasks(Return{Tasks: []Task{task}}, "accepted"), line)
			// The return check of a planner step runs the same rule on the return, so the return is refused with the line.
			const plan = `{"status":"done","decisions":[],"tasks":[{"title":"T","deliverable":"d",` +
				`"files":["internal/x/x_test.go"],"requirements":["R1"],"gate":"check",` +
				`"evidence":"{\"writer\":\"feature\",\"writer_reason\":\"Correct tests\",` +
				`\"primary\":{\"kind\":\"closure\",\"conclusion\":\"c\"}}"}],"outline":"o","questions":[],"verification":` + runnerSelection + `,"outcome":"work"}`
			epic := store.ChangeRow{Phase: "accepted", Requirements: []store.ChangeRequirement{{ID: "R1"}}}
			check := returnCheck(context.Background(), epic, store.Review{}, testResolver{}, false, nil)
			got := check(t.Context(), json.RawMessage(plan))
			if want := []string{line}; !reflect.DeepEqual(got, want) {
				t.Errorf("returnCheck() = %q, want %q", got, want)
			}
		})
	t.Run("in a correction round a task naming test files of any layout may carry the kind", func(t *testing.T) {
		t.Parallel()
		task := validTask("T", "src/test/scala/FooSpec.scala", "android/app/src/test/x/ATest.kt")
		task.Evidence = evidence.Item{Kind: evidence.KindClosure, Conclusion: closureConclusion}
		ret := Return{Tasks: []Task{task}}
		checkLines(t, checkClosureTasks(ret, phaseCorrecting))
		checkLines(t, checkPlan(ret, nil))
		// The return check of a planner step runs the same rules on the return, so the return passes.
		const plan = `{"status":"done","decisions":[],"tasks":[{"title":"T","deliverable":"d",` +
			`"files":["src/FooSpec.scala","android/app/src/test/X.kt"],"requirements":["R1"],"gate":"check",` +
			`"evidence":"{\"writer\":\"feature\",\"writer_reason\":\"Correct tests\",` +
			`\"primary\":{\"kind\":\"closure\",\"conclusion\":\"c\"}}"}],"outline":"o","questions":[],"verification":` + runnerSelection + `,"outcome":"work"}`
		epic := store.ChangeRow{Phase: phaseCorrecting, Requirements: []store.ChangeRequirement{{ID: "R1"}}}
		check := returnCheck(context.Background(), epic, store.Review{}, testResolver{}, false, nil)
		if got := check(t.Context(), json.RawMessage(plan)); len(got) != 0 {
			t.Errorf("returnCheck() = %q, want no refusal", got)
		}
	})
	t.Run("an amendment's item of kind closure is refused", func(t *testing.T) {
		t.Parallel()
		item := amendedItem(closureConclusion)
		item.Kind = evidence.KindClosure
		ret := Return{Actions: []EngineAction{{
			Kind: store.ActionAmendEvidence, Requirement: "R1", Item: item, Reason: "r",
		}}}
		checkLines(t, checkPlan(ret, nil),
			`actions[0] "amend_evidence" item.kind: closure is for a task in a correction round only; `+
				`a Requirement's or an amendment's item is test, capture or supplied`)
	})
	t.Run("the planner role says when to use the kind", func(t *testing.T) {
		t.Parallel()
		if !strings.Contains(role, closureRolePara) {
			t.Errorf("role text lacks the paragraph on when to use the closure kind")
		}
	})
}
