package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// anyAttemptPending returns task 1 open, which task 2 waits for.
func anyAttemptPending() store.ChangeTask {
	return store.ChangeTask{Seq: 1, Turn: 1, Status: taskOpen}
}

// anyAttemptTask returns task 2, open and naming task 1 in depends_on, built as build, with rungs as its tries.
func anyAttemptTask(build store.TaskBuild, rungs ...store.TaskRung) store.ChangeTask {
	return store.ChangeTask{Seq: 2, Turn: 1, Status: taskOpen, DependsOn: []int64{1}, Build: build, Rungs: rungs}
}

// anyAttemptRows returns the rows of an epic with task and dependency. When integrated is true the dependency is done
// and its batch composed it, and when it is false the dependency is still open.
func anyAttemptRows(task store.ChangeTask, dependency store.ChangeTask, integrated bool) Rows {
	if !integrated {
		return rollingRows([]store.ChangeTask{dependency, task}, nil)
	}
	dependency.Status, dependency.Batch = taskDone, rollingBatch
	return rollingRows(
		[]store.ChangeTask{dependency, task},
		[]store.NodeRun{rollingBatchRun(runEnded, rollingComposed)},
	)
}

// TestDependsOnAnyAttemptSendBackWaits checks that a send_back's try waits for its depends_on while one is pending, and
// runs once it is integrated. A send_back lands the task on attempt 1 of a new generation, the only attempt it reaches.
func TestDependsOnAnyAttemptSendBackWaits(t *testing.T) {
	t.Parallel()
	sentBack := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 1, Failure: "reopened"}
	rungs := []store.TaskRung{{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedBySendBack}}
	task := anyAttemptTask(sentBack, rungs...)
	cases := []decideCase{
		{
			"send_back's try at attempt 1 waits while its dependency is pending",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), false),
			Action{Kind: ActNone},
		},
		{
			"send_back's try at attempt 1 runs once its dependency is integrated",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), true),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptRetryTaskWaits checks that a try a retry_task started waits for its depends_on at attempt 2
// while one is pending, and runs once it is integrated. The try follows the try an orchestrator decision parked, and
// starts only once the planner's retry_task releases that park.
func TestDependsOnAnyAttemptRetryTaskWaits(t *testing.T) {
	t.Parallel()
	retried := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 2}
	rungs := []store.TaskRung{
		{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Outcome: store.RungFailed},
		{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByFailDecision},
	}
	task := anyAttemptTask(retried, rungs...)
	cases := []decideCase{
		{
			"retry_task's try at attempt 2 waits while its dependency is pending",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), false),
			Action{Kind: ActNone},
		},
		{
			"retry_task's try at attempt 2 runs once its dependency is integrated",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), true),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptRetryTaskCopiedMovedByWaits checks that a try a retry_task started waits for its depends_on at
// attempt 2 while one is pending, and runs once it is integrated, whatever moved_by its row copied from the try before
// it: a unit or a finding, as a retry_task after a repeated failure leaves it.
func TestDependsOnAnyAttemptRetryTaskCopiedMovedByWaits(t *testing.T) {
	t.Parallel()
	retried := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 2}
	cases := make([]decideCase, 0, 4)
	for _, movedBy := range []string{store.MovedByUnit, store.MovedByFinding} {
		rungs := []store.TaskRung{
			{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Outcome: store.RungFailed},
			{Rung: 2, Kind: store.RungAttempt, MovedBy: movedBy},
		}
		task := anyAttemptTask(retried, rungs...)
		cases = append(cases,
			decideCase{
				"retry_task's try moved by " + movedBy + " waits while its dependency is pending",
				rollingNode(2),
				anyAttemptRows(task, anyAttemptPending(), false),
				Action{Kind: ActNone},
			},
			decideCase{
				"retry_task's try moved by " + movedBy + " runs once its dependency is integrated",
				rollingNode(2),
				anyAttemptRows(task, anyAttemptPending(), true),
				Action{Kind: ActRun},
			},
		)
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptChangeApproachWaits checks that a change of approach's try waits for its depends_on at attempt
// 2 while one is pending, and runs once it is integrated.
func TestDependsOnAnyAttemptChangeApproachWaits(t *testing.T) {
	t.Parallel()
	approached := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 2}
	rungs := []store.TaskRung{
		{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Outcome: store.RungFailed},
		{Rung: 2, Kind: store.RungApproach, Cause: "the planner's change of approach: a new plan"},
	}
	task := anyAttemptTask(approached, rungs...)
	cases := []decideCase{
		{
			"change of approach's try at attempt 2 waits while its dependency is pending",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), false),
			Action{Kind: ActNone},
		},
		{
			"change of approach's try at attempt 2 runs once its dependency is integrated",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), true),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptLostDependencyWakes checks that a try a send_back or a retry_task started still wakes the
