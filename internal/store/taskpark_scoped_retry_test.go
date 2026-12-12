package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
)

// taskRetryEpic is the invented epic the retry_task tests create. It is planned into three tasks: task 1 owns index.go
// and store.go and claims R1, and tasks 2 and 3 own no files. None is parked until a test parks it.
const taskRetryEpic = "orrery-5d3e2f1/epic-task-retry"

// retryPlannedStore returns a store holding taskRetryEpic, planned into three tasks and parked on none.
func retryPlannedStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(taskRetryEpic))
	turn, err := s.ClaimTurn(ctx, taskRetryEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	first := chainTask("write the store")
	first.Files = []string{"index.go", "store.go"}
	plan := PlannerTurnResult{Tasks: []EpicTaskInput{first, chainTask("write the index"), chainTask("write the test")}}
	if err = s.CompleteTurn(ctx, taskRetryEpic, turn.Seq, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	return s
}

// retryPark parks task seq of taskRetryEpic as a task park with reason, moving its build from the zero build.
func retryPark(t *testing.T, s *Store, seq int64, reason string) {
	t.Helper()
	to := TaskBuild{Stage: "red", Base: "base-rev", Held: "parked"}
	if err := s.ParkTask(context.Background(), taskRetryEpic, seq, TaskBuild{}, to, ParkClassTask, reason,
		scopedAt()); err != nil {
		t.Fatalf("ParkTask of task %d: %v", seq, err)
	}
}

// retryTurn claims a planner turn of taskRetryEpic and completes it with actions, as the planner's return does.
func retryTurn(t *testing.T, s *Store, actions ...EpicActionInput) {
	t.Helper()
	ctx := context.Background()
	turn, err := s.ClaimTurn(ctx, taskRetryEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(
		ctx,
		taskRetryEpic,
		turn.Seq,
		PlannerTurnResult{Actions: actions},
		completedAt(),
	); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
}

// retryCarryOut carries out each pending action of taskRetryEpic in position order.
func retryCarryOut(t *testing.T, s *Store) {
	t.Helper()
	for _, action := range pendingActionsOf(t, s, taskRetryEpic) {
		if _, err := s.CarryOutAction(context.Background(), action, closeAt()); err != nil {
			t.Fatalf("CarryOutAction of action %d of turn %d: %v", action.Position, action.Turn, err)
		}
	}
}

// retryTaskAction is the retry_task action that releases the park of task, for reason.
func retryTaskAction(task int64, reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionRetryTask, Task: task, Reason: reason}
}

// retrySplit returns the split of task 1 of taskRetryEpic the tests give: two descendants that divide index.go and
// store.go between them, the first claiming R1, which task 1 claims alone. Each call returns fresh slices.
func retrySplit() []SplitTask {
	return []SplitTask{
		{
			Title: "Index the store", Deliverable: "the store is indexed", Files: []string{"index.go"},
			Claims: []string{"R1"}, Gate: "go test ./internal/index", Evidence: evidence.Item{
				Capture: []string{"go", "test", "./internal/index"}, Limit: 300, Conclusion: "the index holds",
			},
		},
		{
			Title: "Expose the store", Deliverable: "the store is exposed", Files: []string{"store.go"},
			Gate: "go test ./internal/store", Evidence: evidence.Item{
				Capture: []string{"go", "test", "./internal/store"}, Limit: 300, Conclusion: "the store is exposed",
			},
		},
	}
}

// retryTaskOf returns the stored task seq of taskRetryEpic, as the store reads it back.
func retryTaskOf(t *testing.T, s *Store, seq int64) ChangeTask {
	t.Helper()
	row, err := s.Epic(context.Background(), taskRetryEpic)
	if err != nil {
		t.Fatalf("Epic %s: %v", taskRetryEpic, err)
	}
	for _, task := range row.Tasks {
		if task.Seq == seq {
			return task
		}
	}
	t.Fatalf("epic %s has no task %d", taskRetryEpic, seq)
	return ChangeTask{}
}

// TestTaskParkScopedRetryTaskReleasesOnlyItsTask checks that a retry_task of a parked task clears that task's park and
// no other: the other parked task keeps its park, the epic's park slot stays empty, the task's build stays held parked
// for its own Decide to release, and the action sits on the chain of the park it released.
func TestTaskParkScopedRetryTaskReleasesOnlyItsTask(t *testing.T) {
	t.Parallel()
	s := retryPlannedStore(t)
	retryPark(t, s, 1, "the build of T1 parked on its gate")
	retryPark(t, s, 2, "the build of T2 parked on its race")
	before := taskParkOf(t, s, taskRetryEpic, 2)

	const reason = "the gate passes on a rerun"
	retryTurn(t, s, retryTaskAction(1, reason))
	retryCarryOut(t, s)

	if got := taskParkOf(t, s, taskRetryEpic, 1); got != (TaskPark{}) {
		t.Errorf("park of task 1 after retry_task = %+v, want none", got)
	}
	if got := taskParkOf(t, s, taskRetryEpic, 2); got != before {
		t.Errorf("park of task 2 after retry_task of task 1 = %+v, want %+v", got, before)
	}
	if epic := closeRow(t, s, taskRetryEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: retry_task leaves the epic's slot as it is",
			epic.Parked, epic.ParkClass)
	}
	if held := retryTaskOf(t, s, 1).Build.Held; held != "parked" {
		t.Errorf("build of task 1 held = %q, want parked: its own Decide releases the hold", held)
	}
	want := []string{"retry task 1: " + reason + " (taken)"}
	if got := taskParkHistory(t, s, taskRetryEpic, 1).Actions; !reflect.DeepEqual(got, want) {
		t.Errorf("actions on the chain of task 1's park = %q, want %q", got, want)
	}
}

