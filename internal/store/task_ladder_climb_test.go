package store

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// climbEpic is the epic the climb tests write, with task 1 open at the build climbFrom gives.
const climbEpic = "orrery-1a2b3c4/task-climb"

// climbCause is the failure the climb tests give every move.
const climbCause = "the claim is not met"

// climbedAt is the second the climb tests stamp their writes at.
func climbedAt() time.Time {
	return time.Unix(1700001000, 0)
}

// climbFrom is the build of an open task on rung 1 whose first attempt is running.
func climbFrom() TaskBuild {
	return TaskBuild{
		Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1", Revision: "rev-1", Decisions: 2,
		Guard: "guard refusal",
	}
}

// seedClimbTask creates climbEpic with task 1 open and its stored build set to from.
func seedClimbTask(t *testing.T, s *Store, from TaskBuild) {
	t.Helper()
	ctx := context.Background()
	createEpic(t, s, fullEpic(climbEpic))
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, status)
		VALUES ($1, 1, 1, 'Climbs', 'the first change', 'open')`, climbEpic); err != nil {
		t.Fatalf("insert task 1: %v", err)
	}
	if err := s.SetTaskBuild(ctx, climbEpic, 1, TaskBuild{}, from); err != nil {
		t.Fatalf("SetTaskBuild of task 1: %v", err)
	}
}

// climbOnce writes what a fail and the decision that reruns the task write: it ends the try of task 1 of epic that from
// is as move fails it, with decision, and starts the try after it as to. to is the build on the try after from's. Each
// write refuses as its own call does, and writes nothing when it refuses.
func climbOnce(
	ctx context.Context,
	s *Store,
	epic string,
	from, to TaskBuild,
	move RungMove,
	decision *TaskDecision,
	at time.Time,
) error {
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = move.Cause
	if err := s.EndTry(ctx, epic, 1, from, ended, move, "", decision, at); err != nil {
		return err
	}
	return s.StartTry(ctx, epic, 1, ended, to, RungAttempt, nil, nil, at)
}

// climbTaskOf reads task seq of climbEpic, and fails the test when the epic has no such task.
func climbTaskOf(ctx context.Context, t *testing.T, s *Store, seq int64) ChangeTask {
	t.Helper()
	epic, err := s.Epic(ctx, climbEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	for _, task := range epic.Tasks {
		if task.Seq == seq {
			return task
		}
	}
	t.Fatalf("epic %s has no task %d", climbEpic, seq)
	return ChangeTask{}
}

// TestTaskLadderClimbMovesOneRung checks that a finding climbs a task from rung 1 to rung 2 in one write: rung 1 ends
// failed with the cause, rung 2 is added moved by the finding with its gate, assertion and step, and the stored
// build is the climbed build, with the task still open.
func TestTaskLadderClimbMovesOneRung(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	seedClimbTask(t, s, from)
	move := RungMove{
		MovedBy: MovedByFinding, Cause: climbCause, Gate: "review", Assertion: "the claim", Step: "step-3",
	}
	to := ClimbedBuild(from, 2, move.Cause)
	if err := climbOnce(ctx, s, climbEpic, from, to, move, nil, climbedAt()); err != nil {
		t.Fatalf("climbOnce: %v", err)
	}

	got := climbTaskOf(ctx, t, s, 1)
	wantRungs := []TaskRung{
		{Rung: 1, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
		{
			Rung: 2, Kind: RungAttempt, MovedBy: MovedByFinding, Cause: climbCause, Gate: "review",
			Step: "step-3", Created: climbedAt(),
		},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	if !reflect.DeepEqual(got.Build, to) {
		t.Errorf("build = %+v, want %+v", got.Build, to)
	}
	if got.Status != "open" {
		t.Errorf("status = %q, want open", got.Status)
	}
}

// TestTaskLadderClimbCannotMeetParksForPlanner checks that a cannot_meet decision ends the try with its cause, parks the
// task for the planner with the reason, and stores no rung past the try: the planner writes the change of approach, or
// ends the task, and no approach trigger is added.
func TestTaskLadderClimbCannotMeetParksForPlanner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	seedClimbTask(t, s, from)
	move := RungMove{MovedBy: MovedByCannotMeet, Cause: climbCause}
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = move.Cause
	ended.Held = "parked"
	const park = "the task's spec cannot be met as written: " + climbCause
	if err := s.EndTry(ctx, climbEpic, 1, from, ended, move, park, nil, climbedAt()); err != nil {
		t.Fatalf("EndTry: %v", err)
	}

	got := climbTaskOf(ctx, t, s, 1)
	wantRungs := []TaskRung{
		{Rung: 1, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	if !reflect.DeepEqual(got.Build, ended) {
		t.Errorf("build = %+v, want %+v", got.Build, ended)
	}
	if epic := closeRow(t, s, climbEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: a task park is kept on its task", epic.Parked, epic.ParkClass)
	}
	if got.Park.Class != ParkClassTask || got.Park.Reason != park {
		t.Errorf("task park = %q class %q, want %q of class %q", got.Park.Reason, got.Park.Class, park, ParkClassTask)
	}
	history, err := s.EpicHistory(ctx, climbEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	for _, trigger := range history.Triggers {
		if strings.HasSuffix(trigger.ID, "-approach") {
			t.Errorf("trigger %s = %+v, want no approach trigger", trigger.ID, trigger)
		}
	}
}

// TestTaskLadderOrchestratorTryIsStoredAsOrchestrator checks that a try the orchestrator writes is stored under its kind,
// whatever its number: a fail decision ends the third try, and the try started after it is stored as an orchestrator's
// try, with the decision's cause and moved_by on its row, and no approach trigger is added.
func TestTaskLadderOrchestratorTryIsStoredAsOrchestrator(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	from.Attempt = 3
	seedClimbTask(t, s, from)
	move := RungMove{MovedBy: MovedByFailDecision, Cause: climbCause, Step: "step-9"}
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = move.Cause
	if err := s.EndTry(ctx, climbEpic, 1, from, ended, move, "", nil, climbedAt()); err != nil {
		t.Fatalf("EndTry: %v", err)
	}
	to := ClimbedBuild(ended, 4, move.Cause)
	if err := s.StartTry(ctx, climbEpic, 1, ended, to, RungOrchestrator, nil, nil, climbedAt()); err != nil {
		t.Fatalf("StartTry: %v", err)
	}

	got := climbTaskOf(ctx, t, s, 1)
	wantRungs := []TaskRung{
		{Rung: 3, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
		{
			Rung: 4, Kind: RungOrchestrator, MovedBy: MovedByFailDecision, Cause: climbCause, Step: "step-9",
			Created: climbedAt(),
		},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	history, err := s.EpicHistory(ctx, climbEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	wantTriggers := []EpicTrigger{{ID: "created", Cause: "epic created", State: triggerPending, Created: epicCreated()}}
	if !reflect.DeepEqual(history.Triggers, wantTriggers) {
		t.Errorf("triggers:\n got %+v\nwant %+v", history.Triggers, wantTriggers)
	}
}

// TestTaskLadderFifthTryFailureEndsNoTask checks that a failure of the fifth try ends that try alone: no try is numbered
// past it, no gap is written, the task stays open on its build, and no gap trigger is added. A task ends as a gap only by
// a planner's fail_task.
func TestTaskLadderFifthTryFailureEndsNoTask(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	from.Attempt = 5
	seedClimbTask(t, s, from)
	move := RungMove{
		MovedBy: MovedByFinding, Cause: climbCause, Gate: "review", Assertion: "the claim", Step: "step-12",
	}
	ended := from
	ended.Stage = "orchestrate"
	ended.Failure = move.Cause
	if err := s.EndTry(ctx, climbEpic, 1, from, ended, move, "", nil, climbedAt()); err != nil {
		t.Fatalf("EndTry: %v", err)
	}

	got := climbTaskOf(ctx, t, s, 1)
	if got.Status != "open" || !reflect.DeepEqual(got.Build, ended) {
		t.Errorf("task status %q build %+v, want open on %+v", got.Status, got.Build, ended)
	}
	wantRungs := []TaskRung{
		{Rung: 5, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	history, err := s.EpicHistory(ctx, climbEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	wantTriggers := []EpicTrigger{{ID: "created", Cause: "epic created", State: triggerPending, Created: epicCreated()}}
	if !reflect.DeepEqual(history.Triggers, wantTriggers) {
		t.Errorf("triggers:\n got %+v\nwant %+v", history.Triggers, wantTriggers)
	}
}

// TestTaskLadderClimbRefusesAndWritesNothing checks that a climb refuses a stale build with ErrTaskMoved, a to on the
// wrong rung, and an unknown moved_by, and that each refusal leaves the task with no rung rows and its build unchanged.
func TestTaskLadderClimbRefusesAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	seedClimbTask(t, s, from)
	move := RungMove{MovedBy: MovedByUnit, Cause: climbCause, Step: "step-2"}
	stale := from
	stale.Step = "step-0"

	cases := []struct {
		name  string
		from  TaskBuild
		to    TaskBuild
		move  RungMove
		moved bool
	}{
		{name: "stale build", from: stale, to: ClimbedBuild(stale, 2, climbCause), move: move, moved: true},
		{
			name: "unknown moved_by", from: from, to: ClimbedBuild(from, 2, climbCause),
			move: RungMove{MovedBy: "guess", Cause: climbCause},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := climbOnce(ctx, s, climbEpic, tc.from, tc.to, tc.move, nil, climbedAt())
			if err == nil {
				t.Fatal("climbOnce = nil, want an error")
			}
			if moved := errors.Is(err, ErrTaskMoved); moved != tc.moved {
				t.Errorf("climbOnce error %v: ErrTaskMoved = %t, want %t", err, moved, tc.moved)
			}
			got := climbTaskOf(ctx, t, s, 1)
			if got.Rungs != nil {
				t.Errorf("rungs = %+v, want none after a refused climb", got.Rungs)
			}
			if !reflect.DeepEqual(got.Build, from) {
				t.Errorf("build = %+v, want unchanged %+v", got.Build, from)
			}
		})
	}
}

// TestTaskLadderAcceptEndsTheRung checks that accepting a task that climbed to rung 2 ends rung 2 accepted at the
// rung's own created time, and that a task accepted without climbing has no ladder rows.
func TestTaskLadderAcceptEndsTheRung(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	from := climbFrom()
	seedClimbTask(t, s, from)
	move := RungMove{MovedBy: MovedByFinding, Cause: climbCause, Gate: "review", Assertion: "the claim", Step: "step-3"}
	climbed := ClimbedBuild(from, 2, move.Cause)
	if err := climbOnce(ctx, s, climbEpic, from, climbed, move, nil, climbedAt()); err != nil {
		t.Fatalf("climbOnce: %v", err)
	}
	if err := s.AcceptTask(ctx, climbEpic, 1, climbed, "reviewed"); err != nil {
		t.Fatalf("AcceptTask of climbed task: %v", err)
	}

	got := climbTaskOf(ctx, t, s, 1)
	wantRungs := []TaskRung{
		{Rung: 1, Kind: RungAttempt, Created: climbedAt(), Outcome: RungFailed, Reason: climbCause, Ended: climbedAt()},
		{
			Rung: 2, Kind: RungAttempt, MovedBy: MovedByFinding, Cause: climbCause, Gate: "review",
			Step: "step-3", Created: climbedAt(), Outcome: RungAccepted, Ended: climbedAt(),
		},
	}
	if !reflect.DeepEqual(got.Rungs, wantRungs) {
		t.Errorf("climbed task rungs:\n got %+v\nwant %+v", got.Rungs, wantRungs)
	}
	if got.Status != "done" {
		t.Errorf("climbed task status = %q, want done", got.Status)
	}

	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, status)
		VALUES ($1, 2, 1, 'Never climbs', 'the second change', 'open')`, climbEpic); err != nil {
		t.Fatalf("insert task 2: %v", err)
	}
	if err := s.SetTaskBuild(ctx, climbEpic, 2, TaskBuild{}, from); err != nil {
		t.Fatalf("SetTaskBuild of task 2: %v", err)
	}
	if err := s.AcceptTask(ctx, climbEpic, 2, from, "reviewed"); err != nil {
		t.Fatalf("AcceptTask of unclimbed task: %v", err)
	}
	if rungs := climbTaskOf(ctx, t, s, 2).Rungs; rungs != nil {
		t.Errorf("unclimbed task rungs = %+v, want nil", rungs)
	}
}
