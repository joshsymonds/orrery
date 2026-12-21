package store

import (
	"context"
	"reflect"
	"testing"
)

// TestSplitKeepsDependsOnDescendantsTakeParentDependsOn checks that each descendant of a split takes the depends_on of
// the task it splits: task 1 depends on task 2, and each of its descendants, 3 and 4, depends on task 2 too.
func TestSplitKeepsDependsOnDescendantsTakeParentDependsOn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	splitSeed(t, s, "")
	if _, err := s.fixtureExec(ctx,
		`INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, status, depends_on)
		VALUES ($1, 2, 1, 'Base', 'the base change', 'open', '')`, climbEpic); err != nil {
		t.Fatalf("insert task 2: %v", err)
	}
	if _, err := s.fixtureExec(ctx, `UPDATE epic_tasks SET depends_on = '2' WHERE epic = $1 AND seq = 1`,
		climbEpic); err != nil {
		t.Fatalf("set depends on of task 1: %v", err)
	}
	action := splitAction(t, s, splitDescendants())
	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
	for _, seq := range []int64{3, 4} {
		if got := climbTaskOf(ctx, t, s, seq).DependsOn; !reflect.DeepEqual(got, []int64{2}) {
			t.Errorf("descendant %d DependsOn = %v, want [2], the depends_on of task 1", seq, got)
		}
	}
}

// TestSplitKeepsDependsOnAcceptsFilesOutsideParent checks that a split naming a file the task did not own is accepted,
// and that the task's file it does not name, store.go, is simply not taken: the descendants hold index.go and extra.go.
func TestSplitKeepsDependsOnAcceptsFilesOutsideParent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	splitSeed(t, s, "")
	split := splitDescendants()
	split[0].Files = []string{"index.go"}
	split[1].Files = []string{"extra.go"}
	action := splitAction(t, s, split)
	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}
	if state, refusal := ladderApproachState(t, s, action); state != actionTaken || refusal != "" {
		t.Errorf("action state = %q refusal %q, want taken", state, refusal)
	}
	if got := climbTaskOf(ctx, t, s, 3).Files; !reflect.DeepEqual(got, []string{"extra.go"}) {
		t.Errorf("descendant 3 Files = %v, want [extra.go], a file task 1 did not own", got)
	}
}

// A split replaces the same prerequisite independently in the plan and in
// a live orchestrator wait. A completed wait is part of the build's history.
func TestSplitRewiresOnlyActiveWaits(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	splitSeed(t, s, "")
	for _, dep := range []struct {
		seq                  int64
		depends, held, after string
	}{
		{2, "1,4", "waiting", "4,1,4"},
		{3, "", "waiting", "1"},
		{4, "", "", "1"},
		{5, "1", "waiting", "4"},
	} {
		if _, err := s.fixtureExec(ctx, `INSERT INTO epic_tasks
			(epic, seq, turn, title, deliverable, status, depends_on, held, after_tasks, stage, attempt,
			 rerun, base, revision, failure, decisions, decided)
			VALUES ($1, $2, 1, 'Consumer', 'consume', 'open', $3, $4, $5, 'implement', 1,
			 2, 'base', 'work', 'prior failure', 2, 'prior decision')`,
			climbEpic, dep.seq, dep.depends, dep.held, dep.after); err != nil {
			t.Fatal(err)
		}
	}
	before := splitTasksOf(ctx, t, s)
	parts := splitDescendants()
	parts[1].Claims = nil
	actions := storeActions(t, s, climbEpic,
		EpicActionInput{Kind: ActionSplit, Task: 1, Split: splitDescendants(), Reason: splitReason},
		EpicActionInput{Kind: ActionSplit, Task: 6, Split: parts, Reason: splitReason},
	)
	for _, action := range actions {
		if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
			t.Fatal(err)
		}
	}
	restarted := reopenOrdinary(t, s)
	for _, want := range []struct {
		seq     int64
		depends []int64
		after   string
	}{
		{2, []int64{8, 9, 7, 4}, "4,8,9,7"},
		{3, nil, "8,9,7"},
		{4, nil, "1"},
		{5, []int64{8, 9, 7}, "4"},
	} {
		got := climbTaskOf(ctx, t, restarted, want.seq)
		expected := before[want.seq-1].Build
		expected.After = want.after
		if got.Build != expected || !reflect.DeepEqual(got.DependsOn, want.depends) {
			t.Errorf("T%d depends on %v and build %+v, want %v and %+v", want.seq,
				got.DependsOn, got.Build, want.depends, expected)
		}
	}
}
