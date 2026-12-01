package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The invented values the any-try tests give: the deliverable and reason of each change of approach, and the cause a change
// of approach records for the try it ends.
const (
	anyTryDeliverable = "the change routed another way"
	anyTryReason      = "the first route cannot reach the store"
	anyTryCause       = "the planner's change of approach: " + anyTryReason
)

// anyTryChange is the change_approach action of task seq that sets anyTryDeliverable and sets no evidence.
func anyTryChange(seq int64) EpicActionInput {
	return EpicActionInput{Kind: ActionChangeApproach, Task: seq, Deliverable: anyTryDeliverable, Reason: anyTryReason}
}

// anyTrySplit is the split of task 1 of climbEpic into the descendants splits gives.
func anyTrySplit(splits []SplitTask) EpicActionInput {
	return EpicActionInput{Kind: ActionSplit, Task: 1, Split: splits, Reason: splitReason}
}

// anyTryAction stores input as an action of turn of climbEpic and returns it as the pending action of that turn.
func anyTryAction(ctx context.Context, t *testing.T, s *Store, turn int64, input EpicActionInput) PlannerAction {
	t.Helper()
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return insertActions(ctx, queries, climbEpic, turn, []EpicActionInput{input})
	}); err != nil {
		t.Fatalf("insert action of turn %d: %v", turn, err)
	}
	actions, err := s.PendingActions(ctx)
	if err != nil {
		t.Fatalf("PendingActions: %v", err)
	}
	for _, action := range actions {
		if action.Epic == climbEpic && action.Turn == turn {
			return action
		}
	}
	t.Fatalf("no pending action of turn %d of epic %s", turn, climbEpic)
	return PlannerAction{}
}

// anyTrySetBuild stores build as the build of task seq of climbEpic, moving it from the build stored now, so a test can start
// a unit on the task.
func anyTrySetBuild(ctx context.Context, t *testing.T, s *Store, seq int64, build TaskBuild) {
	t.Helper()
	if err := s.SetTaskBuild(ctx, climbEpic, seq, climbTaskOf(ctx, t, s, seq).Build, build); err != nil {
		t.Fatalf("SetTaskBuild of task %d: %v", seq, err)
	}
}

// anyTryOwn gives task 1 of climbEpic the files paths and claims R1 and R2, as a split needs its task to hold them.
func anyTryOwn(t *testing.T, s *Store, paths ...string) {
	t.Helper()
	ctx := context.Background()
	ladderApproachOwn(t, s, 1, paths...)
	for i, requirement := range []string{"R1", "R2"} {
		if _, err := s.fixtureExec(ctx,
			`INSERT INTO epic_task_requirements (epic, task, position, requirement) VALUES (?, 1, ?, ?)`,
			climbEpic, i, requirement); err != nil {
			t.Fatalf("claim %s by task 1: %v", requirement, err)
		}
	}
}

// anyTryRung returns the ladder row of rung n of task, and fails the test when the task holds none.
func anyTryRung(t *testing.T, task EpicTask, n int64) TaskRung {
	t.Helper()
	for _, rung := range task.Rungs {
		if rung.Rung == n {
			return rung
		}
	}
	t.Fatalf("task %d has no rung %d: rungs %+v", task.Seq, n, task.Rungs)
	return TaskRung{}
}

