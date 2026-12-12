package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// triesEpic is the epic the try tests plan, with task 1 holding the build each test stores.
const triesEpic = "orrery-7d8e9f0/tries"

// triesAt is the second the try tests end a try at.
func triesAt() time.Time {
	return time.Unix(1700002000, 0)
}

// triesNextAt is the second the try tests start the next try at, after the try ended.
func triesNextAt() time.Time {
	return time.Unix(1700002100, 0)
}

// triesStore returns a store whose triesEpic has turn 1 planned, with task 1 holding build.
func triesStore(t *testing.T, build TaskBuild) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(triesEpic))
	turn, err := s.ClaimTurn(ctx, triesEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(ctx, triesEpic, turn.Seq, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	if err = s.SetTaskBuild(ctx, triesEpic, 1, TaskBuild{}, build); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}
	return s
}

// triesTask returns task 1 of triesEpic as the store reads it back.
func triesTask(t *testing.T, s *Store) ChangeTask {
	t.Helper()
	return closeRow(t, s, triesEpic).Tasks[0]
}

// triesMove is the failure of the try the tests end: a unit's failure at the race gate, with its claim, the step it
// came from, and the tree and signature it ran against.
func triesMove() RungMove {
	return RungMove{
		MovedBy: MovedByUnit, Cause: "the gate exits 2", Gate: "race", Assertion: "the store keeps the plan",
		Step: "step-1", Tree: "tree-1", Signature: "sig-1",
	}
}

// triesEnded returns the build a try of from holds once it ends with cause: the step is cleared and cause is its
// failure.
func triesEnded(from TaskBuild, cause string) TaskBuild {
	ended := from
	ended.Step = ""
	ended.Failure = cause
	return ended
}

// triesEndFirstTry ends the first try of task 1 of triesEpic, which holds from, with triesMove, and returns the build
// the try ended with as the store holds it.
func triesEndFirstTry(t *testing.T, s *Store, from TaskBuild) TaskBuild {
	t.Helper()
	move := triesMove()
	to := triesEnded(from, move.Cause)
	if err := s.EndTry(context.Background(), triesEpic, 1, from, to, move, "", nil, triesAt()); err != nil {
		t.Fatalf("EndTry: %v", err)
	}
	return triesTask(t, s).Build
}

// TestTriesStoreEndTryStoresTheFailedTry checks that EndTry ends the task's try as failed, with the failure's cause,
// tree and signature read back through the task's rungs, and stores the build it is given, in one write. A try that
// ends without a park leaves the epic unparked and the task open.
func TestTriesStoreEndTryStoresTheFailedTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
	s := triesStore(t, from)
	move := triesMove()
	to := triesEnded(from, move.Cause)
	if err := s.EndTry(ctx, triesEpic, 1, from, to, move, "", nil, triesAt()); err != nil {
		t.Fatalf("EndTry: %v", err)
	}

	task := triesTask(t, s)
	if !reflect.DeepEqual(task.Build, to) {
		t.Errorf("build = %+v, want %+v", task.Build, to)
	}
	wantRungs := []TaskRung{{
		Rung: 1, Kind: RungAttempt, Created: triesAt(), Outcome: RungFailed, Reason: move.Cause, Ended: triesAt(),
		Tree: move.Tree, Signature: move.Signature,
	}}
	if !reflect.DeepEqual(task.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
	}
	if task.Status != taskOpen {
		t.Errorf("status = %q, want open: a try that ends leaves its task open", task.Status)
	}
	if parked := closeRow(t, s, triesEpic).Parked; parked != "" {
		t.Errorf("parked = %q, want no park: EndTry with no park reason parks nothing", parked)
	}
}

// TestTriesStoreEndTryWithAParkParksTheEpicForThePlanner checks that EndTry with a park reason holds the build parked,
// keeps a task park with the reason on the task and not in the epic's park slot, and wakes the planner with a trigger
// for it, all in the write that ends the try.
func TestTriesStoreEndTryWithAParkParksTheEpicForThePlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 2, Step: "step-2"}
	s := triesStore(t, from)
	move := triesMove()
	const park = "the same tree fails the same gate again"
	to := triesEnded(from, move.Cause)
	if err := s.EndTry(ctx, triesEpic, 1, from, to, move, park, nil, triesAt()); err != nil {
		t.Fatalf("EndTry with a park: %v", err)
	}

	if epic := closeRow(t, s, triesEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: a task park is kept on its task", epic.Parked, epic.ParkClass)
	}
	task := triesTask(t, s)
	if task.Park.Class != ParkClassTask || task.Park.Reason != park {
		t.Errorf("task park = %q class %q, want %q of class %q", task.Park.Reason, task.Park.Class, park, ParkClassTask)
	}
	to.Held = "parked"
	if !reflect.DeepEqual(task.Build, to) {
		t.Errorf("build = %+v, want %+v", task.Build, to)
	}
	wantRungs := []TaskRung{{
		Rung: 2, Kind: RungAttempt, Created: triesAt(), Outcome: RungFailed, Reason: move.Cause, Ended: triesAt(),
		Tree: move.Tree, Signature: move.Signature,
	}}
	if !reflect.DeepEqual(task.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
	}
	history, err := s.EpicHistory(ctx, triesEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	var wakes []string
	for _, trigger := range history.Triggers {
		if trigger.State == triggerPending && trigger.Cause == park {
			wakes = append(wakes, trigger.ID)
		}
	}
	if want := []string{task.Park.Wake}; !reflect.DeepEqual(wakes, want) {
		t.Errorf("pending triggers with the park reason = %v, want %v: the park wakes the planner once", wakes, want)
	}
}

