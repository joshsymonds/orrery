package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// rollingBatch is the path of the integrate run that claims the tasks the rolling tests build on.
const rollingBatch = "plan/S2/integrate"

// The Results an ended integrate run of rollingBatch records: one composing task 1, one composing task 2 and leaving
// task 1 out, and one that does not decode, its composed list being a string.
const (
	rollingComposed = `{"base":"base-1","candidate":"cand-1","composed":[{"task":1,"commit":"c1"}],"leftOut":[]}`
	rollingLeftOut  = `{"base":"base-1","candidate":"cand-2","composed":[{"task":2,"commit":"c2"}],` +
		`"leftOut":[{"task":1,"reason":"T1 overlaps T2 at a.go"}]}`
	rollingUndecodable = `{"base":"base-1","candidate":"cand-1","composed":"task 1"}`
)

// rollingNode returns the build run of the task with seq.
func rollingNode(seq int64) Node {
	return Node{Run: store.NodeRun{ID: testRunID, Kind: kindBuild, Task: seq}}
}

// lostWake returns the wake a build of task gives while it waits on dep, which is lost for why, on an epic with no id
// whose tasks are at generation 0 (LostTrigger).
func lostWake(task, dep int64, why string) Action {
	id, cause := LostTrigger("", store.ChangeTask{Seq: task}, store.ChangeTask{Seq: dep}, why)
	return Action{Kind: ActWake, IDs: []string{id}, Reason: cause}
}

// rollingRows returns the rows of an epic at base-1 with tasks and runs.
func rollingRows(tasks []store.ChangeTask, runs []store.NodeRun) Rows {
	return Rows{Epic: store.ChangeRow{Base: "base-1", Tasks: tasks}, Runs: runs}
}

// rollingBatchRun returns the integrate run of rollingBatch in state, with result.
func rollingBatchRun(state, result string) store.NodeRun {
	return store.NodeRun{ID: "batch-1", Path: rollingBatch, Kind: kindIntegrate, State: state, Result: result}
}

// TestRollingIntegrateBuildWaitsForDependencies checks that a task that has not started waits for its dependencies
// while one is pending, and runs once they are all integrated or it has no dependency.
func TestRollingIntegrateBuildWaitsForDependencies(t *testing.T) {
	t.Parallel()
	building := store.ChangeTask{Seq: 2, Status: taskOpen, DependsOn: []int64{1}}
	claimed := []store.ChangeTask{{Seq: 1, Status: taskDone, Batch: rollingBatch}, building}
	cases := []decideCase{
		{
			"open dependency gives none",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 1, Status: taskOpen}, building}, nil),
			Action{Kind: ActNone},
		},
		{
			"done unclaimed dependency gives none",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 1, Status: taskDone}, building}, nil),
			Action{Kind: ActNone},
		},
		{
			"dependency claimed by a running integrate run gives none",
			rollingNode(2),
			rollingRows(claimed, []store.NodeRun{rollingBatchRun(store.NodeRunning, "")}),
			Action{Kind: ActNone},
		},
		{
			"dependency claimed by a parked integrate run gives none",
			rollingNode(2),
			rollingRows(claimed, []store.NodeRun{rollingBatchRun(store.NodeParked, "")}),
			Action{Kind: ActNone},
		},
		{
			"dependency claimed by an ended run that composed it runs",
			rollingNode(2),
			rollingRows(claimed, []store.NodeRun{rollingBatchRun(runEnded, rollingComposed)}),
			Action{Kind: ActRun},
		},
		{
			"task with no dependency runs",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 2, Status: taskOpen}}, nil),
			Action{Kind: ActRun},
		},
		{
			"started task with a pending dependency runs",
			rollingNode(2),
			rollingRows([]store.ChangeTask{
				{Seq: 1, Status: taskOpen},
				{Seq: 2, Status: taskOpen, DependsOn: []int64{1}, Build: store.TaskBuild{Stage: "implement"}},
			}, nil),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestRollingIntegrateBuildWakesOnLostDependency checks that a task that has not started gives the wake of the trigger
// naming its first lost dependency in DependsOn order, lost whatever the others are doing, and no gap.
func TestRollingIntegrateBuildWakesOnLostDependency(t *testing.T) {
	t.Parallel()
	building := store.ChangeTask{Seq: 2, Status: taskOpen, DependsOn: []int64{1}}
	claimed := []store.ChangeTask{{Seq: 1, Status: taskDone, Batch: rollingBatch}, building}
	cases := []decideCase{
		{
			"failed dependency wakes the planner",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 1, Status: taskFailed}, building}, nil),
			lostWake(2, 1, "it failed"),
		},
		{
			"dependency that ended as a gap wakes the planner",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 1, Status: taskGap}, building}, nil),
			lostWake(2, 1, "it ended as a gap"),
		},
		{
			"dependency left out of its ended batch waits, since the batch's end sends it back",
			rollingNode(2),
			rollingRows(
				[]store.ChangeTask{{Seq: 1, Status: taskDone, Batch: rollingBatch}, building},
				[]store.NodeRun{rollingBatchRun(runEnded, rollingLeftOut)},
			),
			Action{Kind: ActNone},
		},
		{
			"dependency claimed by an ended run whose result does not decode wakes the planner",
			rollingNode(2),
			rollingRows(claimed, []store.NodeRun{rollingBatchRun(runEnded, rollingUndecodable)}),
			lostWake(2, 1, "its batch "+rollingBatch+" has a result that does not decode"),
		},
		{
			"first lost dependency in DependsOn order names the reason",
			rollingNode(3),
			rollingRows([]store.ChangeTask{
				{Seq: 1, Status: taskFailed},
				{Seq: 2, Status: taskGap},
				{Seq: 3, Status: taskOpen, DependsOn: []int64{2, 1}},
			}, nil),
			lostWake(3, 2, "it ended as a gap"),
		},
		{
			"lost dependency wakes past a pending one",
			rollingNode(3),
			rollingRows([]store.ChangeTask{
				{Seq: 1, Status: taskOpen},
				{Seq: 2, Status: taskFailed},
				{Seq: 3, Status: taskOpen, DependsOn: []int64{1, 2}},
			}, nil),
			lostWake(3, 2, "it failed"),
		},
	}
	checkDecisions(t, Build{}, cases)
}

