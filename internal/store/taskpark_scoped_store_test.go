package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// scopedEpic is the invented epic the task park tests create. It is planned into tasks 1 and 2 with no park.
const scopedEpic = "orrery-5d3e2f1/epic-scoped"

// scopedAt is the second the task park tests park and end tries at.
func scopedAt() time.Time {
	return time.Unix(1700003000, 0)
}

// scopedPlannedStore returns a store holding scopedEpic, planned into task 1 and task 2 and parked on neither.
func scopedPlannedStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(scopedEpic))
	turn, err := s.ClaimTurn(ctx, scopedEpic, claimedAt())
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := PlannerTurnResult{Tasks: []EpicTaskInput{chainTask("write the store"), chainTask("write the index")}}
	if err = s.CompleteTurn(ctx, scopedEpic, turn.Seq, plan, completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	return s
}

// scopedPark parks task seq of scopedEpic as a task park with reason, moving its build from the zero build.
func scopedPark(t *testing.T, s *Store, seq int64, reason string) {
	t.Helper()
	to := TaskBuild{Stage: "red", Base: "base-rev", Held: "parked"}
	if err := s.ParkTask(context.Background(), scopedEpic, seq, TaskBuild{}, to, ParkClassTask, reason,
		scopedAt()); err != nil {
		t.Fatalf("ParkTask of task %d: %v", seq, err)
	}
}

// requirePendingWake fails unless park's wake is the id of a pending trigger of scopedEpic whose cause is park's reason.
func requirePendingWake(t *testing.T, s *Store, park TaskPark) {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), scopedEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	for _, trigger := range history.Triggers {
		if trigger.ID != park.Wake {
			continue
		}
		if trigger.State != triggerPending || trigger.Cause != park.Reason {
			t.Errorf("wake %q = state %q cause %q, want pending with cause %q",
				trigger.ID, trigger.State, trigger.Cause, park.Reason)
		}
		return
	}
	t.Errorf("wake %q of park %+v is not a trigger of epic %s", park.Wake, park, scopedEpic)
}

// TestTaskParkScopedStoreKeptOnTaskNotEpicSlot checks that ParkTask as a task park keeps the park on its task: the
// epic's park slot stays empty, and the task holds the class, the reason and the id of the pending trigger that wakes
// the planner.
func TestTaskParkScopedStoreKeptOnTaskNotEpicSlot(t *testing.T) {
	t.Parallel()
	s := scopedPlannedStore(t)
	const reason = "the build of T1 parked on its gate"
	scopedPark(t, s, 1, reason)

	if epic := closeRow(t, s, scopedEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: a task park is kept on its task", epic.Parked, epic.ParkClass)
	}
	park := taskParkOf(t, s, scopedEpic, 1)
	if park.Class != ParkClassTask || park.Reason != reason || park.Wake == "" {
		t.Fatalf("park of task 1 = %+v, want class %q, reason %q and a wake trigger", park, ParkClassTask, reason)
	}
	requirePendingWake(t, s, park)
	if other := taskParkOf(t, s, scopedEpic, 2); other != (TaskPark{}) {
		t.Errorf("park of task 2 = %+v, want none: a park holds only its task", other)
	}
}

// TestTaskParkScopedStoreTwoTasksKeepTheirOwn checks that two tasks parked one after the other each keep their own
// reason and wake, and that clearTaskPark empties one task's park and leaves the other parked.
func TestTaskParkScopedStoreTwoTasksKeepTheirOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := scopedPlannedStore(t)
	const first = "the build of T1 parked on its gate"
	const second = "the build of T2 parked on its race"
	scopedPark(t, s, 1, first)
	scopedPark(t, s, 2, second)

	one := taskParkOf(t, s, scopedEpic, 1)
	two := taskParkOf(t, s, scopedEpic, 2)
	if one.Class != ParkClassTask || one.Reason != first || two.Class != ParkClassTask || two.Reason != second {
		t.Fatalf("parks = task 1 %+v and task 2 %+v, want %q on task 1 and %q on task 2", one, two, first, second)
	}
	if one.Wake == two.Wake {
		t.Errorf("tasks 1 and 2 share wake %q, want a trigger each", one.Wake)
	}
	requirePendingWake(t, s, one)
	requirePendingWake(t, s, two)

	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		return clearTaskPark(ctx, queries, scopedEpic, 1)
	}); err != nil {
		t.Fatalf("clearTaskPark of task 1: %v", err)
	}
	if got := taskParkOf(t, s, scopedEpic, 1); got != (TaskPark{}) {
		t.Errorf("park of task 1 after clearTaskPark = %+v, want none", got)
	}
	if got := taskParkOf(t, s, scopedEpic, 2); got != two {
		t.Errorf("park of task 2 after clearing task 1 = %+v, want %+v", got, two)
	}
}