// TestTriesStoreEndTryWritesNothingForAMovedTask checks that EndTry is ErrTaskMoved, and writes nothing, for a task
// whose stored build is not the one it is given, and for a task that is not open.
func TestTriesStoreEndTryWritesNothingForAMovedTask(t *testing.T) {
	t.Parallel()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
	t.Run("a stale build", func(t *testing.T) {
		t.Parallel()
		s := triesStore(t, from)
		before := triesTask(t, s)
		stale := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 2, Step: "step-2"}
		err := s.EndTry(
			context.Background(), triesEpic, 1, stale, triesEnded(stale, "stale"), triesMove(), "", nil, triesAt(),
		)
		if !errors.Is(err, ErrTaskMoved) {
			t.Fatalf("EndTry from a stale build err = %v, want ErrTaskMoved", err)
		}
		if got := triesTask(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("task after a stale EndTry:\n got %+v\nwant %+v", got, before)
		}
	})
	t.Run("a task that is not open", func(t *testing.T) {
		t.Parallel()
		s := triesStore(t, from)
		actions := storeActions(t, s, triesEpic, EpicActionInput{
			Kind: ActionFailTask, Task: 1, Reason: "the build cannot reach the store",
		})
		if _, err := s.CarryOutAction(context.Background(), actions[0], triesNextAt()); err != nil {
			t.Fatalf("CarryOutAction of fail_task: %v", err)
		}
		before := triesTask(t, s)
		gapped := before.Build
		err := s.EndTry(
			context.Background(), triesEpic, 1, gapped, triesEnded(gapped, "gapped"), triesMove(), "", nil, triesAt(),
		)
		if !errors.Is(err, ErrTaskMoved) {
			t.Fatalf("EndTry of a gap task err = %v, want ErrTaskMoved", err)
		}
		if got := triesTask(t, s); !reflect.DeepEqual(got, before) {
			t.Errorf("task after an EndTry of a gap task:\n got %+v\nwant %+v", got, before)
		}
	})
}

// TestTriesStoreStartTryWritesTheNextTry checks that StartTry writes the next try's row with the kind it is given and
// with the moved_by, cause, gate and step of the try that ended, and stores the build it is given.
func TestTriesStoreStartTryWritesTheNextTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
	s := triesStore(t, from)
	ended := triesEndFirstTry(t, s, from)
	next := ended
	next.Attempt = 2
	next.Step = "step-2"
	if err := s.StartTry(ctx, triesEpic, 1, ended, next, RungOrchestrator, nil, nil, triesNextAt()); err != nil {
		t.Fatalf("StartTry: %v", err)
	}

	task := triesTask(t, s)
	if !reflect.DeepEqual(task.Build, next) {
		t.Errorf("build = %+v, want %+v", task.Build, next)
	}
	move := triesMove()
	wantRungs := []TaskRung{
		{
			Rung: 1, Kind: RungAttempt, Created: triesAt(), Outcome: RungFailed, Reason: move.Cause, Ended: triesAt(),
			Tree: move.Tree, Signature: move.Signature,
		},
		{
			Rung: 2, Kind: RungOrchestrator, MovedBy: MovedByUnit, Cause: move.Cause, Gate: move.Gate, Step: move.Step,
			Created: triesNextAt(),
		},
	}
	if !reflect.DeepEqual(task.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
	}
}

// TestTriesStoreStartTryStoresVersionAndDecision checks that StartTry stores the version and the decision it is given,
// as a climb stores them: the version as the task's next version applied by the decision, and the decision as an epic
// decision.
func TestTriesStoreStartTryStoresVersionAndDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
	s := triesStore(t, from)
	ended := triesEndFirstTry(t, s, from)
	next := ended
	next.Attempt = 2
	version := TaskVersionInput{
		Source: SourceOrchestrator, Step: "step-2", Reason: "the next try takes the gate's files",
		Files: []string{"held.go"},
	}
	decision := TaskDecision{ID: "T1-request-2", Text: "T1 starts its next try with held.go"}
	if err := s.StartTry(ctx, triesEpic, 1, ended, next, RungAttempt, &version, &decision, triesNextAt()); err != nil {
		t.Fatalf("StartTry with a version and a decision: %v", err)
	}

	task := triesTask(t, s)
	if len(task.Versions) != 1 || task.Versions[0].Decision != decision.ID ||
		task.Versions[0].Reason != version.Reason {
		t.Errorf("versions = %+v, want one version applied by %s with its reason", task.Versions, decision.ID)
	}
	if got := decisionNamed(t, s, triesEpic, decision.ID).Text; got != decision.Text {
		t.Errorf("decision %s text = %q, want %q", decision.ID, got, decision.Text)
	}
}