// anyTryWantTry checks that task moved from rung from to rung to by a change of approach: the rung it left ended failed with
// cause, the rung it moved to is of kind approach with cause, and the build is the try on that rung, on implement with
// nothing started and its failure the cause.
func anyTryWantTry(t *testing.T, task EpicTask, from, to int64, cause string) {
	t.Helper()
	if task.Build.Attempt != to || task.Build.Stage != stageImplement || task.Build.Step != "" ||
		task.Build.Refs != "" || task.Build.Rerun != 0 || task.Build.NoVerdicts != "" || task.Build.Held != "" {
		t.Errorf("build of task %d = %+v, want the try on rung %d on implement with nothing started", task.Seq,
			task.Build, to)
	}
	if task.Build.Failure != cause {
		t.Errorf("failure of task %d = %q, want %q", task.Seq, task.Build.Failure, cause)
	}
	left := anyTryRung(t, task, from)
	if left.Outcome != RungFailed || left.Reason != cause || !left.Ended.Equal(closeAt()) {
		t.Errorf("rung %d of task %d = %+v, want it ended failed with %q", from, task.Seq, left, cause)
	}
	next := anyTryRung(t, task, to)
	if next.Kind != RungApproach || next.MovedBy != "" || next.Cause != cause || next.Outcome != "" {
		t.Errorf("rung %d of task %d = %+v, want an approach rung with cause %q and no moved_by",
			to, task.Seq, next, cause)
	}
}

// anyTryApplied returns the change of approach version number that decision stored with anyTryDeliverable, applied.
func anyTryApplied(number int64, decision string) TaskVersion {
	deliverable := anyTryDeliverable
	return TaskVersion{
		Version: number, Source: SourceApproach, Decision: decision, Reason: anyTryReason, State: VersionApplied,
		Deliverable: &deliverable, Created: closeAt(), Settled: closeAt(),
	}
}

// anyTryFirstTry is the build of a task on its first try, running its implementer on rung 1.
func anyTryFirstTry() TaskBuild {
	return climbFrom()
}

// anyTryThirdTry is the build of a task on its third try, running its orchestrator's attempt on rung 3.
func anyTryThirdTry() TaskBuild {
	from := climbFrom()
	from.Attempt = OrchestratorRung
	from.Step = "step-3"
	return from
}

// TestChangeApproachAnyTryFirstTry checks that a change_approach on a task's first try ends that try as failed for the change
// and starts rung 2 as the next try, with the version stored applied and the action taken.
func TestChangeApproachAnyTryFirstTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, anyTryFirstTry())
	action := anyTryAction(ctx, t, s, 1, anyTryChange(1))

	stop, err := s.CarryOutAction(ctx, action, closeAt())
	if err != nil || stop != nil {
		t.Fatalf("CarryOutAction = %v, %v; want no steps and no error", stop, err)
	}
	task := climbTaskOf(ctx, t, s, 1)
	anyTryWantTry(t, task, 1, 2, anyTryCause)
	if want := []TaskVersion{anyTryApplied(2, "action-1-1")}; !reflect.DeepEqual(task.Versions, want) {
		t.Errorf("versions of task 1 = %+v, want %+v", task.Versions, want)
	}
	if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
		t.Errorf("action 1 state = %q refusal %q, want taken", state, refusal)
	}
}

// TestChangeApproachAnyTryThirdTry checks that a change_approach on a task's third try ends rung 3 as failed and starts rung 4
// as the next try, of kind approach.
func TestChangeApproachAnyTryThirdTry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, anyTryThirdTry())
	action := anyTryAction(ctx, t, s, 1, anyTryChange(1))

	stop, err := s.CarryOutAction(ctx, action, closeAt())
	if err != nil || stop != nil {
		t.Fatalf("CarryOutAction = %v, %v; want no steps and no error", stop, err)
	}
	anyTryWantTry(t, climbTaskOf(ctx, t, s, 1), OrchestratorRung, ApproachRung, anyTryCause)
}