// TestTaskParkScopedStoreRepeatJoinsTaskChain checks that EndTry with a park reason, the ladder's repeat handoff, keeps
// the park on its task, and that its park row joins the chain of the task's earlier park: the park's history lists the
// earlier park's reason.
func TestTaskParkScopedStoreRepeatJoinsTaskChain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := scopedPlannedStore(t)
	const first = "the build of T1 parked on its gate"
	parked := TaskBuild{Stage: "implement", Base: "base-rev", Attempt: 1, Step: "step-1", Held: "parked"}
	if err := s.ParkTask(ctx, scopedEpic, 1, TaskBuild{}, parked, ParkClassTask, first, scopedAt()); err != nil {
		t.Fatalf("ParkTask of task 1: %v", err)
	}

	const second = "the same tree fails the same gate again"
	move := RungMove{MovedBy: MovedByUnit, Cause: "the gate exits 2", Gate: "race", Step: "step-1", Tree: "tree-1",
		Signature: "sig-1"}
	ended := parked
	ended.Step = ""
	ended.Failure = move.Cause
	if err := s.EndTry(ctx, scopedEpic, 1, parked, ended, move, second, nil, scopedAt()); err != nil {
		t.Fatalf("EndTry with a park: %v", err)
	}

	if epic := closeRow(t, s, scopedEpic); epic.Parked != "" || epic.ParkClass != "" {
		t.Errorf("epic park = %q class %q, want none: a task park is kept on its task", epic.Parked, epic.ParkClass)
	}
	park := taskParkOf(t, s, scopedEpic, 1)
	if park.Class != ParkClassTask || park.Reason != second {
		t.Fatalf("park of task 1 = %+v, want class %q and reason %q", park, ParkClassTask, second)
	}
	requirePendingWake(t, s, park)
	history := taskParkHistory(t, s, scopedEpic, 1)
	if history.Seq != 2 || history.Park != second || !reflect.DeepEqual(history.Earlier, []string{first}) {
		t.Errorf("park history of task 1 = %+v, want park 2 %q after %q", history, second, first)
	}
}

// TestTaskParkScopedStoreEpicClassesKeepTheSlot checks that a park of an epic-level class still fills the epic's park
// slot, through ParkTask or ParkEpic, and leaves the task's park empty.
func TestTaskParkScopedStoreEpicClassesKeepTheSlot(t *testing.T) {
	t.Parallel()
	t.Run("ref_move through ParkTask", func(t *testing.T) {
		t.Parallel()
		s := scopedPlannedStore(t)
		const reason = "the ref moved under the task"
		to := TaskBuild{Stage: "red", Base: "base-rev", Held: "parked"}
		err := s.ParkTask(context.Background(), scopedEpic, 1, TaskBuild{}, to, ParkClassRefMove, reason, scopedAt())
		if err != nil {
			t.Fatalf("ParkTask of a ref_move park: %v", err)
		}
		if epic := closeRow(t, s, scopedEpic); epic.Parked != reason || epic.ParkClass != ParkClassRefMove {
			t.Errorf("epic park = %q class %q, want %q of class %q",
				epic.Parked, epic.ParkClass, reason, ParkClassRefMove)
		}
		if got := taskParkOf(t, s, scopedEpic, 1); got != (TaskPark{}) {
			t.Errorf("park of task 1 = %+v, want none: a ref_move park is an epic park", got)
		}
	})
	t.Run("task park after an epic park keeps the epic's history", func(t *testing.T) {
		t.Parallel()
		s := scopedPlannedStore(t)
		const reason = "the node check needs the planner"
		if err := s.ParkEpic(context.Background(), scopedEpic, ParkClassNode, reason, scopedAt()); err != nil {
			t.Fatalf("ParkEpic of a node park: %v", err)
		}
		const later = "the build of T2 parked on its gate"
		scopedPark(t, s, 2, later)
		history, err := s.ParkHistory(context.Background(), scopedEpic)
		if err != nil {
			t.Fatalf("ParkHistory: %v", err)
		}
		if history.Park != reason || history.Seq != 1 {
			t.Errorf("park history of the epic = %+v, want its node park %q as park 1, not the task park %q",
				history, reason, later)
		}
	})
	t.Run("branch through ParkEpic", func(t *testing.T) {
		t.Parallel()
		s := scopedPlannedStore(t)
		const reason = "the branch needs an owner's call"
		if err := s.ParkEpic(context.Background(), scopedEpic, ParkClassBranch, reason, scopedAt()); err != nil {
			t.Fatalf("ParkEpic of a branch park: %v", err)
		}
		if epic := closeRow(t, s, scopedEpic); epic.Parked != reason || epic.ParkClass != ParkClassBranch {
			t.Errorf("epic park = %q class %q, want %q of class %q",
				epic.Parked, epic.ParkClass, reason, ParkClassBranch)
		}
		for _, seq := range []int64{1, 2} {
			if got := taskParkOf(t, s, scopedEpic, seq); got != (TaskPark{}) {
				t.Errorf("park of task %d = %+v, want none: a branch park is an epic park", seq, got)
			}
		}
	})
}
