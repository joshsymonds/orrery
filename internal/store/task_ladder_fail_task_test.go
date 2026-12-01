package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ladderFailTaskEpic is the epic the fail_task tests plan, with task 1 holding the build each case stores.
const ladderFailTaskEpic = "orrery-1a2b3c4/task-fail"

// ladderFailTaskReason is the planner's reason for failing task 1 in the cases that do not cut it.
const ladderFailTaskReason = "the build cannot reach the store"

// ladderFailTaskAt is the second the fail_task tests carry their actions out at.
func ladderFailTaskAt() time.Time {
	return time.Unix(1700001200, 0)
}

// ladderFailTaskStore returns a store whose ladderFailTaskEpic has turn 1 planned, with task 1 holding build.
func ladderFailTaskStore(t *testing.T, build TaskBuild) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(ladderFailTaskEpic))
	turn, err := s.ClaimTurn(ctx, ladderFailTaskEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err = s.CompleteTurn(ctx, ladderFailTaskEpic, turn.Seq, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	if err = s.SetTaskBuild(ctx, ladderFailTaskEpic, 1, TaskBuild{}, build); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}
	return s
}

// ladderFailTaskInput is the fail_task action of task 1 with reason.
func ladderFailTaskInput(reason string) EpicActionInput {
	return EpicActionInput{Kind: ActionFailTask, Task: 1, Reason: reason}
}

// ladderFailTaskCarryOut carries out action at ladderFailTaskAt, and fails the test on error.
func ladderFailTaskCarryOut(t *testing.T, s *Store, action PlannerAction) {
	t.Helper()
	if _, err := s.CarryOutAction(context.Background(), action, ladderFailTaskAt()); err != nil {
		t.Fatalf("CarryOutAction of action %d: %v", action.Position, err)
	}
}

// ladderFailTaskState returns the state action is stored in.
func ladderFailTaskState(t *testing.T, s *Store, action PlannerAction) string {
	t.Helper()
	var state string
	if err := s.db.QueryRowContext(context.Background(),
		`SELECT state FROM planner_actions WHERE epic = ? AND turn = ? AND position = ?`,
		action.Epic, action.Turn, action.Position).Scan(&state); err != nil {
		t.Fatalf("read action %d of epic %s: %v", action.Position, action.Epic, err)
	}
	return state
}

// ladderFailTaskHasTrigger reports whether ladderFailTaskEpic has a trigger with id.
func ladderFailTaskHasTrigger(t *testing.T, s *Store, id string) bool {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), ladderFailTaskEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	for _, trigger := range history.Triggers {
		if trigger.ID == id {
			return true
		}
	}
	return false
}

// ladderFailTaskEnds checks that a fail_task of reason on task 1 holding from ends the task as a gap on the try it is
// on, with cause as the cause: the task's status is gap, its build is the one ClimbedBuild gives on that try's rung, the
// try's row is the only rung and its outcome is gap with cause, the action is taken, the trigger T1-gap is pending with
// the cause, and no T1-failed trigger exists.
func ladderFailTaskEnds(t *testing.T, from TaskBuild, reason, cause string) {
	t.Helper()
	s := ladderFailTaskStore(t, from)
	action := storeActions(t, s, ladderFailTaskEpic, ladderFailTaskInput(reason))[0]
	ladderFailTaskCarryOut(t, s, action)

	at := ladderFailTaskAt()
	rung := RungOf(from)
	task := closeRow(t, s, ladderFailTaskEpic).Tasks[0]
	if task.Status != TaskGap {
		t.Errorf("status = %q, want %q", task.Status, TaskGap)
	}
	if want := ClimbedBuild(from, rung, cause); !reflect.DeepEqual(task.Build, want) {
		t.Errorf("build = %+v, want %+v", task.Build, want)
	}
	wantRungs := []TaskRung{
		{Rung: rung, Kind: RungKind(rung), Created: at, Outcome: RungGapped, Reason: cause, Ended: at},
	}
	if !reflect.DeepEqual(task.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", task.Rungs, wantRungs)
	}
	if state, got := triggerRow(t, s, ladderFailTaskEpic, "T1-gap"); state != triggerPending ||
		got != "task T1 ended as a gap: "+cause {
		t.Errorf("trigger T1-gap = state %q cause %q, want pending with the reason", state, got)
	}
	if ladderFailTaskHasTrigger(t, s, "T1-failed") {
		t.Errorf("trigger T1-failed exists, want none: a fail_task adds no failure trigger")
	}
	if state := ladderFailTaskState(t, s, action); state != "taken" {
		t.Errorf("action state = %q, want taken", state)
	}
}

