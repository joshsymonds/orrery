package store

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func dependencyStore(t *testing.T) *Store {
	t.Helper()
	s := openEpicStore(t)
	splitSeed(t, s, "")
	_, err := s.fixtureExec(t.Context(), `INSERT INTO epic_tasks
		(epic,seq,turn,title,deliverable,status,depends_on,held,after_tasks)
		VALUES ($1,2,1,'UI','UI','open','4,1','',''),
		($1,3,1,'CLI','CLI','open','1','',''),
		($1,4,1,'Types','Types','open','','',''),
		($1,5,1,'Other','Other','open','1','waiting','1,4')`, climbEpic)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func dependencyRevision(task int64, deps []int64) EpicActionInput {
	return EpicActionInput{Kind: ActionReviseDependencies, Task: task, DependsOn: deps,
		Reason: "only the interface is required"}
}

func selectiveSplit() EpicActionInput {
	return EpicActionInput{Kind: ActionSplit, Task: 1, Split: splitDescendants(), Reason: splitReason,
		Dependents: []SplitDependent{{Task: 2, Children: []int64{1}}, {Task: 3, Children: []int64{2}}}}
}

func TestDependencyActionsSurviveRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	storeActions(t, s, climbEpic, selectiveSplit())
	s = reopenOrdinary(t, s)
	action := pendingActionsOf(t, s, climbEpic)[0]
	if !reflect.DeepEqual(action.Dependents, selectiveSplit().Dependents) {
		t.Fatalf("pending %+v", action)
	}
	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatal(err)
	}
	s = reopenOrdinary(t, s)
	tasks := splitTasksOf(ctx, t, s)
	if len(tasks) != 7 || tasks[0].Status != TaskSplit || len(tasks[0].Requirements) != 0 ||
		!slices.Equal(tasks[5].Requirements, []string{"R1"}) || !slices.Equal(tasks[6].Requirements, []string{"R2"}) ||
		!slices.Equal(tasks[1].DependsOn, []int64{4, 6}) || !slices.Equal(tasks[2].DependsOn, []int64{7}) ||
		!slices.Equal(tasks[4].DependsOn, []int64{6, 7}) || tasks[4].Build.After != "6,7,4" {
		t.Fatalf("bad split: %+v", tasks)
	}
	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatal(err)
	}
	if after := splitTasksOf(ctx, t, s); !reflect.DeepEqual(after, tasks) {
		t.Fatal("replay changed split")
	}
}

func TestDependencyRevisionHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	before := splitTasksOf(ctx, t, s)
	storeActions(t, s, climbEpic, dependencyRevision(2, []int64{}), dependencyRevision(3, []int64{4}))
	s = reopenOrdinary(t, s)
	actions := pendingActionsOf(t, s, climbEpic)
	if len(actions) != 2 || actions[0].DependsOn == nil || len(actions[0].DependsOn) != 0 {
		t.Fatalf("pending %+v", actions)
	}
	for _, a := range actions {
		if stop, err := s.CarryOutAction(ctx, a, closeAt()); err != nil || len(stop) != 0 {
			t.Fatalf("stop %v error %v", stop, err)
		}
	}
	s = reopenOrdinary(t, s)
	before[1].DependsOn = nil
	before[2].DependsOn = []int64{4}
	if after := splitTasksOf(ctx, t, s); !reflect.DeepEqual(before, after) {
		t.Fatalf("unexpected revision: %+v", after)
	}
	history, err := s.EpicPlannerActions(ctx, climbEpic)
	if err != nil || !reflect.DeepEqual(history, actions) {
		t.Fatalf("history %+v: %v", history, err)
	}
	text := decisionNamed(t, s, climbEpic, actionDecisionID(actions[0])).Text
	if !strings.Contains(text, actions[0].Reason) || !strings.Contains(text, "[4 1]") || !strings.Contains(text, "[]") {
		t.Error(text)
	}
}