// TestRollingIntegrateLostDependencyWakesOnce checks that a lost dependency whose trigger the epic holds gives no
// second wake and leaves the build waiting, that the next lost dependency still wakes the planner for itself, that an
// epic in an ended phase gives no wake, that a loss after the dependency was reopened has a trigger of its own, and that
// a task the planner climbed with fail_task before it started runs without waiting.
func TestRollingIntegrateLostDependencyWakesOnce(t *testing.T) {
	t.Parallel()
	tasks := []store.ChangeTask{
		{Seq: 1, Status: taskFailed},
		{Seq: 2, Status: taskGap},
		{Seq: 3, Status: taskOpen, DependsOn: []int64{1, 2}},
	}
	first, _ := LostTrigger("", tasks[2], tasks[0], "it failed")
	second, _ := LostTrigger("", tasks[2], tasks[1], "it ended as a gap")
	woken := func(ids ...string) Rows {
		rows := rollingRows(tasks, nil)
		rows.Woken = ids
		return rows
	}
	ended := rollingRows(tasks, nil)
	ended.Epic.Phase = phaseEndedWithGaps
	cases := []decideCase{
		{"first loss woken wakes for the second", rollingNode(3), woken(first), lostWake(3, 2, "it ended as a gap")},
		{"every loss woken waits", rollingNode(3), woken(first, second), Action{Kind: ActNone}},
		{"ended epic waits", rollingNode(3), ended, Action{Kind: ActNone}},
	}
	checkDecisions(t, Build{}, cases)

	climbed := tasks[2]
	climbed.Build = store.ClimbedBuild(climbed.Build, 2, "the planner starts it without T1 and T2")
	started := rollingRows([]store.ChangeTask{tasks[0], tasks[1], climbed}, nil)
	checkDecisions(t, Build{}, []decideCase{
		{"a task a fail_task climbed before it started runs without its dependencies", rollingNode(3), started,
			Action{Kind: ActRun}},
	})

	reopened := tasks[0]
	reopened.Generation = 1
	if again, _ := LostTrigger("", tasks[2], reopened, "it failed"); again == first {
		t.Errorf("LostTrigger after a reopen = %q, the id of the loss before it", again)
	}
}
