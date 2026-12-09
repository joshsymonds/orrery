package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// guardsEpic is the accepted epic at base main that the guard tests plan the tasks of.
const guardsEpic = "orrery-1a2b3c4/epic-guards"

// TestPlannedTestChangesReadBackInPositionOrder plans a task with test changes out of path order and a task without
// any, and reads both back through Epic: each task keeps its paths in the order the plan gave them, and the task
// without any has none.
func TestPlannedTestChangesReadBackInPositionOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	row := fullEpic(guardsEpic)
	row.Base = "main"
	createEpic(t, s, row)
	if _, err := s.ClaimTurn(ctx, guardsEpic, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := plannedTurn()
	plan.Tasks[0].TestChanges = []string{"internal/store/zeta_test.go", "internal/store/alpha_test.go"}
	plan.Tasks[1].TestChanges = nil
	if err := s.CompleteTurn(ctx, guardsEpic, 1, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}

	got, err := s.Epic(ctx, guardsEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if len(got.Tasks) != 2 {
		t.Fatalf("tasks read back = %d, want 2", len(got.Tasks))
	}
	want := [][]string{{"internal/store/zeta_test.go", "internal/store/alpha_test.go"}, nil}
	for i, task := range got.Tasks {
		if !reflect.DeepEqual(task.TestChanges, want[i]) {
			t.Errorf("task %d test changes = %v, want %v", task.Seq, task.TestChanges, want[i])
		}
	}
}

// TestSetTaskBuildStoresGuardAndRefusesAnotherGuard writes a build with a guard refusal and reads it back as the
// stored build. A write from the same build with another guard is ErrTaskMoved and leaves the build as it was.
func TestSetTaskBuildStoresGuardAndRefusesAnotherGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)

	from := buildTaskOf(t, s, 1).Build
	to := TaskBuild{Stage: "red", Base: buildBase, Guard: "refused: the test changes no test"}
	if err := s.SetTaskBuild(ctx, buildEpic, 1, from, to); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}
	if got := buildTaskOf(t, s, 1).Build; got != to {
		t.Errorf("build after SetTaskBuild = %+v, want %+v", got, to)
	}

	before := rowsOf(t, s.db.DB, "epic_tasks")
	stale := to
	stale.Guard = "refused: another refusal"
	err := s.SetTaskBuild(ctx, buildEpic, 1, stale, TaskBuild{Stage: "implement", Base: buildBase, Guard: ""})
	if !errors.Is(err, ErrTaskMoved) {
		t.Fatalf("SetTaskBuild from another guard: err = %v, want ErrTaskMoved", err)
	}
	if got := rowsOf(t, s.db.DB, "epic_tasks"); !reflect.DeepEqual(got, before) {
		t.Errorf("epic_tasks after refused SetTaskBuild = %v, want %v", got, before)
	}
}