// TestChangeApproachAnyTryAfterEarlierChange checks that a second change_approach on a task whose change of approach stands
// ends the try the first change started, and that the newest version is the one in force: both versions are stored, the
// second is the task's deliverable, and the try moves on from rung 2 to rung 3.
func TestChangeApproachAnyTryAfterEarlierChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, anyTryFirstTry())
	if _, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 1, anyTryChange(1)), closeAt()); err != nil {
		t.Fatalf("first change of approach: %v", err)
	}
	anyTrySetBuild(ctx, t, s, 1, TaskBuild{Stage: stageImplement, Base: "base-rev", Attempt: 2, Step: "step-2"})

	second := EpicActionInput{
		Kind: ActionChangeApproach, Task: 1, Deliverable: "the second route", Reason: "the second route is the one",
	}
	stop, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 2, second), closeAt())
	if err != nil || stop != nil {
		t.Fatalf("second change of approach = %v, %v; want no steps and no error", stop, err)
	}
	task := climbTaskOf(ctx, t, s, 1)
	anyTryWantTry(t, task, 2, 3, "the planner's change of approach: the second route is the one")
	if got := task.Deliverable; got != "the second route" {
		t.Errorf("deliverable of task 1 = %q, want the newer version's", got)
	}
	if n := len(task.Versions); n != 2 || task.Versions[1].Version != 3 {
		t.Errorf("versions of task 1 = %+v, want the second stored after the first as version 3", task.Versions)
	}
}

// TestChangeApproachAnyTryAwaitingVersionIsTheTrysOwn checks that a change_approach to a task that climbed onto rung 4 and
// has started no unit is the try's own version: the rung and the build stay as they were, and the version is stored.
func TestChangeApproachAnyTryAwaitingVersionIsTheTrysOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	ladderApproachOnRung5(t, s, nil)
	before := climbTaskOf(ctx, t, s, 1)
	action := anyTryAction(ctx, t, s, 1, anyTryChange(1))

	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
	after := climbTaskOf(ctx, t, s, 1)
	if !reflect.DeepEqual(after.Build, before.Build) || !reflect.DeepEqual(after.Rungs, before.Rungs) {
		t.Errorf("build %+v and rungs %+v after the change, want %+v and %+v", after.Build, after.Rungs,
			before.Build, before.Rungs)
	}
	if want := []TaskVersion{anyTryApplied(2, "action-1-1")}; !reflect.DeepEqual(after.Versions, want) {
		t.Errorf("versions of task 1 = %+v, want %+v", after.Versions, want)
	}
}

// TestChangeApproachAnyTryStopsRunningUnit checks that a change_approach taken while a unit runs on the task returns that
// unit's open step, which the runner stops, and starts the next try as the change of its own try.
func TestChangeApproachAnyTryStopsRunningUnit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, anyTryFirstTry())
	insertSplitStep(t, s, "step-running")
	action := anyTryAction(ctx, t, s, 1, anyTryChange(1))

	stop, err := s.CarryOutAction(ctx, action, closeAt())
	if err != nil || !reflect.DeepEqual(stop, []string{"step-running"}) {
		t.Fatalf("CarryOutAction = %v, %v; want the open step of task 1 and no error", stop, err)
	}
	anyTryWantTry(t, climbTaskOf(ctx, t, s, 1), 1, 2, anyTryCause)
}

