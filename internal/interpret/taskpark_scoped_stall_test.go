package interpret

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/store"
)

// taskParkPlanFlow is the workflow the task park tests pin: a plan node with no build under it, so the tasks its turn
// plans get no build run and stay open, as the stall tests need.
const taskParkPlanFlow = "name: task-park-plan\nnodes:\n  - id: plan\n    kind: plan\n    body:\n" +
	"      - id: integrate\n        kind: integrate\n"

// newTaskParkRig returns a stall rig over the test epic pinned to taskParkPlanFlow, whose plan run is running. Its first
// turn plans two tasks, T1 and T2, neither parked, and ends as a wait. The planner claims no turn until a test says so.
func newTaskParkRig(t *testing.T) stallRig {
	t.Helper()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, flowPin(t, taskParkPlanFlow))
	wake := &stallWakeStore{Store: s}
	planner := &claimingPlanner{fakePlanner: &fakePlanner{known: []string{runEpic}}, t: t, store: s, claims: true}
	runner := New(Config{Store: wake, Planner: planner, Builder: &fakeBuilder{}, Now: runClock})
	runner.Pass(ctx)
	if !hasRunningPlan(runsOf(t, s)) {
		t.Fatal("the pass that starts the plan run left no plan run running")
	}
	turns, err := s.RunningTurns(ctx)
	if err != nil || len(turns) != 1 {
		t.Fatalf("running turns after the first pass = %v, %v; want the first turn", turns, err)
	}
	plan := store.PlannerTurnResult{Outcome: "wait", Outline: "two tasks", Tasks: []store.EpicTaskInput{
		runTask("first", "internal/interpret/runner.go"), runTask("second", "internal/interpret/decide.go"),
	}}
	if err = s.CompleteTurn(ctx, runEpic, turns[0].Seq, plan, runClock()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	planner.claims = false
	return stallRig{store: s, wake: wake, planner: planner, runner: runner}
}

// taskOfSeq returns task seq of the test epic as the store holds it, and fails the test when there is none.
func taskOfSeq(t *testing.T, s *store.Store, seq int64) store.ChangeTask {
	t.Helper()
	epic, err := s.Epic(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	for _, task := range epic.Tasks {
		if task.Seq == seq {
			return task
		}
	}
	t.Fatalf("epic %s has no task %d", runEpic, seq)
	return store.ChangeTask{}
}

// parkTaskOf parks task seq of the test epic as a task park with reason, as a build that parks does: its build keeps
// what it stored and is held parked, so the park waits for the planner's answer.
func parkTaskOf(t *testing.T, s *store.Store, seq int64, reason string) {
	t.Helper()
	from := taskOfSeq(t, s, seq).Build
	to := from
	to.Held = build.HeldParked
	if err := s.ParkTask(context.Background(), runEpic, seq, from, to, store.ParkClassTask, reason,
		runClock()); err != nil {
		t.Fatalf("ParkTask of task %d: %v", seq, err)
	}
}

// triggerCount returns how many triggers the test epic holds in any state.
func triggerCount(t *testing.T, s *store.Store) int {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	return len(history.Triggers)
}

// TestTaskParkScopedStallOnlyParkedTasksNotIdleParked checks that an epic with no park in its slot whose only open tasks
// are held parked on task parks, with the planner's park triggers already claimed, is waiting on the planner and not
// idle: across several passes it gets no stall park and no stall trigger.
func TestTaskParkScopedStallOnlyParkedTasksNotIdleParked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newTaskParkRig(t)
	parkTaskOf(t, rig.store, 1, "the gate failed")
	parkTaskOf(t, rig.store, 2, "the reproduction failed")
	completeTurn(t, rig.store, store.PlannerTurnResult{Outcome: "wait", Outline: "wait"})
	for range 3 {
		rig.runner.Pass(ctx)
	}

	if got := stallCausesOf(t, rig.store); len(got) != 0 {
		t.Errorf("stall causes = %q, want none: the epic waits on the planner's answer to its task parks", got)
	}
	if _, ok, err := rig.store.LatestStall(ctx, runEpic); err != nil || ok {
		t.Errorf("LatestStall found a stall = %v, error %v; want no stall", ok, err)
	}
	if parked := epicOf(t, rig.store).Parked; parked != "" {
		t.Errorf("epic park = %q, want none: a stall park is not made for task parks", parked)
	}
}

