package build

import (
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// Restore the persisted state of a wait recorded before split transactions
// updated after_tasks. The original decision and capture must survive repair.
func TestSplitWaitRestartsOnCurrentLeaves(t *testing.T) {
	t.Parallel()
	f := newWaitFixture(t)
	identify(t, f.repo)
	first := []int64{1}
	f.endOrchestrator(orchID(0, 0), orchReturn(t, map[string]any{
		"decision": "rerun", "after_tasks": []int64{2},
	}))
	f.runner.PassTasks(f.ctx, passEpic, first)
	waiting := f.task()
	receipts := f.receipts()
	starts := len(f.steps.starts)
	splitWaitPeer(t, f, 2)
	splitWaitPeer(t, f, 3)
	f.setBuild(waiting.Build)
	restarted := New(Config{
		Store: f.store, Steps: f.steps, Evidence: f.evidence, Checks: f.checks,
		Getenv: f.getenv, StateDir: f.stateDir, Now: passClock,
	})
	want := waiting.Build
	want.After = "5,6,4"
	checkWaiting := func() {
		t.Helper()
		restarted.PassTasks(f.ctx, passEpic, first)
		got := f.task()
		if got.Build != want || got.Generation != waiting.Generation || len(f.steps.starts) != starts ||
			!reflect.DeepEqual(f.receipts(), receipts) {
			t.Fatalf("wait repair changed work or left a stale dependency: %+v, starts %d, checks %v",
				got.Build, len(f.steps.starts), f.receipts())
		}
	}
	checkWaiting()
	base := f.base
	for _, seq := range []int64{4, 5} {
		base = commitOff(t, f.repo, base, "part"+decimal(seq), "done")
		f.integrateTask(seq, base)
		checkWaiting()
	}
	base = commitOff(t, f.repo, base, "last", "done")
	f.integrateTask(6, base)
	restarted.PassTasks(f.ctx, passEpic, first)
	check := f.lastCheck()
	if check.Revision != base || check.ID == receipts[0].ID || f.task().Build.Stage != StageRed ||
		len(f.steps.starts) != starts || len(f.receipts()) != len(receipts)+1 {
		t.Fatalf("want fresh red on %s before the writer, got %+v and build %+v", base, check, f.task().Build)
	}
	if prior, err := f.store.NodeCheck(f.ctx, receipts[0].ID); err != nil || !reflect.DeepEqual(prior, receipts[0]) {
		t.Fatalf("prior baseline changed: %+v, %v", prior, err)
	}
	f.finishCheck(check.ID, store.NodeCheckEnd{Exit: 1})
	restarted.PassTasks(f.ctx, passEpic, first)
	restarted.PassTasks(f.ctx, passEpic, first)
	if got := f.task(); got.Build.After != want.After || got.Build.Base != base || got.Build.Held != "" ||
		got.Generation != waiting.Generation || got.Build.Decisions != waiting.Build.Decisions ||
		len(f.steps.starts) != starts+1 || f.lastStart().Revision != base ||
		f.lastStart().ID != passStep(StageImplement, 1, 1) {
		t.Fatalf("want one chosen rerun on %s, got %+v and %d starts", base, got.Build, len(f.steps.starts))
	}
}

func splitWaitPeer(t *testing.T, f *passFixture, seq int64) {
	t.Helper()
	trigger := store.NodeTrigger{ID: "split-" + decimal(seq), Cause: "parallelize the remaining work"}
	if err := f.store.StartNodes(f.ctx, passEpic, nil, &trigger, passClock()); err != nil {
		t.Fatal(err)
	}
	task, _ := taskOf(f.epic(), seq)
	ladderRungTurn(t, f, store.PlannerTurnResult{
		Outline: trigger.Cause, Outcome: "work",
		Actions: []store.EpicActionInput{{
			Kind: store.ActionSplit, Task: seq, Reason: trigger.Cause,
			Split: []store.SplitTask{
				{Title: "Interface", Files: []string{"api.go"}, Claims: task.Requirements, Evidence: task.Evidence},
				{Title: "Implementation", Files: []string{"impl.go"}, Evidence: task.Evidence},
			},
		}},
	})
	ladderRungCarryApproach(t, f)
	if got, _ := taskOf(f.epic(), seq); got.Status != store.TaskSplit {
		t.Fatalf("T%d split refused", seq)
	}
}

func TestSplitWaitMixedCycles(t *testing.T) {
	t.Parallel()
	self := openPeer(1, "consumer")
	waiter := openPeer(2)
	waiter.Task.Build.Held, waiter.Task.Build.After = HeldWaiting, "3"
	parent := integrationOf(store.ChangeTask{Seq: 3, Status: store.TaskSplit}, nil)
	left, right := openPeer(4), openPeer(5)
	left.Task.SplitFrom, right.Task.SplitFrom = 3, 3
	left.Task.DependsOn = []int64{1}
	peers := []Peer{self, waiter, parent, left, right}
	if got := stateRefusals(afterRerun(t, 2), self.Task, peers); !slices.Equal(got,
		[]string{"after_tasks[0]: T2 waits on this task"}) {
		t.Errorf("wait on T2 would cycle through T4's plan dependency, got %q", got)
	}
	if got := stateRefusals(afterRerun(t, 3), self.Task, peers); parent.State == Pending || len(got) != 1 {
		t.Errorf("retired parent offered for a new wait: state %v, refusals %q", parent.State, got)
	}
	if got := stateRefusals(afterRerun(t, 5), self.Task, peers); len(got) != 0 {
		t.Errorf("independent sibling refused: %q", got)
	}
}

func TestSplitWaitLossAndReopen(t *testing.T) {
	t.Parallel()
	view := View{
		Epic: decideEpic, NewBase: "candidate",
		Task: store.ChangeTask{Seq: 1, Status: taskOpen, Build: store.TaskBuild{
			Held: HeldWaiting, After: "2,3", Stage: StageImplement, Base: "base",
		}},
		Peers: []Peer{
			integrationOf(store.ChangeTask{Seq: 2, Status: store.TaskSplit}, nil),
			{Task: store.ChangeTask{Seq: 3, SplitFrom: 2, Status: taskDone}, State: Integrated},
			integrationOf(store.ChangeTask{Seq: 4, SplitFrom: 2, Status: store.TaskGap}, nil),
			integrationOf(store.ChangeTask{Seq: 5, Status: taskFailed}, nil),
		},
	}
	leaf := &view.Peers[2]
	for generation := range int64(2) {
		leaf.Task.Generation = generation
		action := Decide(view)
		want := afterLost(view, leaf.Task, "ended as a gap")
		if action.Kind != ActMove || action.Next.After != "3,4" || action.Next.Held != HeldWaiting ||
			!slices.Equal(action.Triggers, []store.NodeTrigger{want}) || action.Next.Failure != want.Cause {
			t.Fatalf("want just the lost leaf at generation %d, got %+v", generation, action)
		}
		view.Woken = append(view.Woken, want.ID)
		view.Task.Build = action.Next
		if got := Decide(view); got.Kind != ActNone {
			t.Fatalf("repeated loss: %+v", got)
		}
	}
	leaf.State, leaf.Task.Status = Pending, taskDone
	if got := Decide(view); got.Kind != ActNone {
		t.Fatalf("accepted but uncomposed leaf: %+v", got)
	}
	leaf.State = Integrated
	if got := Decide(view); got.Kind != ActResume || got.Revision != view.NewBase {
		t.Fatalf("unrelated failure held up integrated work: %+v", got)
	}
}

// A missing branch is not proof of integration. A chosen leaf, however,
// says nothing about whether its siblings are needed.
func TestSplitWaitScope(t *testing.T) {
	t.Parallel()
	parent := store.ChangeTask{Seq: 2, Status: store.TaskSplit}
	view := View{
		Epic: decideEpic, NewBase: "candidate",
		Task: store.ChangeTask{Seq: 1, Status: taskOpen, Build: store.TaskBuild{
			Held: HeldWaiting, After: "2", Stage: StageImplement, Base: "base",
		}},
		Peers: []Peer{
			integrationOf(parent, nil),
			{Task: store.ChangeTask{Seq: 3, SplitFrom: 2, Status: taskDone}, State: Integrated},
		},
	}
	if got := Decide(view); got.Kind != ActMove || got.Next.Held != HeldWaiting || len(got.Triggers) != 1 {
		t.Fatalf("incomplete split must stay held for the planner: %+v", got)
	}
	sibling := store.ChangeTask{Seq: 4, SplitFrom: 2, Status: taskDone, Batch: "integration"}
	run := store.NodeRun{Path: sibling.Batch, State: store.NodeEnded,
		Result: `{"leftOut":[{"task":4,"reason":"overlap"}]}`}
	view.Peers = append(view.Peers, integrationOf(sibling, []store.NodeRun{run}))
	view.Paused = true
	if got := Decide(view); got.Kind != ActNone {
		t.Fatalf("changed while paused: %+v", got)
	}
	view.Paused = false
	loss := afterLost(view, sibling, "was left out of its batch: overlap")
	if got := Decide(view); got.Kind != ActMove || !slices.Equal(got.Triggers, []store.NodeTrigger{loss}) {
		t.Fatalf("left-out child must reach planner: %+v", got)
	}
	view.Task.Build.After = "3"
	if got := Decide(view); got.Kind != ActResume || got.Next.After != "3" {
		t.Fatalf("chosen leaf waited for its sibling: %+v", got)
	}
}