// TestChangeApproachAnyTrySplitOnAnyTry checks that a split is taken on a task's first try, its third, after an earlier change
// of approach, and while a unit runs on it, which the split stops and returns.
func TestChangeApproachAnyTrySplitOnAnyTry(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, s *Store)
		stop  []string
	}{
		{
			name: "on its first try",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				seedClimbTask(t, s, anyTryFirstTry())
			},
		},
		{
			name: "on its third try",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				seedClimbTask(t, s, anyTryThirdTry())
			},
		},
		{
			name: "after an earlier change of approach",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				ctx := context.Background()
				seedClimbTask(t, s, anyTryFirstTry())
				if _, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 1, anyTryChange(1)), closeAt()); err != nil {
					t.Fatalf("earlier change of approach: %v", err)
				}
				anyTrySetBuild(ctx, t, s, 1, TaskBuild{Stage: stageImplement, Base: "base-rev", Attempt: 2, Step: "step-2"})
			},
		},
		{
			name: "while a unit runs",
			setup: func(t *testing.T, s *Store) {
				t.Helper()
				seedClimbTask(t, s, anyTryFirstTry())
				insertSplitStep(t, s, "step-running")
			},
			stop: []string{"step-running"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			c.setup(t, s)
			anyTryOwn(t, s, "index.go", "store.go")
			action := anyTryAction(ctx, t, s, 2, anyTrySplit(splitDescendants()))

			stop, err := s.CarryOutAction(ctx, action, closeAt())
			if err != nil || !reflect.DeepEqual(stop, c.stop) {
				t.Fatalf("CarryOutAction = %v, %v; want the steps %v and no error", stop, err, c.stop)
			}
			if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
				t.Errorf("action state = %q refusal %q, want taken", state, refusal)
			}
			if got := climbTaskOf(ctx, t, s, 1).Status; got != TaskSplit {
				t.Errorf("status of task 1 = %q, want %q", got, TaskSplit)
			}
			for _, seq := range []int64{2, 3} {
				if got := climbTaskOf(ctx, t, s, seq); got.Status != taskOpen || got.SplitFrom != 1 {
					t.Errorf("task %d = status %q split from %d, want open and split from task 1", seq,
						got.Status, got.SplitFrom)
				}
			}
		})
	}
}

// anyTryDescendants splits task 1 of climbEpic, which owns index.go, log.go and store.go, into task 2, which owns index.go and
// log.go, and task 3, which owns store.go.
func anyTryDescendants(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	seedClimbTask(t, s, anyTryFirstTry())
	anyTryOwn(t, s, "index.go", "store.go", "log.go")
	first := anyTrySplit([]SplitTask{
		{
			Title: "Index and log", Deliverable: "the index and log", Files: []string{"index.go", "log.go"},
			Claims: []string{"R1"}, Gate: "go test ./internal/index",
		},
		{
			Title: "Expose the store", Deliverable: "the store is exposed", Files: []string{"store.go"},
			Claims: []string{"R2"}, Gate: "go test ./internal/store",
		},
	})
	if _, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 2, first), closeAt()); err != nil {
		t.Fatalf("split of task 1: %v", err)
	}
}

// TestChangeApproachAnyTryOnDescendantChangesApproach checks that a change_approach taken on a descendant of a split starts the
// descendant's next try, as it does on any task.
func TestChangeApproachAnyTryOnDescendantChangesApproach(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	anyTryDescendants(t, s)
	anyTrySetBuild(ctx, t, s, 2, TaskBuild{Stage: stageImplement, Base: "base-rev", Attempt: 1, Step: "step-d"})

	stop, err := s.CarryOutAction(ctx, anyTryAction(ctx, t, s, 3, anyTryChange(2)), closeAt())
	if err != nil || stop != nil {
		t.Fatalf("change of approach to task 2 = %v, %v; want no steps and no error", stop, err)
	}
	anyTryWantTry(t, climbTaskOf(ctx, t, s, 2), 1, 2, anyTryCause)
}

// TestChangeApproachAnyTryOnDescendantSplits checks that a split is taken on a descendant of a split: task 2 ends as split,
// and its two descendants, 4 and 5, are open with task 2 as their split-from task.
func TestChangeApproachAnyTryOnDescendantSplits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	anyTryDescendants(t, s)
	second := []SplitTask{
		{Title: "Index", Deliverable: "the index", Files: []string{"index.go"}, Claims: []string{"R1"},
			Gate: "go test ./internal/index"},
		{Title: "Log", Deliverable: "the log", Files: []string{"log.go"}, Gate: "go test ./internal/log"},
	}
	action := anyTryAction(
		ctx,
		t,
		s,
		3,
		EpicActionInput{Kind: ActionSplit, Task: 2, Split: second, Reason: splitReason},
	)

	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatalf("split of task 2: %v", err)
	}
	if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
		t.Errorf("action state = %q refusal %q, want taken", state, refusal)
	}
	if got := climbTaskOf(ctx, t, s, 2).Status; got != TaskSplit {
		t.Errorf("status of task 2 = %q, want %q", got, TaskSplit)
	}
	for _, seq := range []int64{4, 5} {
		if got := climbTaskOf(ctx, t, s, seq).SplitFrom; got != 2 {
			t.Errorf("task %d SplitFrom = %d, want 2", seq, got)
		}
	}
}