// TestTaskParkScopedStallNoWakeEveryPass checks that while the task parks of an epic stand, with their triggers
// claimed, no pass adds a trigger to the epic: each pass leaves the epic's triggers as they were.
func TestTaskParkScopedStallNoWakeEveryPass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newTaskParkRig(t)
	parkTaskOf(t, rig.store, 1, "the gate failed")
	parkTaskOf(t, rig.store, 2, "the reproduction failed")
	completeTurn(t, rig.store, store.PlannerTurnResult{Outcome: "wait", Outline: "wait"})
	before := triggerCount(t, rig.store)

	for pass := range 4 {
		rig.runner.Pass(ctx)
		if got := triggerCount(t, rig.store); got != before {
			t.Fatalf("triggers after pass %d = %d, want %d: no pass adds a trigger while the task parks stand",
				pass+1, got, before)
		}
		for _, seq := range []int64{1, 2} {
			if !taskOfSeq(t, rig.store, seq).Park.Parked() {
				t.Fatalf("task %d is no longer parked after pass %d, want its park to stand", seq, pass+1)
			}
		}
	}
}

// TestTaskParkScopedStallCauseNamesTaskPark checks that the stall of an epic with one task held parked on a task park
// and one idle task names the parked task's class and the first line of its reason, and says what each task waits on.
func TestTaskParkScopedStallCauseNamesTaskPark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newTaskParkRig(t)
	parkTaskOf(t, rig.store, 1, "the build of T1 parked on its gate\nits stderr ends: exit 2")
	completeTurn(t, rig.store, store.PlannerTurnResult{Outcome: "wait", Outline: "wait"})
	rig.runner.Pass(ctx)

	want := stallWakeHead + "\nopen tasks, each with why it is idle:\n" +
		`- T1 "first": stage unstarted on rung 1; held parked: its build parked the task, whose task park the planner ` +
		`answers; the park: the build of T1 parked on its gate; last end: none` + "\n" +
		`- T2 "second": stage unstarted on rung 1; no hold; last end: none`
	if got := stallCausesOf(t, rig.store); !slices.Equal(got, []string{want}) {
		t.Errorf("stall causes = %q, want the one stall %q", got, want)
	}
}

// TestTaskParkScopedStallPlannerPassesAPendingWake checks that an epic holding a task park whose wake trigger is pending
// is given its planner pass, as a planner-parked epic is, even with no plan run running, which gives it no turn of its
// own. Once a planner turn has claimed the wake, the epic is no longer passed for it.
func TestTaskParkScopedStallPlannerPassesAPendingWake(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, flowPin(t, parkReviewFlow))
	planner := &fakePlanner{known: []string{runEpic}}
	runner := newRunner(s, planner, &fakeBuilder{})
	completeTurn(t, s, runPlan("wait"))
	parkTaskOf(t, s, 1, "the gate failed")
	parkTaskOf(t, s, 2, "the reproduction failed")

	runner.Pass(ctx)
	if named := planner.named[len(planner.named)-1]; !slices.Contains(named, runEpic) {
		t.Errorf("epics the planner was passed = %q, want %s: its task park's wake is pending", named, runEpic)
	}
	completeTurn(t, s, store.PlannerTurnResult{Outcome: "wait", Outline: "wait"})
	runner.Pass(ctx)
	if named := planner.named[len(planner.named)-1]; slices.Contains(named, runEpic) {
		t.Errorf("epics the planner was passed = %q, want none: the turn claimed the park's wake", named)
	}
}