func TestDependencyStaleAction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, change string
		action       EpicActionInput
	}{
		{"edges", "depends_on='4'", dependencyRevision(2, []int64{})},
		{"writer", "stage='implement',attempt=1", dependencyRevision(2, []int64{4})},
		{"cycle", "depends_on='3'", dependencyRevision(3, []int64{2})},
		{"split writer", "stage='implement',attempt=1", selectiveSplit()},
		{"split edge", "depends_on='4'", selectiveSplit()},
		{"split unrelated edge", "depends_on='1'", selectiveSplit()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := dependencyStore(t)
			a := storeActions(t, s, climbEpic, tc.action)[0]
			stmt := "UPDATE epic_tasks SET " + tc.change + " WHERE epic=$1 AND seq=2"
			if _, err := s.fixtureExec(ctx, stmt, climbEpic); err != nil {
				t.Fatal(err)
			}
			before := splitTasksOf(ctx, t, s)
			if stop, err := s.CarryOutAction(ctx, a, closeAt()); err != nil || len(stop) != 0 {
				t.Fatalf("%v %v", stop, err)
			}
			if state, why := ladderApproachState(t, s, a); state != actionRefused || why == "" {
				t.Fatalf("state %q refusal %q", state, why)
			}
			if !reflect.DeepEqual(before, splitTasksOf(ctx, t, s)) {
				t.Fatal("stale action modified tasks")
			}
		})
	}
}

func TestDependencyTurnIsAtomic(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	addPendingTrigger(t, s)
	turn, err := s.ClaimTurn(ctx, claimEpic, claimedAt())
	if err != nil {
		t.Fatal(err)
	}
	for _, actions := range [][]EpicActionInput{
		{dependencyRevision(1, []int64{})},
		{dependencyRevision(1, nil)},
		{selectiveSplit()},
	} {
		plan := PlannerTurnResult{Outcome: "work", Tasks: []EpicTaskInput{dependsOnTask("New task")}, Actions: actions}
		if err = s.CompleteTurn(ctx, claimEpic, turn.Seq, plan, completedAt()); !errors.Is(err, ErrBadDependency) {
			t.Fatalf("CompleteTurn: %v", err)
		}
		if len(pendingActionsOf(t, s, claimEpic)) != 0 || len(closeRow(t, s, claimEpic).Tasks) != 0 {
			t.Fatal("invalid graph committed partial turn")
		}
	}
}

func TestDependencyActionBatch(t *testing.T) {
	t.Parallel()
	tasks := []ChangeTask{
		{Seq: 1, Status: taskOpen}, {Seq: 2, Status: taskOpen, DependsOn: []int64{1}}, {Seq: 3, Status: taskOpen},
	}
	for _, actions := range [][]EpicActionInput{
		{dependencyRevision(1, []int64{3}), dependencyRevision(3, []int64{2})},
		{dependencyRevision(1, []int64{3}), dependencyRevision(1, []int64{})},
		{dependencyRevision(1, []int64{3}), {Kind: ActionFailTask, Task: 3}},
		{dependencyRevision(1, []int64{3}), {Kind: ActionSplit, Task: 3}},
		{dependencyRevision(2, []int64{}), {Kind: ActionSendBack, Task: 2}},
	} {
		if err := CheckDependencyActions(tasks, actions); err == nil {
			t.Errorf("accepted conflicting actions: %+v", actions)
		}
	}
	if len(tasks[0].DependsOn) != 0 || len(tasks[1].DependsOn) != 1 {
		t.Fatal("validation changed the planner snapshot")
	}
}

func TestDependencyWaitIndependence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	actions := storeActions(t, s, climbEpic, waitInput("owner decision", nil, DefaultWaitCheck, DefaultWaitMax),
		dependencyRevision(2, []int64{}))
	for _, a := range actions {
		if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
			t.Fatal(err)
		}
	}
	if wait, found, err := s.StandingWait(ctx, climbEpic); err != nil || !found || wait.For != "owner decision" {
		t.Fatalf("lost standing wait: %+v %v", wait, err)
	}
}

func TestDependencyMappedWait(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	a := selectiveSplit()
	a.Dependents = append(a.Dependents, SplitDependent{Task: 5, Children: []int64{2}})
	pending := storeActions(t, s, climbEpic, a)[0]
	if _, err := s.CarryOutAction(ctx, pending, closeAt()); err != nil {
		t.Fatal(err)
	}
	got := climbTaskOf(ctx, t, s, 5)
	if !slices.Equal(got.DependsOn, []int64{7}) || got.Build.After != "6,7,4" || got.Build.Held != "waiting" {
		t.Errorf("selected edge leaked into active wait: %+v", got)
	}
}

