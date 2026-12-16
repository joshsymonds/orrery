package build

import "testing"

// TestPassMakesNoHostCallBuildReportsMoved: PassTasks reports that it moved the build when it carries out an action on
// an open task, and reports that it moved nothing when no task moves.
func TestPassMakesNoHostCallBuildReportsMoved(t *testing.T) {
	t.Parallel()
	f := newTwoTaskFixture(t)
	if !f.runner.PassTasks(f.ctx, passEpic, []int64{2}).Moved {
		t.Error("PassTasks naming open task 2 = false, want true: it starts task 2's red run")
	}
	// The branch exists now and task 2 has its run, so a pass that names no open task has nothing to move.
	if f.runner.PassTasks(f.ctx, passEpic, []int64{9}).Moved {
		t.Error("PassTasks naming no open task = true, want false: nothing moved")
	}
}
