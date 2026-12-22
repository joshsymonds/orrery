package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestIntegrationGroupPerTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	addPendingTrigger(t, s)
	for turn := int64(1); turn <= 2; turn++ {
		if turn == 2 {
			if err := s.fixtureQueries().InsertEpicTrigger(ctx, sqlcgen.InsertEpicTriggerParams{
				Epic: claimEpic, ID: "t3", Cause: "more", State: "pending", Created: epicCreated().Unix(),
			}); err != nil {
				t.Fatal(err)
			}
		}
		delta := time.Duration(turn-1) * time.Minute
		if _, err := s.ClaimTurn(ctx, claimEpic, claimedAt().Add(delta)); err != nil {
			t.Fatal(err)
		}
		plan := plannedTurn()
		plan.Questions = nil
		plan.Tasks[0].IntegrationGroup, plan.Tasks[1].IntegrationGroup = 17, 17
		plan.Tasks[1].DependsOn = []string{plan.Tasks[0].Title}
		if err := s.CompleteTurn(
			ctx,
			claimEpic,
			turn,
			plan,
			completedAt().Add(delta),
		); !errors.Is(
			err,
			ErrBadDependency,
		) {
			t.Fatalf("accepted circular wait: %v", err)
		}
		plan.Tasks[1].DependsOn = nil
		if err := s.CompleteTurn(ctx, claimEpic, turn, plan, completedAt().Add(delta)); err != nil {
			t.Fatal(err)
		}
	}
	s = reopenOrdinary(t, s)
	e, err := s.Epic(ctx, claimEpic)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Tasks) != 4 {
		t.Fatalf("got %d tasks", len(e.Tasks))
	}
	for i, task := range e.Tasks {
		if task.IntegrationGroup != int64(2*(i/2)+1) || len(task.DependsOn) != 0 {
			t.Fatalf("T%d: group=%d deps=%v", task.Seq, task.IntegrationGroup, task.DependsOn)
		}
	}
}

func TestIntegrationGroupSplitAndRevise(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	if _, err := s.fixtureExec(ctx, `UPDATE epic_tasks SET depends_on=$1 WHERE epic=$2 AND seq IN (1,4)`,
		`{"integration_group":1,"requires":[]}`, climbEpic); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fixtureExec(ctx, `UPDATE epic_tasks SET depends_on=$1 WHERE epic=$2 AND seq IN (2,3)`,
		`{"integration_group":2,"requires":[1]}`, climbEpic); err != nil {
		t.Fatal(err)
	}
	tasks := splitTasksOf(ctx, t, s)
	if err := CheckDependencyActions(tasks, []EpicActionInput{dependencyRevision(4, []int64{2})}); err == nil {
		t.Fatal("group cycle accepted")
	}
	split := selectiveSplit()
	split.Dependents = split.Dependents[1:]
	storeActions(t, s, climbEpic, dependencyRevision(2, []int64{4}), split)
	s = reopenOrdinary(t, s)
	for _, action := range pendingActionsOf(t, s, climbEpic) {
		if stop, err := s.CarryOutAction(ctx, action, closeAt()); err != nil || len(stop) != 0 {
			t.Fatalf("stopped %v, error %v", stop, err)
		}
	}
	s = reopenOrdinary(t, s)
	tasks = splitTasksOf(ctx, t, s)
	if len(tasks) != 7 || !slices.Equal(tasks[1].DependsOn, []int64{4}) ||
		!slices.Equal(tasks[2].DependsOn, []int64{7}) {
		t.Fatal("lost revised or re-routed dependencies")
	}
	for i, want := range []int64{1, 2, 2, 1, 0, 1, 1} {
		if tasks[i].IntegrationGroup != want {
			t.Errorf("T%d lost group %d", i+1, want)
		}
	}
}