func TestDependencyActionRejectsMixedFields(t *testing.T) {
	t.Parallel()
	tasks := []ChangeTask{{Seq: 1, Status: taskOpen}}
	for _, a := range []EpicActionInput{
		{Kind: ActionReviseDependencies, Task: 1, DependsOn: []int64{}, Dependents: []SplitDependent{{Task: 99}}},
		{Kind: ActionRetryTask, Task: 1, DependsOn: []int64{}},
		{Kind: ActionReviseDependencies, Task: 1, DependsOn: []int64{}, Split: splitDescendants()},
	} {
		if err := CheckDependencyActions(tasks, []EpicActionInput{a}); err == nil {
			t.Errorf("accepted %s with unrelated graph fields", a.Kind)
		}
	}
}

func TestDependencyStaleTurn(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	queued := storeActions(t, s, climbEpic, dependencyRevision(2, []int64{}))[0]
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_turns (epic,seq,state,seen,started)
		VALUES ($1,2,'running',0,1)`, climbEpic); err != nil {
		t.Fatal(err)
	}
	before := splitTasksOf(ctx, t, s)
	if _, err := s.CarryOutAction(ctx, queued, closeAt()); err != nil {
		t.Fatal(err)
	}
	if state, why := ladderApproachState(t, s, queued); state != actionRefused || !strings.Contains(why, "newer") {
		t.Fatalf("%s: %s", state, why)
	}
	if !reflect.DeepEqual(before, splitTasksOf(ctx, t, s)) {
		t.Fatal("stale action replaced newer plan")
	}
}

func TestDependencyActionAlreadyAdmitted(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	a := storeActions(t, s, climbEpic, dependencyRevision(4, []int64{1}))[0]
	if id, err := s.StartHostCall(ctx, HostCall{Epic: climbEpic, Call: "run build"}, closeAt()); err != nil || id == 0 {
		t.Fatal(err)
	}
	if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
		t.Fatal(err)
	}
	if state, why := ladderApproachState(t, s, a); state != actionRefused || why == "" {
		t.Fatalf("state %q refusal %q", state, why)
	}
	if got := climbTaskOf(ctx, t, s, 4).DependsOn; len(got) != 0 {
		t.Fatalf("admitted build moved under %v", got)
	}
}

func TestDependencyActionDuringOtherBuild(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	a := storeActions(t, s, climbEpic, dependencyRevision(3, []int64{4}))[0]
	if id, err := s.StartHostCall(ctx, HostCall{Epic: climbEpic, Call: "run build"}, closeAt()); err != nil || id == 0 {
		t.Fatal(err)
	}
	if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
		t.Fatal(err)
	}
	if got := climbTaskOf(ctx, t, s, 3).DependsOn; !slices.Equal(got, []int64{4}) {
		t.Fatalf("blocked consumer still waits on %v", got)
	}
}

func TestDependencySplitDoesNotDisplaceNewTry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := dependencyStore(t)
	a := storeActions(t, s, climbEpic, selectiveSplit())[0]
	const move = "UPDATE epic_tasks SET attempt=attempt+1,step='next' WHERE epic=$1 AND seq=1"
	if _, err := s.fixtureExec(ctx, move, climbEpic); err != nil {
		t.Fatal(err)
	}
	before := splitTasksOf(ctx, t, s)
	if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, splitTasksOf(ctx, t, s)) {
		t.Fatal("stale split displaced another try")
	}
}

func TestDependencyEditPreservesUnrelatedPark(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	storeActions(t, s, climbEpic, dependencyRevision(2, []int64{4}))
	action := pendingActionsOf(t, s, climbEpic)[0]
	const reason = "base checkout failed"
	if err := s.ParkEpic(ctx, climbEpic, ParkClassNode, reason, closeAt()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
		t.Fatal(err)
	}
	row, err := s.Epic(ctx, climbEpic)
	if err != nil || row.Parked != reason || actionParkOf(t, s, action) != 0 {
		t.Fatalf("dependency edit consumed unrelated park: %q, %v", row.Parked, err)
	}
}

func TestDependencyReviewStaleSibling(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	if _, err := s.fixtureExec(
		ctx,
		"UPDATE epic_tasks SET stage='implement', attempt=1 WHERE epic=$1 AND seq=3",
		climbEpic,
	); err != nil {
		t.Fatal(err)
	}
	actions := storeActions(t, s, climbEpic, dependencyRevision(3, []int64{}), dependencyRevision(2, []int64{4}))
	for _, a := range actions {
		if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
			t.Fatal(err)
		}
	}
	if state, _ := ladderApproachState(t, s, actions[0]); state != actionRefused {
		t.Fatalf("stale %s", state)
	}
	if got := climbTaskOf(ctx, t, s, 2).DependsOn; !slices.Equal(got, []int64{4}) {
		t.Fatalf("lost sibling: %v", got)
	}
}

func TestDependencyReviewReopened(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	if _, err := s.fixtureExec(
		ctx,
		"UPDATE epic_tasks SET stage='implement', attempt=1, generation=1 WHERE epic=$1 AND seq=3",
		climbEpic,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_task_rungs
		(epic, task, generation, rung, kind, moved_by, cause, gate, assertion, step, created)
		VALUES ($1, 3, 1, 1, 'attempt', '', 'sent back', '', '', '', $2)`, climbEpic, closeAt().Unix()); err != nil {
		t.Fatal(err)
	}
	a := storeActions(t, s, climbEpic, dependencyRevision(3, []int64{4}))[0]
	if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
		t.Fatal(err)
	}
	if got := climbTaskOf(ctx, t, s, 3).DependsOn; !slices.Equal(got, []int64{4}) {
		t.Fatalf("reopened %v", got)
	}
}