// TestTaskParkScopedRetryTaskRefusesUnparkedNamingParked checks that a retry_task naming a task that is not parked, or
// that does not exist, is refused and writes nothing, and that its refusal names each parked task of the epic with its
// class. With no task parked, the refusal says none is.
func TestTaskParkScopedRetryTaskRefusesUnparkedNamingParked(t *testing.T) {
	t.Parallel()
	const parkedList = "T1 (task), T2 (task)"
	t.Run("unparked and missing tasks name the parked ones", func(t *testing.T) {
		t.Parallel()
		s := retryPlannedStore(t)
		retryPark(t, s, 1, "the build of T1 parked on its gate")
		retryPark(t, s, 2, "the build of T2 parked on its race")
		before := taskParkOf(t, s, taskRetryEpic, 2)
		retryTurn(t, s, retryTaskAction(3, "the third task reruns"), retryTaskAction(4, "a task that is not there"))
		pending := pendingActionsOf(t, s, taskRetryEpic)
		retryCarryOut(t, s)

		requireRefusedAction(t, s, pending[0], "retry task 3",
			"task 3 of epic "+taskRetryEpic+" is not parked; its parked tasks are "+parkedList)
		requireRefusedAction(t, s, pending[1], "retry task 4",
			"task 4 of epic "+taskRetryEpic+" does not exist; its parked tasks are "+parkedList)
		if got := taskParkOf(t, s, taskRetryEpic, 1); got.Class != ParkClassTask {
			t.Errorf("park of task 1 after the refusals = %+v, want its park kept", got)
		}
		if got := taskParkOf(t, s, taskRetryEpic, 2); got != before {
			t.Errorf("park of task 2 after the refusals = %+v, want %+v", got, before)
		}
	})
	t.Run("no task parked", func(t *testing.T) {
		t.Parallel()
		s := retryPlannedStore(t)
		retryPark(t, s, 1, "the build of T1 parked on its gate")
		retryTurn(t, s, retryTaskAction(1, "the gate passes on a rerun"), retryTaskAction(1, "the gate passes again"))
		pending := pendingActionsOf(t, s, taskRetryEpic)
		retryCarryOut(t, s)

		if state, refusal := ladderApproachState(t, s, pending[0]); state != actionTaken || refusal != "" {
			t.Errorf("first retry_task of task 1 = state %q refusal %q, want taken", state, refusal)
		}
		requireRefusedAction(t, s, pending[1], "retry task 1",
			"task 1 of epic "+taskRetryEpic+" is not parked; none is parked")
	})
}

