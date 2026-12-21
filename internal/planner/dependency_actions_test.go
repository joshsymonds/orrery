package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestPlannerDependencyActions(t *testing.T) {
	t.Parallel()
	epic := store.ChangeRow{
		Requirements: []store.ChangeRequirement{{ID: "R1"}, {ID: "R2"}},
		Tasks: []store.ChangeTask{
			{Seq: 1, Status: taskOpen, Requirements: []string{"R1", "R2"}},
			{Seq: 2, Status: taskOpen, DependsOn: []int64{1}},
			{Seq: 3, Status: taskOpen, DependsOn: []int64{2}},
			{Seq: 4, Status: store.TaskSplit},
			{Seq: 5, Status: taskOpen, DependsOn: []int64{1}, Build: store.TaskBuild{Stage: "implement"}},
			{Seq: 6, Status: taskOpen, Build: store.TaskBuild{Held: "waiting", After: "2"}},
			{Seq: 7, Status: taskGap},
			{Seq: 8, Status: taskDone},
		},
	}
	check := returnCheck(t.Context(), epic, store.Review{}, testResolver{}, false, nil)
	const revision = "revise_dependencies"
	for _, args := range []string{`{"task":2,"depends_on":[]}`, `{"task":3,"depends_on":[1,8]}`} {
		if lines := check(t.Context(), actionPlan(revision, args)); len(lines) != 0 {
			t.Errorf("%s refused: %v", args, lines)
		}
	}
	for _, args := range []string{
		`{"task":2}`, `{"task":2,"depends_on":null}`, `{"task":2,"depends_on":[null]}`,
		`{"task":2,"depends_on":"[]"}`, `{"task":2,"depends_on":["T1"]}`, `{"task":2,"depends_on":[1.5]}`,
		`{"task":2,"depends_on":[],"depends_on":[1]}`, `{"task":2,"depends_on":[],"dependents":[]}`,
		`{"task":2,"depends_on":[1,1]}`, `{"task":2,"depends_on":[0]}`, `{"task":2,"depends_on":[9]}`,
		`{"task":2,"depends_on":[2]}`, `{"task":2,"depends_on":[3]}`, `{"task":2,"depends_on":[6]}`,
		`{"task":2,"depends_on":[4]}`, `{"task":2,"depends_on":[7]}`, `{"task":5,"depends_on":[]}`,
		`{"task":0,"depends_on":[]}`, `{"task":4,"depends_on":[]}`, `{"task":8,"depends_on":[]}`,
	} {
		lines := check(t.Context(), actionPlan(revision, args))
		if !strings.Contains(strings.Join(lines, " "), "actions[0]") {
			t.Errorf("%s: %v", args, lines)
		}
	}
	b := splitPart("B", "b")
	b["claims"] = []string{"R2"}
	b["contributes"] = []string{}
	base := splitArgs(t, 1, []map[string]any{splitPart("A", "a"), b})
	with := func(dependents string) string {
		return strings.TrimSuffix(base, "}") + `,"dependents":` + dependents + "}"
	}
	for _, deps := range []string{`[{"task":2,"children":[1]}]`, `[]`} {
		if lines := check(t.Context(), actionPlan(store.ActionSplit, with(deps))); len(lines) != 0 {
			t.Errorf("%s refused: %v", deps, lines)
		}
	}
	for _, deps := range []string{
		`null`, `[null]`, `[{}]`, `[{"task":2}]`, `[{"task":2,"children":[]}]`, `[{"task":2,"children":null}]`,
		`[{"task":2,"children":[1,1]}]`, `[{"task":2,"children":[1]},{"task":2,"children":[2]}]`,
		`[{"task":2,"children":[0]}]`, `[{"task":2,"children":[3]}]`, `[{"task":2,"children":[1],"extra":0}]`,
		`[{"task":2,"children":[1],"children":[2]}]`, `[{"task":2,"Children":[1]}]`,
		`[{"task":3,"children":[1]}]`, `[{"task":5,"children":[1]}]`, `[{"task":9,"children":[1]}]`,
	} {
		lines := check(t.Context(), actionPlan(store.ActionSplit, with(deps)))
		if !strings.Contains(strings.Join(lines, " "), "actions[0]") {
			t.Errorf("%s: %v", deps, lines)
		}
	}
}

func TestDependencyActionRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, args, state string }{
		{"clear", `{"task":2,"depends_on":[]}`, "succeeded"},
		{"stale", `{"task":2,"depends_on":[9]}`, "failed"},
		{"missing", `{"task":2}`, "failed"},
		{"null", `{"task":2,"depends_on":null}`, "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := openRunnerStore(t)
			createRunnerEpic(t, s)
			turn, err := s.ClaimTurn(ctx, runnerEpicID, claimedAt())
			if err != nil {
				t.Fatal(err)
			}
			plan := store.PlannerTurnResult{Outcome: "work", Tasks: []store.EpicTaskInput{
				{Title: "Base"}, {Title: "Client", DependsOn: []string{"Base"}},
			}}
			if err = s.CompleteTurn(ctx, runnerEpicID, turn.Seq, plan, claimedAt()); err != nil {
				t.Fatal(err)
			}
			trigger := store.NodeTrigger{ID: "reassess", Cause: "reassess"}
			if err = s.StartNodes(ctx, runnerEpicID, nil, &trigger, claimedAt()); err != nil {
				t.Fatal(err)
			}
			raw := actionPlan("revise_dependencies", tc.args)
			claimTurnKilledBeforeRecord(t, s, turnStepID(runnerEpicID, 2), string(raw), "done")
			restartedRunner(s, newFakeSteps()).recoverTurns(ctx)
			got := epicOf(t, s)
			if got.Turns[1].State != tc.state {
				t.Fatalf("turn %+v", got.Turns[1])
			}
			pending, err := s.PendingActions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if tc.state == "failed" {
				if len(pending) != 0 || len(got.Tasks[1].DependsOn) != 1 {
					t.Fatal("bad return left a partial plan")
				}
				return
			}
			if len(pending) != 1 || pending[0].DependsOn == nil {
				t.Fatalf("lost explicit []: %+v", pending)
			}
			restartedRunner(s, newFakeSteps()).carryOutActions(ctx)
			if len(epicOf(t, s).Tasks[1].DependsOn) != 0 {
				t.Fatal("dependency survived revision")
			}
		})
	}
}

func TestDependencyGuide(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		`revise_dependencies {"task":3,"depends_on":[6]}`,
		`"dependents":[{"task":2,"children":[1]},{"task":3,"children":[1]}]`,
		"one-based", "after_tasks",
	} {
		assertRoleHasSentence(t, want)
	}
}

func TestDependencyActionRequiredBeforeSettlement(t *testing.T) {
	t.Parallel()
	for _, args := range []string{`{"task":1}`, `{"task":1,"depends_on":null}`} {
		raw := actionPlan("revise_dependencies", args)
		ret, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := checkEncodedPlan(raw, ret, false); len(got) == 0 {
			t.Errorf("would store incomplete action %s", args)
		}
	}
}