// TestTriesStoreStartTryRefusesASkippedTry checks that StartTry refuses a target that is not the next try, and a kind
// that is not attempt, orchestrator or approach, and that a refused StartTry writes nothing.
func TestTriesStoreStartTryRefusesASkippedTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
	s := triesStore(t, from)
	ended := triesEndFirstTry(t, s, from)
	before := triesTask(t, s)

	skipped := ended
	skipped.Attempt = 3
	if err := s.StartTry(ctx, triesEpic, 1, ended, skipped, RungAttempt, nil, nil, triesNextAt()); err == nil {
		t.Errorf("StartTry to try 3 from try 1 = nil error, want a refusal of the skipped try")
	}
	gap := ended
	gap.Attempt = 2
	if err := s.StartTry(ctx, triesEpic, 1, ended, gap, RungGap, nil, nil, triesNextAt()); err == nil {
		t.Errorf("StartTry of kind %q = nil error, want a refusal: a try never starts as a gap", RungGap)
	}
	if got := triesTask(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("task after the refused StartTry calls:\n got %+v\nwant %+v", got, before)
	}
}

// TestTriesStoreFailTaskEndsAGapFromTheFirstAndFourthTry checks that a fail_task on an open task ends it as a gap on
// the try it is on, from its first try and from its fourth: the try's outcome is gap, the task is a gap, the gap
// trigger wakes the planner with the reason, and no rung above that try is written.
func TestTriesStoreFailTaskEndsAGapFromTheFirstAndFourthTry(t *testing.T) {
	t.Parallel()
	const reason = "the build cannot reach the store"
	cases := []struct {
		name string
		from TaskBuild
	}{
		{name: "the first try", from: TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}},
		{name: "the fourth try", from: TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 4, Step: "step-4"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := triesStore(t, tc.from)
			actions := storeActions(t, s, triesEpic, EpicActionInput{Kind: ActionFailTask, Task: 1, Reason: reason})
			if _, err := s.CarryOutAction(ctx, actions[0], triesNextAt()); err != nil {
				t.Fatalf("CarryOutAction of fail_task: %v", err)
			}

			rung := RungOf(tc.from)
			task := triesTask(t, s)
			if task.Status != TaskGap {
				t.Errorf("status = %q, want %q", task.Status, TaskGap)
			}
			if want := ClimbedBuild(tc.from, rung, reason); !reflect.DeepEqual(task.Build, want) {
				t.Errorf("build = %+v, want %+v", task.Build, want)
			}
			wantRungs := []TaskRung{{
				Rung: rung, Kind: RungAttempt, Created: triesNextAt(), Outcome: RungGapped, Reason: reason,
				Ended: triesNextAt(),
			}}
			if !reflect.DeepEqual(task.Rungs, wantRungs) {
				t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
			}
			if state, cause := triggerRow(t, s, triesEpic, "T1-gap"); state != triggerPending ||
				cause != "task T1 ended as a gap: "+reason {
				t.Errorf("trigger T1-gap = state %q cause %q, want pending with the reason", state, cause)
			}
		})
	}
}

// TestTriesStoreFailTaskAfterAFailedTryGapsIt checks that a fail_task on an open task whose try EndTry already ended
// as failed ends that try as a gap: the outcome becomes gap with the planner's reason, the task is a gap, and the gap
// trigger wakes the planner. The park EndTry left the epic parked for the planner, and the planner's fail_task answers
// it.
func TestTriesStoreFailTaskAfterAFailedTryGapsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const reason = "the build cannot reach the store"
	from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 2, Step: "step-2"}
	s := triesStore(t, from)
	move := triesMove()
	ended := triesEnded(from, move.Cause)
	const park = "the same tree fails the same gate again"
	if err := s.EndTry(ctx, triesEpic, 1, from, ended, move, park, nil, triesAt()); err != nil {
		t.Fatalf("EndTry with a park: %v", err)
	}
	actions := storeActions(t, s, triesEpic, EpicActionInput{Kind: ActionFailTask, Task: 1, Reason: reason})
	if _, err := s.CarryOutAction(ctx, actions[0], triesNextAt()); err != nil {
		t.Fatalf("CarryOutAction of fail_task: %v", err)
	}

	task := triesTask(t, s)
	if task.Status != TaskGap {
		t.Errorf("status = %q, want %q", task.Status, TaskGap)
	}
	wantRungs := []TaskRung{{
		Rung: 2, Kind: RungAttempt, Created: triesAt(), Outcome: RungGapped, Reason: reason, Ended: triesNextAt(),
		Tree: move.Tree, Signature: move.Signature,
	}}
	if !reflect.DeepEqual(task.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
	}
	if state, cause := triggerRow(t, s, triesEpic, "T1-gap"); state != triggerPending ||
		cause != "task T1 ended as a gap: "+reason {
		t.Errorf("trigger T1-gap = state %q cause %q, want pending with the reason", state, cause)
	}
}
