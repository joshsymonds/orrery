package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// closingRows returns the rows of an epic whose planner turn 1 returned complete with T1 claiming R1, under the running
// plan run at plan with mark 0, whose batch at batchPath has composed T1 at testRev with the planner's selection
// recorded, still running before its advance.
func closingRows() (store.NodeRun, Rows) {
	verified := SettlePlannedVerification("planner turn 1", plannedSelection, plannedGates(), plannedScope())
	run := store.NodeRun{
		ID: testRunID, Path: batchPath, Kind: kindIntegrate, State: store.NodeRunning, Attempt: 1,
		Revision: testRev, RefsChecked: true, Result: withRecorded(unverifiedOne, &verified, nil),
	}
	plan := store.NodeRun{Path: "plan", Kind: "plan", State: store.NodeRunning}
	epic := store.ChangeRow{
		Base: "base-1", StoredBase: "base-1", DoneGates: []string{"just check", "just lint"},
		Requirements: []store.ChangeRequirement{{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}},
		Tasks:        []store.ChangeTask{{Seq: 1, Turn: 1, Status: taskDone, Batch: batchPath, Requirements: []string{"R1"}}},
		Turns:        []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: outcomeComplete}},
	}
	return run, Rows{Epic: epic, Runs: []store.NodeRun{plan, run}}
}

// TestClosesPlanOnTheDeclaredCompletion: the planner's complete turn with T1 closes the plan once T1's batch passes, so
// no second planner turn is asked for.
func TestClosesPlanOnTheDeclaredCompletion(t *testing.T) {
	t.Parallel()
	run, rows := closingRows()
	if !ClosesPlan(run, rows) {
		t.Fatal("the planner declared the plan complete and its only task integrated, yet the plan does not close")
	}
}

// TestClosesPlanReturnsSurprisesToThePlanner: anything the planner's complete turn did not foresee leaves the plan open,
// so the batch's end wakes the planner as before.
func TestClosesPlanReturnsSurprisesToThePlanner(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*store.NodeRun, *Rows){
		"the last turn planned more work": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Turns[0].Outcome = "work"
		},
		"a turn is running": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Turns = append(rows.Epic.Turns, store.EpicTurn{Seq: 2, State: turnRunning})
		},
		"the complete turn is at the plan's mark": func(_ *store.NodeRun, rows *Rows) {
			rows.Runs[0].Mark = 1
		},
		"a trigger is pending":        func(_ *store.NodeRun, rows *Rows) { rows.Pending = 1 },
		"a planner action is pending": func(_ *store.NodeRun, rows *Rows) { rows.Actions = 1 },
		"an amendment is pending":     func(_ *store.NodeRun, rows *Rows) { rows.AmendActions = 1 },
		"a task is open": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Tasks = append(rows.Epic.Tasks, store.ChangeTask{Seq: 2, Turn: 1, Status: taskOpen})
		},
		"a task failed": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Tasks = append(rows.Epic.Tasks, store.ChangeTask{Seq: 2, Turn: 1, Status: taskFailed})
		},
		"a task ended as a gap": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Tasks = append(rows.Epic.Tasks, store.ChangeTask{Seq: 2, Turn: 1, Status: taskGap})
		},
		"a done task is not integrated": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Tasks = append(rows.Epic.Tasks, store.ChangeTask{Seq: 2, Turn: 1, Status: taskDone})
		},
		"the batch left a task out": func(run *store.NodeRun, _ *Rows) {
			run.Result = composedLeftOut()
		},
		"a Requirement is claimed by no task": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Requirements = append(rows.Epic.Requirements,
				store.ChangeRequirement{ID: "R2", Text: "lint is clean", Item: evidenceItem("lint is clean")})
		},
		"the selection named something that is not there": func(run *store.NodeRun, _ *Rows) {
			verified := Verification{Step: "planner turn 1", Ignored: []string{"gate vet, which is not a Done gate"}}
			run.Result = withRecorded(unverifiedOne, &verified, nil)
		},
		"the selection is missing": func(run *store.NodeRun, _ *Rows) {
			verified := Verification{Step: "planner turn 1", Unplanned: "no selection"}
			run.Result = withRecorded(unverifiedOne, &verified, nil)
		},
		"no plan runs over the batch": func(_ *store.NodeRun, rows *Rows) {
			rows.Runs = rows.Runs[1:]
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, rows := closingRows()
			change(&run, &rows)
			if ClosesPlan(run, rows) {
				t.Error("the plan closes without the planner")
			}
		})
	}
}

// TestIntegratedUnbuilt: an ordinary plan is built once every Requirement is claimed by a done task that a passed batch
// integrated. No capture is read, so a plan whose Requirements were never captured at integration is built, and the
// release proves them.
func TestIntegratedUnbuilt(t *testing.T) {
	t.Parallel()
	run, rows := closingRows()
	if got := IntegratedUnbuilt(rows); len(got) != 1 {
		t.Fatalf("IntegratedUnbuilt before the batch ends = %v, want R1 unbuilt", got)
	}
	run.State, run.Outcome = store.NodeEnded, outcomePassed
	rows.Runs[1] = run
	if got := IntegratedUnbuilt(rows); len(got) != 0 {
		t.Fatalf("IntegratedUnbuilt after the batch passed = %v, want none", got)
	}
	rows.Epic.Requirements = append(rows.Epic.Requirements,
		store.ChangeRequirement{ID: "R2", Text: "the docs read well"},
		store.ChangeRequirement{ID: "R3", Text: "later", Item: evidenceItem("later")},
	)
	want := []string{"R2 names no evidence item", "R3 is claimed by no task a passed batch integrated"}
	if got := IntegratedUnbuilt(rows); !reflect.DeepEqual(got, want) {
		t.Fatalf("IntegratedUnbuilt = %v, want %v", got, want)
	}
	run.Outcome = outcomeFailed
	rows.Runs[1] = run
	rows.Epic.Requirements = rows.Epic.Requirements[:1]
	if got := IntegratedUnbuilt(rows); len(got) != 1 {
		t.Fatalf("IntegratedUnbuilt after the batch failed = %v, want R1 unbuilt", got)
	}
}