// planner once for a dependency lost while it waits, and that the build waits on it.
func TestDependsOnAnyAttemptLostDependencyWakes(t *testing.T) {
	t.Parallel()
	retried := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 2}
	retryRungs := []store.TaskRung{
		{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Outcome: store.RungFailed},
		{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByFailDecision},
	}
	sentBack := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 1}
	sentBackRungs := []store.TaskRung{{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedBySendBack}}
	cases := []decideCase{
		{
			"retry_task's try wakes the planner for a failed dependency",
			rollingNode(2),
			rollingRows([]store.ChangeTask{
				{Seq: 1, Turn: 1, Status: taskFailed},
				anyAttemptTask(retried, retryRungs...),
			}, nil),
			lostWake(2, 1, "it failed"),
		},
		{
			"send_back's try wakes the planner for a dependency that ended as a gap",
			rollingNode(2),
			rollingRows([]store.ChangeTask{
				{Seq: 1, Turn: 1, Status: taskGap},
				anyAttemptTask(sentBack, sentBackRungs...),
			}, nil),
			lostWake(2, 1, "it ended as a gap"),
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptClimbedUnstartedRuns checks that a task fail_task climbed before it started runs as it did,
// with its dependency pending, at attempt 2.
func TestDependsOnAnyAttemptClimbedUnstartedRuns(t *testing.T) {
	t.Parallel()
	climbed := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 2, Failure: "the planner failed it"}
	rungs := []store.TaskRung{
		{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Outcome: store.RungFailed},
		{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByFailTask},
	}
	task := anyAttemptTask(climbed, rungs...)
	cases := []decideCase{
		{
			"fail_task climbed task at attempt 2 runs beside its pending dependency",
			rollingNode(2),
			anyAttemptRows(task, anyAttemptPending(), false),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestDependsOnAnyAttemptStartedTryRuns checks that a planner-started try whose first unit has started is not held back
// by a pending dependency: once its step runs, once its implementer's step has ended, once its refs are set, or once
// it has rerun.
func TestDependsOnAnyAttemptStartedTryRuns(t *testing.T) {
	t.Parallel()
	rungs := []store.TaskRung{{Rung: 1, Kind: store.RungAttempt, MovedBy: store.MovedBySendBack}}
	running := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 1, Step: "step-1"}
	ended := store.TaskBuild{Stage: "green", Base: "base-1", Attempt: 1, Revision: "rev-1"}
	withRefs := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 1, Refs: "refs-1"}
	reran := store.TaskBuild{Stage: "implement", Base: "base-1", Attempt: 1, Rerun: 1}
	cases := []decideCase{
		{
			"send_back's try whose unit is running runs beside its pending dependency",
			rollingNode(2),
			anyAttemptRows(anyAttemptTask(running, rungs...), anyAttemptPending(), false),
			Action{Kind: ActRun},
		},
		{
			"send_back's try whose implementer step has ended runs beside its pending dependency",
			rollingNode(2),
			anyAttemptRows(anyAttemptTask(ended, rungs...), anyAttemptPending(), false),
			Action{Kind: ActRun},
		},
		{
			"send_back's try whose refs are set runs beside its pending dependency",
			rollingNode(2),
			anyAttemptRows(anyAttemptTask(withRefs, rungs...), anyAttemptPending(), false),
			Action{Kind: ActRun},
		},
		{
			"send_back's try that has rerun runs beside its pending dependency",
			rollingNode(2),
			anyAttemptRows(anyAttemptTask(reran, rungs...), anyAttemptPending(), false),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}
