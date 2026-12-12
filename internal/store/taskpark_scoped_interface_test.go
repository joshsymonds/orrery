package store

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// TestTaskParkScopedInterfaceClassScope: only a task park holds its task alone. Every other class, and the empty
// class of a park stored before 00050_park_class.sql, is epic-level, so it stops every task.
func TestTaskParkScopedInterfaceClassScope(t *testing.T) {
	t.Parallel()
	tests := []struct {
		class ParkClass
		holds bool
	}{
		{ParkClassReleaseOwnerStop, false},
		{ParkClassBranch, false},
		{ParkClassRefMove, false},
		{ParkClassOrchestrator, false},
		{ParkClassHandedOver, false},
		{ParkClassNode, false},
		{ParkClassTask, true},
		{ParkClassLoop, false},
		{ParkClassNotBuilt, false},
		{ParkClassStall, false},
		{ParkClassReleaseStep, false},
		{"", false},
	}
	for _, tt := range tests {
		if got := tt.class.HoldsTask(); got != tt.holds {
			t.Errorf("ParkClass(%q).HoldsTask() = %v, want %v", tt.class, got, tt.holds)
		}
	}
}

// TestTaskParkScopedInterfaceColumnsRoundTrip: a park SetEpicTaskPark writes to one task reads back on that task as its
// class, reason and wake, and no other task of the epic holds it. ClearEpicTaskPark leaves the task unparked, which
// reads as the zero TaskPark.
func TestTaskParkScopedInterfaceColumnsRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = claimEpic
	createEpic(t, s, fullEpic(id))
	addPendingTrigger(t, s)
	if _, err := s.ClaimTurn(ctx, id, claimedAt()); err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	if err := s.CompleteTurn(ctx, id, 1, plannedTurn(), completedAt()); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	readTask := func(seq int64) ChangeTask {
		t.Helper()
		row, err := s.Epic(ctx, id)
		if err != nil {
			t.Fatalf("Epic: %v", err)
		}
		for _, task := range row.Tasks {
			if task.Seq == seq {
				return task
			}
		}
		t.Fatalf("epic %s has no task %d", id, seq)
		return ChangeTask{}
	}
	if got := readTask(1).Park; got != (TaskPark{}) || got.Parked() {
		t.Fatalf("park of an unparked task = %+v, want the zero TaskPark", got)
	}

	park := TaskPark{Class: ParkClassTask, Reason: "the build parked on its gate", Wake: "t2"}
	if err := s.fixtureQueries().SetEpicTaskPark(ctx, sqlcgen.SetEpicTaskParkParams{
		Epic: id, Seq: 1, ParkClass: string(park.Class), Park: park.Reason, ParkWake: park.Wake,
	}); err != nil {
		t.Fatalf("SetEpicTaskPark: %v", err)
	}
	if got := readTask(1).Park; got != park || !got.Parked() {
		t.Errorf("park of task 1 = %+v, want %+v", got, park)
	}
	if got := readTask(2).Park; got != (TaskPark{}) {
		t.Errorf("park of task 2 = %+v, want none", got)
	}

	if err := s.fixtureQueries().ClearEpicTaskPark(ctx, sqlcgen.ClearEpicTaskParkParams{
		Epic: id, Seq: 1,
	}); err != nil {
		t.Fatalf("ClearEpicTaskPark: %v", err)
	}
	if got := readTask(1).Park; got != (TaskPark{}) || got.Parked() {
		t.Errorf("park after ClearEpicTaskPark = %+v, want the zero TaskPark", got)
	}
}
