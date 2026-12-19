package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// closingRows returns the rows of an epic whose planner turn 1 returned complete with T1 claiming R1, under the running
// plan run at plan with mark 0, whose batch at batchPath has composed T1 at testRev with the planner's selection
// recorded, still running before its advance.
func closingRows() (store.NodeRun, Rows) {
	verified := SettlePlannedVerification(plannedTurn(), plannedSelection, plannedGates(), plannedScope())
	run := store.NodeRun{
		ID: testRunID, Path: batchPath, Kind: kindIntegrate, State: store.NodeRunning, Attempt: 1,
		Revision: testRev, RefsChecked: true, Result: withRecorded(unverifiedOne, &verified, nil),
	}
	plan := store.NodeRun{Path: "plan", Kind: "plan", State: store.NodeRunning}
	epic := store.ChangeRow{
		Base:       "base-1",
		StoredBase: "base-1",
		DoneGates:  []string{"just check", "just lint"},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		},
		Tasks: []store.ChangeTask{
			{Seq: 1, Turn: 1, Status: taskDone, Batch: batchPath, Requirements: []string{"R1"}},
		},
		Turns: []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: outcomeComplete}},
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
		"the verification is a step's choice, not the planner's": func(run *store.NodeRun, _ *Rows) {
			run.Result = composedOne()
		},
		"the batch composed nothing": func(run *store.NodeRun, _ *Rows) {
			verified, _ := recordedVerifications(run.Result)
			run.Result = withRecorded(
				`{"base":"base-1","candidate":"base-1","composed":[],"leftOut":[]}`,
				verified,
				nil,
			)
		},
		"a task's failed batch is below no passed batch": func(_ *store.NodeRun, rows *Rows) {
			rows.Epic.Tasks = append(rows.Epic.Tasks, store.ChangeTask{
				Seq: 2, Turn: 1, Status: taskDone, Batch: "plan/S0/integrate", Requirements: []string{"R1"},
			})
			rows.Runs = append(rows.Runs, store.NodeRun{
				ID:       "failed-elsewhere",
				Path:     "plan/S0/integrate",
				Kind:     kindIntegrate,
				State:    store.NodeEnded,
				Outcome:  outcomeFailed,
				Attempt:  1,
				Revision: "cand-elsewhere",
				Result:   `{"base":"base-1","candidate":"cand-elsewhere","composed":[{"task":2,"commit":"c2"}],"leftOut":[]}`,
			})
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

// fixForwardRows returns the rows of an epic whose batch at failedPath composed T1, which claims R1, into cand-a on the
// stored base base-1 and failed, and whose batch at batchPath composed the fix T2 on cand-a into testRev and runs
// before its advance. The failed batch keeps T1 claimed, as a batch's end sends back only the tasks it left out. The
// planner's turn 2 planned T2 and returned complete.
func fixForwardRows() (store.NodeRun, Rows) {
	const failedPath = "plan/S9/integrate"
	verified := SettlePlannedVerification(plannedTurn(), plannedSelection, plannedGates(), plannedScope())
	failed := store.NodeRun{
		ID: "batch-a", Path: failedPath, Kind: kindIntegrate, State: store.NodeEnded, Outcome: outcomeFailed,
		Attempt: 1, Revision: "cand-a", RefsChecked: true, Result: withRecorded(
			`{"base":"base-1","candidate":"cand-a","composed":[{"task":1,"commit":"c1"}],"leftOut":[]}`,
			&verified,
			nil,
		),
	}
	fix := store.NodeRun{
		ID: testRunID, Path: batchPath, Kind: kindIntegrate, State: store.NodeRunning, Attempt: 1, Revision: testRev,
		RefsChecked: true, Result: withRecorded(
			`{"base":"cand-a","candidate":"rev-1","composed":[{"task":2,"commit":"c2"}],"leftOut":[]}`, &verified, nil),
	}
	plan := store.NodeRun{Path: "plan", Kind: "plan", State: store.NodeRunning}
	epic := store.ChangeRow{
		Base:       "base-1",
		StoredBase: "base-1",
		DoneGates:  []string{"just check", "just lint"},
		Requirements: []store.ChangeRequirement{
			{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")},
		},
		Tasks: []store.ChangeTask{
			{Seq: 1, Turn: 1, Status: taskDone, Batch: failedPath, Requirements: []string{"R1"}},
			{Seq: 2, Turn: 2, Status: taskDone, Batch: batchPath},
		},
		Turns: []store.EpicTurn{
			{Seq: 1, State: turnSucceeded, Outcome: "work"}, {Seq: 2, State: turnSucceeded, Outcome: outcomeComplete},
		},
	}
	return fix, Rows{Epic: epic, Runs: []store.NodeRun{plan, failed, fix}}
}

// TestFixForwardAfterAFailedBatchClosesThePlan: a passed batch composed on a failed batch's candidate lands the failed
// batch's tasks with its own, so the plan closes on it and then ends built, before and after the advance moves the stored
// base. A batch that composed on the stored base instead lands nothing of the failed batch.
func TestFixForwardAfterAFailedBatchClosesThePlan(t *testing.T) {
	t.Parallel()
	fix, rows := fixForwardRows()
	if got := IntegratedUnbuilt(rows); !reflect.DeepEqual(got, []string{
		"R1 is claimed by no task a passed batch integrated",
	}) {
		t.Errorf("IntegratedUnbuilt before the fix passed = %q, want R1 unbuilt", got)
	}
	if !ClosesPlan(fix, rows) {
		t.Error("the fix-forward batch does not close the plan its planner declared complete")
	}
	fix.State, fix.Outcome = store.NodeEnded, outcomePassed
	rows.Runs[2] = fix
	if got := IntegratedUnbuilt(rows); len(got) != 0 {
		t.Errorf("IntegratedUnbuilt after the fix passed = %q, want none", got)
	}
	rows.Epic.StoredBase = testRev
	if got := IntegratedUnbuilt(rows); len(got) != 0 {
		t.Errorf("IntegratedUnbuilt after the advance moved the stored base = %q, want none", got)
	}

	onStored, storedRows := fixForwardRows()
	onStored.Result = strings.Replace(onStored.Result, `"base":"cand-a"`, `"base":"base-1"`, 1)
	storedRows.Runs[2] = onStored
	if ClosesPlan(onStored, storedRows) {
		t.Error("a batch that did not compose on the failed candidate closes the plan without T1")
	}
	onStored.State, onStored.Outcome = store.NodeEnded, outcomePassed
	storedRows.Runs[2] = onStored
	if got := IntegratedUnbuilt(storedRows); len(got) != 1 {
		t.Errorf("IntegratedUnbuilt with T1 on no passed candidate = %q, want R1 unbuilt", got)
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