// ladderFailTaskRefused checks that a fail_task on task 1 once it is a gap is refused as not open, with the refusal
// naming send_back as the action that reopens it: the action is recorded as refused with its refusal and refusal
// trigger, and the rungs the first fail_task wrote are the only ones.
func ladderFailTaskRefused(t *testing.T) {
	t.Helper()
	s := ladderFailTaskStore(t, TaskBuild{Stage: "implement", Base: "base-rev", Attempt: LastRung, Step: "step-5"})
	actions := storeActions(t, s, ladderFailTaskEpic,
		ladderFailTaskInput(ladderFailTaskReason), ladderFailTaskInput(ladderFailTaskReason))
	ladderFailTaskCarryOut(t, s, actions[0])
	rungs := closeRow(t, s, ladderFailTaskEpic).Tasks[0].Rungs

	ladderFailTaskCarryOut(t, s, actions[1])
	requireRefusedAction(t, s, actions[1], "fail task 1",
		"task 1 of epic "+ladderFailTaskEpic+" is not open; send_back reopens a done or gap task")
	if got := closeRow(t, s, ladderFailTaskEpic).Tasks[0].Rungs; !reflect.DeepEqual(got, rungs) {
		t.Errorf("rungs after the refused fail_task:\n got %+v\nwant %+v", got, rungs)
	}
}

// TestTaskLadderFailTaskEndsTheTryAsGap checks that a fail_task action ends the open task it names as a gap on the try
// it is on, whatever try that is, with the planner's reason as the cause, and writes no rung above that try. A fail_task
// on a task that is not open is refused.
func TestTaskLadderFailTaskEndsTheTryAsGap(t *testing.T) {
	t.Parallel()
	t.Run("implement at attempt 1 ends the first try as a gap", func(t *testing.T) {
		t.Parallel()
		from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
		ladderFailTaskEnds(t, from, ladderFailTaskReason, ladderFailTaskReason)
	})
	t.Run("red at attempt 0 ends its try as a gap in red", func(t *testing.T) {
		t.Parallel()
		ladderFailTaskEnds(t, TaskBuild{Stage: "red", Base: "base-rev"}, ladderFailTaskReason, ladderFailTaskReason)
	})
	t.Run("a held build ends as a gap with no hold", func(t *testing.T) {
		t.Parallel()
		from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1", Held: "waiting"}
		ladderFailTaskEnds(t, from, ladderFailTaskReason, ladderFailTaskReason)
	})
	t.Run("a reason longer than TurnReasonMax keeps its first line and its end", func(t *testing.T) {
		t.Parallel()
		reason := "the gate keeps failing\n" + strings.Repeat("r", TurnReasonMax) + "\nthe last line says why"
		from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1"}
		cause := ClimbCause(reason, false)
		if !strings.HasPrefix(cause, "the gate keeps failing\n[") ||
			!strings.HasSuffix(cause, "the last line says why") {
			t.Fatalf("cause of the reason = %q, want its first line and its end", cause)
		}
		ladderFailTaskEnds(t, from, reason, cause)
	})
	t.Run("from the last rung ends that rung as a gap", func(t *testing.T) {
		t.Parallel()
		from := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: LastRung, Step: "step-5"}
		ladderFailTaskEnds(t, from, ladderFailTaskReason, ladderFailTaskReason)
	})
	t.Run("a fail_task on a gap task is refused", func(t *testing.T) {
		t.Parallel()
		ladderFailTaskRefused(t)
	})
}