// TestTaskParkScopedRetryReleasedOneAtATime checks that two retry_task actions in two planner turns release two parks
// in turn: the first turn releases task 1 and leaves task 2 parked, and the second releases task 2 and leaves task 3
// parked. Task 3 is parked between the turns so that the second turn has a pending trigger to claim.
func TestTaskParkScopedRetryReleasedOneAtATime(t *testing.T) {
	t.Parallel()
	s := retryPlannedStore(t)
	const second = "the build of T2 parked on its race"
	retryPark(t, s, 1, "the build of T1 parked on its gate")
	retryPark(t, s, 2, second)
	retryTurn(t, s, retryTaskAction(1, "the gate passes on a rerun"))
	retryCarryOut(t, s)

	if got := taskParkOf(t, s, taskRetryEpic, 1); got != (TaskPark{}) {
		t.Errorf("park of task 1 after the first turn = %+v, want none", got)
	}
	if got := taskParkOf(t, s, taskRetryEpic, 2); got.Class != ParkClassTask || got.Reason != second {
		t.Errorf("park of task 2 after the first turn = %+v, want its park %q kept", got, second)
	}

	const third = "the build of T3 parked on its gate"
	retryPark(t, s, 3, third)
	retryTurn(t, s, retryTaskAction(2, "the race passes on a rerun"))
	retryCarryOut(t, s)

	if got := taskParkOf(t, s, taskRetryEpic, 2); got != (TaskPark{}) {
		t.Errorf("park of task 2 after the second turn = %+v, want none", got)
	}
	if got := taskParkOf(t, s, taskRetryEpic, 3); got.Class != ParkClassTask || got.Reason != third {
		t.Errorf("park of task 3 after the second turn = %+v, want its park %q kept", got, third)
	}
}

// TestTaskParkScopedRetryMovesClearPark checks that fail_task, send_back, change_approach and split each clear the park
// of the parked task they name, and leave the park of the other parked task as it was.
func TestTaskParkScopedRetryMovesClearPark(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		action EpicActionInput
	}{
		{"fail_task", EpicActionInput{Kind: ActionFailTask, Task: 1, Reason: "the build cannot reach the store"}},
		{"send_back", EpicActionInput{Kind: ActionSendBack, Task: 1, Reason: "the build must start again"}},
		{"change_approach", EpicActionInput{
			Kind: ActionChangeApproach, Task: 1, Deliverable: "the store is written another way",
			Reason: "a second route",
		}},
		{"split", EpicActionInput{Kind: ActionSplit, Task: 1, Split: retrySplit(), Reason: "the change is too wide"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := retryPlannedStore(t)
			retryPark(t, s, 1, "the build of T1 parked on its gate")
			retryPark(t, s, 2, "the build of T2 parked on its race")
			before := taskParkOf(t, s, taskRetryEpic, 2)
			retryTurn(t, s, tc.action)
			action := pendingActionsOf(t, s, taskRetryEpic)[0]
			retryCarryOut(t, s)

			if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
				t.Fatalf("%s of task 1 = state %q refusal %q, want taken", tc.name, state, refusal)
			}
			if got := taskParkOf(t, s, taskRetryEpic, 1); got != (TaskPark{}) {
				t.Errorf("park of task 1 after %s = %+v, want none", tc.name, got)
			}
			if got := taskParkOf(t, s, taskRetryEpic, 2); got != before {
				t.Errorf("park of task 2 after %s of task 1 = %+v, want %+v", tc.name, got, before)
			}
		})
	}
}

// TestTaskParkScopedRetryEpicAndHandOverNameParkedTasks checks that on an epic with only task parks, a retry_epic and
// a hand_over are each refused, and each refusal names the parked tasks: the retry_epic says retry_task releases each
// one, and the hand_over says retry_task or fail_task settles each one. Neither changes a park.
func TestTaskParkScopedRetryEpicAndHandOverNameParkedTasks(t *testing.T) {
	t.Parallel()
	s := retryPlannedStore(t)
	retryPark(t, s, 1, "the build of T1 parked on its gate")
	retryPark(t, s, 2, "the build of T2 parked on its race")
	before := taskParkOf(t, s, taskRetryEpic, 2)

	retryTurn(t, s,
		EpicActionInput{Kind: ActionRetryEpic, Reason: "the epic's park ends"},
		handOverAction("the park is the owner's"),
	)
	pending := pendingActionsOf(t, s, taskRetryEpic)
	retryCarryOut(t, s)

	const parkedList = "T1 (task), T2 (task)"
	requireRefusedAction(t, s, pending[0], "retry epic",
		"epic "+taskRetryEpic+" is not parked; its parked tasks are "+parkedList+", and retry_task releases each one")
	requireRefusedAction(t, s, pending[1], "hand over",
		"epic "+taskRetryEpic+" holds no planner park to hand over; its parked tasks are "+parkedList+
			", and retry_task or fail_task settles each one, and a catastrophe question whose choices the planner "+
			"carries out brings in the owner")
	if epic := closeRow(t, s, taskRetryEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: both actions are refused", epic.Parked, epic.ParkClass)
	}
	if got := taskParkOf(t, s, taskRetryEpic, 2); got != before {
		t.Errorf("park of task 2 after the refusals = %+v, want %+v", got, before)
	}
}
