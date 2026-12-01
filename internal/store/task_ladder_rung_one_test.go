package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// ladderRungOneRed is the build of an open task in red at its base before its first attempt, at rung 1.
func ladderRungOneRed() TaskBuild {
	return TaskBuild{Stage: "red", Base: "base-rev"}
}

// TestTaskLadderClimbFromRedBeforeFirstAttempt checks that a climb from a build at attempt 0 in red is from rung 1: it
// writes rung 1 as an attempt ended failed and rung 2 moved by the unit, with no rung 0. RungOf reads rung 1 for attempt
// 0 and the attempt for any other.
func TestTaskLadderClimbFromRedBeforeFirstAttempt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := ladderRungOneRed()
	seedClimbTask(t, s, from)

	if got := RungOf(TaskBuild{Attempt: 0}); got != 1 {
		t.Errorf("RungOf(attempt 0) = %d, want 1", got)
	}
	if got := RungOf(TaskBuild{Attempt: 4}); got != 4 {
		t.Errorf("RungOf(attempt 4) = %d, want 4", got)
	}

	move := RungMove{MovedBy: MovedByUnit, Cause: climbCause, Step: "step-1"}
	to := ClimbedBuild(from, 2, move.Cause)
	if err := climbOnce(ctx, s, climbEpic, from, to, move, nil, climbedAt()); err != nil {
		t.Fatalf("climbOnce: %v", err)
	}
	got := climbTaskOf(ctx, t, s, 1)
	wantRungs := []TaskRung{
		{Rung: 1, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
		{Rung: 2, Kind: RungAttempt, MovedBy: MovedByUnit, Cause: climbCause, Step: "step-1", Created: climbedAt()},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	if !reflect.DeepEqual(got.Build, to) {
		t.Errorf("build = %+v, want %+v", got.Build, to)
	}
}

// TestTaskLadderStartRefusesTheWrongTry checks that a try is started only on the try after the one that ended: a start
// of rung 1 after rung 1 ended is an error that leaves the ended try as it is.
func TestTaskLadderStartRefusesTheWrongTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := ladderRungOneRed()
	seedClimbTask(t, s, from)
	move := RungMove{MovedBy: MovedByUnit, Cause: climbCause}
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = climbCause
	if err := s.EndTry(ctx, climbEpic, 1, from, ended, move, "", nil, climbedAt()); err != nil {
		t.Fatalf("EndTry of attempt 0: %v", err)
	}
	if err := s.StartTry(ctx, climbEpic, 1, ended, ClimbedBuild(from, 1, climbCause), RungAttempt, nil, nil,
		climbedAt()); err == nil {
		t.Fatal("StartTry of try 1 after try 1 ended = nil, want an error")
	}
	if got := climbTaskOf(ctx, t, s, 1); len(got.Rungs) != 1 || !reflect.DeepEqual(got.Build, ended) {
		t.Errorf("after a refused start: rungs %+v build %+v, want only rung 1 and the build as ended", got.Rungs,
			got.Build)
	}
}

// TestTaskLadderClimbStoresNeedsFilesAndCapsCause checks that a climb stores the files its move names as the task's
// needs files, and that a later climb with none stores none. ClimbCause cuts a cause to TaskDecisionMax bytes when it
// is decided, and to TurnReasonMax bytes otherwise.
func TestTaskLadderClimbStoresNeedsFilesAndCapsCause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	seedClimbTask(t, s, from)

	files := []string{"internal/other/a.go"}
	move := RungMove{MovedBy: MovedByUnit, Cause: climbCause, NeedsFiles: files}
	climbed := ClimbedBuild(from, 2, move.Cause)
	if err := climbOnce(ctx, s, climbEpic, from, climbed, move, nil, climbedAt()); err != nil {
		t.Fatalf("ClimbTask with needs files: %v", err)
	}
	if got := climbTaskOf(ctx, t, s, 1).NeedsFiles; !reflect.DeepEqual(got, files) {
		t.Errorf("NeedsFiles after the climb = %v, want %v", got, files)
	}

	next := RungMove{MovedBy: MovedByUnit, Cause: climbCause}
	again := ClimbedBuild(climbed, 3, next.Cause)
	if err := climbOnce(ctx, s, climbEpic, climbed, again, next, nil, climbedAt()); err != nil {
		t.Fatalf("ClimbTask with no needs files: %v", err)
	}
	if got := climbTaskOf(ctx, t, s, 1).NeedsFiles; len(got) != 0 {
		t.Errorf("NeedsFiles after a climb with none = %v, want none", got)
	}

	long := strings.Repeat("c", TaskDecisionMax+100)
	if got := ClimbCause(long, true); len(got) != TaskDecisionMax {
		t.Errorf("ClimbCause decided = %d bytes, want %d", len(got), TaskDecisionMax)
	}
	if got := ClimbCause(long, false); len(got) != TurnReasonMax {
		t.Errorf("ClimbCause undecided = %d bytes, want %d", len(got), TurnReasonMax)
	}
}
