package store

import (
	"context"
	"reflect"
	"testing"
)

// unstartedVersion is the change of approach version a change_approach on a task that has not started stores as version
// 2 of climbEpic's task 1: of source planner, applied, with anyTryDeliverable and anyTryReason.
func unstartedVersion() TaskVersion {
	deliverable := anyTryDeliverable
	return TaskVersion{
		Version: 2, Source: SourcePlanner, Decision: "action-1-1", Reason: anyTryReason, State: VersionApplied,
		Deliverable: &deliverable, Created: closeAt(), Settled: closeAt(),
	}
}

// TestChangeApproachUnstartedStoresPlannerVersion checks that a change_approach on a task with no build stores its
// version only: the version is of source planner and not approach, no rung or try is written, the build stays as it
// was, and no change of approach stands for the task.
func TestChangeApproachUnstartedStoresPlannerVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, TaskBuild{})
	before := climbTaskOf(ctx, t, s, 1)
	action := anyTryAction(ctx, t, s, 1, anyTryChange(1))

	stop, err := s.CarryOutAction(ctx, action, closeAt())
	if err != nil || stop != nil {
		t.Fatalf("CarryOutAction = %v, %v; want no steps and no error", stop, err)
	}
	after := climbTaskOf(ctx, t, s, 1)
	if want := []TaskVersion{unstartedVersion()}; !reflect.DeepEqual(after.Versions, want) {
		t.Errorf("versions of task 1 = %+v, want %+v", after.Versions, want)
	}
	if len(after.Rungs) != 0 {
		t.Errorf("rungs of task 1 = %+v, want none", after.Rungs)
	}
	if !reflect.DeepEqual(after.Build, before.Build) {
		t.Errorf("build of task 1 = %+v, want it unchanged at %+v", after.Build, before.Build)
	}
	if ApproachStands(after.Versions) {
		t.Errorf("ApproachStands(versions of task 1) = true, want false")
	}
	if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
		t.Errorf("action 1 state = %q refusal %q, want taken", state, refusal)
	}
}

// TestChangeApproachUnstartedLaterClimbAwaitsApproach checks that a task whose change of approach was stored before it
// started, and which later climbs onto the approach rung, still awaits a change of approach: the stored change does not
// stand, so the climb waits for one.
func TestChangeApproachUnstartedLaterClimbAwaitsApproach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, TaskBuild{})
	if _, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 1, anyTryChange(1)), closeAt()); err != nil {
		t.Fatalf("change of approach of the unstarted task: %v", err)
	}
	// The task then starts, and climbs from try 3 onto the approach rung, as ladderApproachOnRung5 climbs.
	started := climbFrom()
	started.Attempt = 3
	anyTrySetBuild(ctx, t, s, 1, started)
	ended := started
	ended.Stage = "orchestrate"
	ended.Failure = climbCause
	move := RungMove{MovedBy: MovedByFailDecision, Cause: climbCause, Step: "step-9"}
	if err := s.EndTry(ctx, climbEpic, 1, started, ended, move, "", nil, climbedAt()); err != nil {
		t.Fatalf("EndTry of try 3: %v", err)
	}
	to := ClimbedBuild(ended, 4, move.Cause)
	if err := s.StartTry(ctx, climbEpic, 1, ended, to, RungApproach, nil, nil, climbedAt()); err != nil {
		t.Fatalf("climb of task 1 onto the approach rung: %v", err)
	}
	task := climbTaskOf(ctx, t, s, 1)
	if !AwaitsApproach(task.Rungs) {
		t.Errorf("AwaitsApproach(rungs of task 1) = false, want true: rungs %+v", task.Rungs)
	}
	if ApproachStands(task.Versions) {
		t.Errorf("ApproachStands(versions of task 1) = true, want false")
	}
}

// TestChangeApproachUnstartedClimbedBeforeStartStartsTry checks that a change_approach on a task that fail_task climbed
// before it started is unchanged: its build is on implement with no step, so the change ends its try and starts the
// next, as any change of approach does on a task that has started.
func TestChangeApproachUnstartedClimbedBeforeStartStartsTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := TaskBuild{Stage: stageImplement, Base: "base-rev", Attempt: 2}
	seedClimbTask(t, s, from)
	stop, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 1, anyTryChange(1)), closeAt())
	if err != nil || stop != nil {
		t.Fatalf("CarryOutAction = %v, %v; want no steps and no error", stop, err)
	}
	anyTryWantTry(t, climbTaskOf(ctx, t, s, 1), 2, 3, anyTryCause)
}
