package build

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// restoreChecking sets version number of task 1 back to checking, unsettled, in the store file. A release before
// store.supersedeChecking left an older version checking when a newer one that sets evidence was written, so a store
// written then can hold two checking versions of one task.
func restoreChecking(t *testing.T, f *passFixture, number int64) {
	t.Helper()
	db, err := pgtest.Open(t, f.dbPath)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	if _, err := pgtest.ExecContext(f.ctx, db,
		"UPDATE epic_task_versions SET state = 'checking', refusal = '', settled = 0 "+
			"WHERE epic = $1 AND task = 1 AND version = $2", passEpic, number,
	); err != nil {
		t.Fatalf("restore version %d checking: %v", number, err)
	}
}

// TestTaskVersionEachCheckingVersionRunsItsOwnRed: a task holds two checking versions, as a store written before
// store.supersedeChecking can, both written before the task started. The fresh red run judges the oldest, version 2,
// and settles it; the build stays on its attempt and rerun and moves back to red for version 3. That red run is held to
// version 3's item, so the run version 2's red stored under the unit is not one version 3 can use, and a new run starts
// under an id of its own. Before, both runs had the id of the unit's attempt and rerun: the pass asked for the run that
// id already named, RunTask returned the stored run and started nothing, and the build sat at red on every pass.
func TestTaskVersionEachCheckingVersionRunsItsOwnRed(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	approachWithItem(t, f, redCheckItem())
	approachWithItem(t, f, approachCheckItem())
	restoreChecking(t, f, 2)

	f.pass()
	first := f.lastCheck()
	if first.Path != store.OrdinaryReceiptPath(1, f.task().Generation, StageRed, 0) {
		t.Fatalf("first run %+v, want red", first)
	}
	if task := f.task(); task.RunItem(StageRed).Conclusion != redCheckItem().Conclusion ||
		first.ID != ordinaryCheckID(passEpic, task, task.Build.Rerun) {
		t.Fatalf("wrong capture for first checking item: %+v", first)
	}
	f.finishCheck(first.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()

	task := f.task()
	if state, _ := versionState(t, task, 2); state != store.VersionApplied {
		t.Fatalf("version 2 is %q, want applied by the first red run", state)
	}
	if checking, ok := task.Checking(); !ok || checking.Version != 3 {
		t.Fatalf("Checking() = %+v, %t, want version 3", checking, ok)
	}
	second := f.lastCheck()
	if second.ID == first.ID || second.Path != store.OrdinaryReceiptPath(1, f.task().Generation, StageRed, 0) {
		t.Fatalf("red run for version 3 %+v, want a red run under an id other than version 2's %s", second, first.ID)
	}
	if task := f.task(); task.RunItem(StageRed).Conclusion != approachCheckItem().Conclusion ||
		second.ID != ordinaryCheckID(passEpic, task, task.Build.Rerun) {
		t.Fatalf("wrong capture for second checking item: %+v", second)
	}
	f.finishCheck(second.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	task = f.task()
	if state, _ := versionState(t, task, 3); state != store.VersionApplied {
		t.Errorf("version 3 is %q, want applied by its own red run", state)
	}
	if task.Build.Stage == StageRed || task.Versions[1].RedRun != second.ID {
		t.Errorf(
			"build at %q with red run %q, want past red with red run %s",
			task.Build.Stage,
			task.Versions[1].RedRun,
			second.ID,
		)
	}
}

// TestTaskVersionChangeOfApproachAtRedStartsItsOwnTry: with no store rows from before store.supersedeChecking, a
// change of approach that sets evidence while the build is at red, after the red run of the checking version it
// supersedes has ended, does not reach the same red unit: it starts the next try, so version 3's red run is on another
// attempt, under another id, and settles version 3.
func TestTaskVersionChangeOfApproachAtRedStartsItsOwnTry(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	f.carryRerun(redCheckRerun(t))
	f.pass()
	first := f.lastCheck()
	from := f.task().Build
	if first.Path != store.OrdinaryReceiptPath(1, f.task().Generation, StageRed, 0) || from.Stage != StageRed {
		t.Fatalf("run %+v with build at %q, want version 2's red run with the build at red", first, from.Stage)
	}
	f.finishCheck(first.ID, store.NodeCheckEnd{Exit: 1})
	approachWithItem(t, f, approachCheckItem())

	task := f.task()
	if state, _ := versionState(t, task, 2); state != store.VersionRefused {
		t.Fatalf("version 2 is %q, want refused as superseded", state)
	}
	if task.Build.Attempt <= from.Attempt {
		t.Fatalf("build attempt %d after the change of approach, want past %d", task.Build.Attempt, from.Attempt)
	}
	f.pass()
	second := f.lastCheck()
	if second.ID == first.ID || second.Path != store.OrdinaryReceiptPath(1, f.task().Generation, StageRed, 0) {
		t.Fatalf("red run for version 3 %+v, want a red run under an id other than version 2's %s", second, first.ID)
	}
	f.finishCheck(second.ID, store.NodeCheckEnd{Exit: 1})
	f.pass()
	if state, _ := versionState(t, f.task(), 3); state != store.VersionApplied {
		t.Errorf("version 3 is %q, want applied", state)
	}
}