func TestDependencyReviewSplitOrdering(t *testing.T) {
	t.Parallel()
	tasks := []ChangeTask{
		{Seq: 1, Status: taskOpen},
		{Seq: 2, Status: taskOpen, DependsOn: []int64{1}},
		{Seq: 3, Status: taskOpen},
	}
	split := EpicActionInput{Kind: ActionSplit, Task: 1}
	edit := dependencyRevision(2, []int64{3})
	if err := CheckDependencyActions(tasks, []EpicActionInput{split, edit}); err == nil {
		t.Fatal("accepted guaranteed stale revision")
	}
	if err := CheckDependencyActions(tasks, []EpicActionInput{edit, split}); err != nil {
		t.Fatal(err)
	}
}

func TestDependencyReviewDoneButNotIntegrated(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	if _, err := s.fixtureExec(
		ctx,
		"UPDATE epic_tasks SET status='done' WHERE epic=$1 AND seq=1",
		climbEpic,
	); err != nil {
		t.Fatal(err)
	}
	a := storeActions(t, s, climbEpic, dependencyRevision(3, []int64{4}))[0]
	if id, err := s.StartHostCall(ctx, HostCall{Epic: climbEpic, Call: "run build"}, closeAt()); err != nil || id == 0 {
		t.Fatal(err)
	}
	if _, err := s.CarryOutAction(ctx, a, closeAt()); err != nil {
		t.Fatal(err)
	}
	if got := climbTaskOf(ctx, t, s, 3).DependsOn; !slices.Equal(got, []int64{4}) {
		t.Fatalf("blocked %v", got)
	}
}

func TestDependencyReviewChangedPrerequisite(t *testing.T) {
	t.Parallel()
	s := dependencyStore(t)
	ctx := t.Context()
	if _, err := s.fixtureExec(
		ctx,
		"UPDATE epic_tasks SET status='gap' WHERE epic=$1 AND seq=4",
		climbEpic,
	); err != nil {
		t.Fatal(err)
	}
	actions := storeActions(t, s, climbEpic, dependencyRevision(3, []int64{4}), dependencyRevision(2, []int64{1}))
	for _, action := range actions {
		if _, err := s.CarryOutAction(ctx, action, closeAt()); err != nil {
			t.Fatal(err)
		}
	}
	if state, _ := ladderApproachState(t, s, actions[0]); state != actionRefused {
		t.Fatalf("stale prerequisite: %s", state)
	}
	if got := climbTaskOf(ctx, t, s, 2).DependsOn; !slices.Equal(got, []int64{1}) {
		t.Fatalf("lost sibling: %v", got)
	}
}
