package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// TestSetTaskBuildFaultStoresTheBuildAndTheFault: the write moves the build as SetTaskBuild does and stores the fault,
// which the task reads back whole, every failure of its chain included. A planned task reads back none, and a later
// fault replaces the earlier.
func TestSetTaskBuildFaultStoresTheBuildAndTheFault(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)
	if got := buildTaskOf(t, s, 1).Fault; !reflect.DeepEqual(got, TaskFault{}) {
		t.Fatalf("fault of a planned task = %+v, want none", got)
	}

	from := buildTaskOf(t, s, 1).Build
	to := TaskBuild{Stage: "red", Base: buildBase, Rerun: 1}
	fault := TaskFault{
		Position: "g0 red a0 r1 p0 f0 d0", Texts: []string{"red did not start: refused"},
		At: time.Unix(1700000000, 0), Wait: time.Minute,
	}
	if err := s.SetTaskBuildFault(ctx, buildEpic, 1, from, to, fault); err != nil {
		t.Fatalf("SetTaskBuildFault: %v", err)
	}
	task := buildTaskOf(t, s, 1)
	if task.Build != to || !reflect.DeepEqual(task.Fault, fault) {
		t.Errorf("build %+v fault %+v, want %+v and %+v", task.Build, task.Fault, to, fault)
	}
	if got := buildTaskOf(t, s, 2).Fault; !reflect.DeepEqual(got, TaskFault{}) {
		t.Errorf("fault of task 2 = %+v, want none", got)
	}

	next := to
	next.Rerun = 2
	later := TaskFault{
		Position: "g0 red a0 r2 p0 f0 d0",
		Texts:    []string{"red did not start: refused", "red did not start: other"},
		At:       fault.At,
		Wait:     2 * time.Minute,
	}
	if err := s.SetTaskBuildFault(ctx, buildEpic, 1, to, next, later); err != nil {
		t.Fatalf("SetTaskBuildFault again: %v", err)
	}
	if got := buildTaskOf(t, s, 1).Fault; !reflect.DeepEqual(got, later) {
		t.Errorf("fault after the second write = %+v, want %+v", got, later)
	}
}

// TestSetTaskBuildFaultFromAMovedBuildWritesNothing: a write from a build that is not the stored one is ErrTaskMoved,
// and neither the build nor the fault is stored.
func TestSetTaskBuildFaultFromAMovedBuildWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)
	before := rowsOf(t, s.db.DB, "epic_tasks")
	err := s.SetTaskBuildFault(
		ctx,
		buildEpic,
		1,
		TaskBuild{Stage: "implement"},
		TaskBuild{Stage: "implement", Rerun: 1},
		TaskFault{Position: "p", Texts: []string{"implement did not start: refused"}},
	)
	if !errors.Is(err, ErrTaskMoved) {
		t.Fatalf("SetTaskBuildFault from a moved build: err = %v, want ErrTaskMoved", err)
	}
	if got := rowsOf(t, s.db.DB, "epic_tasks"); !reflect.DeepEqual(got, before) {
		t.Errorf("epic_tasks after the refused write = %v, want %v", got, before)
	}
}

// TestSetTaskBuildWakingAddsEachTriggerUnderAFreeID: the write moves the build and adds each trigger pending with its
// cause, and a trigger whose id the epic already holds takes the next free id, so a second loss wakes the planner too.
// A write from a moved build adds no trigger.
func TestSetTaskBuildWakingAddsEachTriggerUnderAFreeID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := plannedBuildEpic(t)
	at := time.Unix(1700000000, 0)
	from := buildTaskOf(t, s, 1).Build
	to := from
	to.Failure = "T1 lost dependency T2: failed"
	lost := []NodeTrigger{{ID: "T1-lost-T2", Cause: "T1 lost dependency T2: failed"}}
	if err := s.SetTaskBuildWaking(ctx, buildEpic, 1, from, to, lost, at); err != nil {
		t.Fatalf("SetTaskBuildWaking: %v", err)
	}
	again := to
	again.Failure += "; again"
	if err := s.SetTaskBuildWaking(ctx, buildEpic, 1, to, again, lost, at); err != nil {
		t.Fatalf("SetTaskBuildWaking again: %v", err)
	}
	if err := s.SetTaskBuildWaking(
		ctx,
		buildEpic,
		1,
		to,
		again,
		[]NodeTrigger{{ID: "moved", Cause: "x"}},
		at,
	); !errors.Is(
		err,
		ErrTaskMoved,
	) {
		t.Fatalf("SetTaskBuildWaking from a moved build: err = %v, want ErrTaskMoved", err)
	}
	if got := buildTaskOf(t, s, 1).Build; got != again {
		t.Errorf("build = %+v, want %+v", got, again)
	}
	triggers, err := s.TurnTriggers(ctx, buildEpic, 0)
	if err != nil {
		t.Fatalf("TurnTriggers: %v", err)
	}
	var lostIDs []string
	for _, trigger := range triggers {
		if trigger.Cause == "T1 lost dependency T2: failed" && trigger.State == triggerPending {
			lostIDs = append(lostIDs, trigger.ID)
		}
		if trigger.ID == "moved" {
			t.Errorf("trigger %q stored by a refused write", trigger.ID)
		}
	}
	if !reflect.DeepEqual(lostIDs, []string{"T1-lost-T2", "T1-lost-T2-2"}) {
		t.Errorf("pending lost dependency triggers %v, want T1-lost-T2 and T1-lost-T2-2", lostIDs)
	}
}
