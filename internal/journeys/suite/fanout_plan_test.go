package suite

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestFanoutPlanSelectsVerificationOnce(t *testing.T) {
	t.Parallel()
	w := &fanoutWork{d: newDelivery()}
	raw, err := w.plan(&turn{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Outcome != "complete" || len(plan.Tasks) != 3 || plan.Tasks[0].Kind != store.TaskKindDesign ||
		!slices.Equal(plan.Tasks[0].Requirements, []string{workflow.Requirement}) {
		t.Fatalf("want one complete plan with a shared interface: %+v", plan)
	}
	for i, task := range plan.Tasks {
		if task.Writer != workflow.Writer || task.Gate != workflow.Gate || task.Evidence.Judge != "verifier" ||
			!slices.Contains(task.Files, fanoutPath) || !slices.Equal(task.Evidence.Capture, fanoutArgv(fanoutTests()[i])) {
			t.Errorf("T%d: wrong assignment: %+v", i+1, task)
		}
		if i > 0 && !slices.Equal(task.DependsOn, []string{plan.Tasks[0].Title}) {
			t.Errorf("T%d depends on %v", i+1, task.DependsOn)
		}
	}
	var result struct {
		Verification string `json:"verification"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	reqs := []store.ChangeRequirement{{ID: workflow.Requirement, Item: plan.Tasks[0].Evidence}}
	if why := kinds.PlannedSelectionRefusals(result.Verification, []string{workflow.Gate}, reqs); len(why) != 0 {
		t.Errorf("verification refused: %v", why)
	}
	tr := &turn{}
	tr.Prompt = "## Unclaimed requirements\nNone.\n- T1 [done] interface\n- T2 [done] formal\n- T3 [done] brief"
	if _, err := w.plan(tr); err == nil {
		t.Error("complete plan took another planner turn to close")
	}
}