// TestChangeApproachAnyTryRefusesNotOpen checks that a change_approach and a split on a task that is done, ended as a gap,
// failed or split are refused, and write nothing. Each refusal names what is possible instead.
func TestChangeApproachAnyTryRefusesNotOpen(t *testing.T) {
	t.Parallel()
	const reopen = "send_back reopens it at implement with your reason as its failure"
	for _, c := range []struct {
		name, status, refusal string
	}{
		{"a done task", "done", "task 1 of epic " + climbEpic + " is done; " + reopen},
		{"a task that ended as a gap", "gap", "task 1 of epic " + climbEpic + " ended as a gap; " + reopen},
		{"a failed task", "failed", "task 1 of epic " + climbEpic + " has failed; " + reopen},
		{
			"a split task", "split",
			"task 1 of epic " + climbEpic + " was split into its descendants; act on those instead",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			seedClimbTask(t, s, anyTryFirstTry())
			if _, err := s.fixtureExec(ctx, `UPDATE epic_tasks SET status = ? WHERE epic = ? AND seq = 1`,
				c.status, climbEpic); err != nil {
				t.Fatalf("set status of task 1: %v", err)
			}
			before := climbTaskOf(ctx, t, s, 1)
			change := anyTryAction(ctx, t, s, 1, anyTryChange(1))
			stop, err := s.CarryOutAction(ctx, change, closeAt())
			if err != nil || stop != nil {
				t.Fatalf("CarryOutAction = %v, %v; want no steps and no error for a refusal", stop, err)
			}
			requireRefusedAction(t, s, change, "change approach of task 1", c.refusal)
			if versions := ladderApproachVersions(t, s); versions != 0 {
				t.Errorf("versions of epic %s = %d after the refusal, want none", climbEpic, versions)
			}

			split := anyTryAction(ctx, t, s, 2, anyTrySplit(splitDescendants()))
			splitRefusedAlone(t, s, split, c.refusal)
			if after := climbTaskOf(ctx, t, s, 1); !reflect.DeepEqual(after.Build, before.Build) {
				t.Errorf("build of task 1 = %+v after the refusals, want %+v", after.Build, before.Build)
			}
		})
	}
}

// TestChangeApproachAnyTryRefusesClosedEpic checks that a change_approach and a split on an open task of a closed epic are
// refused, and write nothing.
func TestChangeApproachAnyTryRefusesClosedEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	seedClimbTask(t, s, anyTryFirstTry())
	if _, err := s.fixtureExec(
		ctx,
		`UPDATE epics SET phase = ? WHERE id = ?`,
		PhaseClosedShipped,
		climbEpic,
	); err != nil {
		t.Fatalf("close epic %s: %v", climbEpic, err)
	}
	const refusal = "epic " + climbEpic + " is closed"

	change := anyTryAction(ctx, t, s, 1, anyTryChange(1))
	stop, err := s.CarryOutAction(ctx, change, closeAt())
	if err != nil || stop != nil {
		t.Fatalf("CarryOutAction = %v, %v; want no steps and no error for a refusal", stop, err)
	}
	requireRefusedWithoutTrigger(t, s, change, "change approach of task 1", refusal)
	if versions := ladderApproachVersions(t, s); versions != 0 {
		t.Errorf("versions of epic %s = %d after the refusal, want none", climbEpic, versions)
	}

	splitRefusedAlone(t, s, anyTryAction(ctx, t, s, 2, anyTrySplit(splitDescendants())), refusal)
}
