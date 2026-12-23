package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// assignedRows is closingRows for a Change whose T1 was inserted at acceptance: no planner turn exists.
func assignedRows() (store.NodeRun, Rows) {
	run, rows := closingRows()
	verified := SettleAssignment(plannedGates(), plannedScope())
	run.Result = withRecorded(unverifiedOne, &verified, nil)
	rows.Epic.Turns, rows.Epic.Tasks[0].Turn = nil, 0
	rows.Runs[0].Kind, rows.Runs[1] = "engineer", run
	return run, rows
}

func TestDirectAssignmentCompletesItsPlan(t *testing.T) {
	t.Parallel()
	run, rows := assignedRows()
	if !ClosesPlan(run, rows) || planComplete(-1, rows) {
		t.Fatal("the delivered assignment asks for a planner")
	}
	for name, change := range map[string]func(*Rows){
		"an ordinary Change with no turn": func(rows *Rows) { rows.Epic.Tasks[0].Turn = 1 },
		"a later plan":                    func(rows *Rows) { rows.Runs[0].Kind = kindPlan },
		"a planner turn is running": func(rows *Rows) {
			rows.Epic.Turns = []store.EpicTurn{{Seq: 1, State: turnRunning}}
		},
		"a planner turn planned more work": func(rows *Rows) {
			rows.Epic.Turns = []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: "work"}}
		},
		"a turn with no step claims the assignment": func(rows *Rows) {
			rows.Epic.Turns = []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: "assigned"}}
		},
		"a trigger is pending": func(rows *Rows) { rows.Pending = 1 },
		"the task is open":     func(rows *Rows) { rows.Epic.Tasks[0].Status = taskOpen },
	} {
		run, rows := assignedRows()
		change(&rows)
		if ClosesPlan(run, rows) || planComplete(rows.Runs[0].Mark, rows) {
			t.Errorf("%s: the plan completed", name)
		}
	}
}

// TestAssignmentVerificationSkipsNothing: a stored assignment is trusted without a turn only while it runs everything.
func TestAssignmentVerificationSkipsNothing(t *testing.T) {
	t.Parallel()
	node := takeNode(testRev, takeMerge)
	node.Run.RefsChecked = true
	rows := Rows{Epic: reproEpic(), Checks: gatesPassed()}
	scope := VerifyScopeOf(node.Run, rows, 0)
	for name, tc := range map[string]struct {
		change func(*Verification)
		want   ActionKind
	}{
		"complete":     {func(*Verification) {}, ActRepro},
		"two sources":  {func(v *Verification) { v.Turn = 1 }, ActEnd},
		"no source":    {func(v *Verification) { v.Assignment = false }, ActEnd},
		"skipped gate": {func(v *Verification) { v.Gates[0].Run = false }, ActEnd},
		"skipped reproduction": {func(v *Verification) {
			v.Reproductions = []ReproductionChoice{{Requirement: "R1", Reason: "no"}}
		}, ActEnd},
	} {
		verified := SettleAssignment(plannedGates(), scope)
		if verified.Turn != 0 || verified.Step != "Director assignment" || verified.Unplanned != "" ||
			verified.Deferred != DeferredToRelease || len(verified.Gates) != len(plannedGates()) {
			t.Fatalf("assignment verification = %+v", verified)
		}
		tc.change(&verified)
		node.Run.Result = withRecorded(takeMerge, &verified, nil)
		if act := (TakeMain{}).Decide(node, rows); act.Kind != tc.want {
			t.Errorf("%s: take main = %+v, want %s", name, act, tc.want)
		}
		recorded, _ := recordedVerifications(node.Run.Result)
		if trusted := recorded.Unplanned == ""; trusted != (tc.want == ActRepro) {
			t.Errorf("%s: integration reads %+v", name, recorded)
		}
	}
}
