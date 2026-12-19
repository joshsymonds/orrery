package suite

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryVerifier is the role the private ordinary delivery's planner names to judge its task's evidence: the one
// verifier process that also proves the release, so no separate judge process starts.
const ordinaryVerifier = "verifier"

// ordinaryPlan is the planner's one return in the private ordinary delivery: workflow.Planner's single task and
// complete outcome, with the task's evidence judged by ordinaryVerifier and the verification the integrate run of
// that task records, selected in this same return (planner.OrdinarySchema). It runs the Done gate check and leaves
// R1's capture and reproduction to the release's proof on the integrated candidate.
func ordinaryPlan() ([]byte, error) {
	return planWithSkip(false)
}

func planWithSkip(skip bool) ([]byte, error) {
	raw, err := workflow.Planner()
	if err != nil {
		return nil, err
	}
	ret, err := planner.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("parse the workflow plan: %w", err)
	}
	if len(ret.Tasks) != 1 {
		return nil, errors.New("the workflow plan has no single task")
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("read the workflow plan: %w", err)
	}
	task := &ret.Tasks[0]
	task.Evidence.Judge = ordinaryVerifier
	if fields["tasks"], err = json.Marshal([]*planner.Task{task}); err != nil {
		return nil, fmt.Errorf("encode the task: %w", err)
	}
	gates := []any{map[string]any{
		"gate": workflow.Gate, "run": true, "reason": "The task changes Go code the check gate builds and tests.",
	}}
	if skip {
		gates = append(
			gates,
			map[string]any{"gate": "example", "run": false, "reason": "No Go files in this package will change."},
		)
	}
	selection, err := json.Marshal(map[string]any{
		"gates": gates,
		"reproductions": []any{map[string]any{
			"requirement": workflow.Requirement, "run": true,
			"reason": workflow.TestName + " fails at the base, where greeting() returns \"before\".",
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("encode the verification: %w", err)
	}
	if fields["verification"], err = json.Marshal(string(selection)); err != nil {
		return nil, fmt.Errorf("encode the verification string: %w", err)
	}
	return json.Marshal(fields)
}

// TestOrdinaryPlanSelectsItsVerification: the ordinary plan is workflow.Planner's complete return with its one task's
// evidence judged by the verifier, and a selection the integrate run records as written for the Journey's epic, whose
// Done gate is check and whose R1 names TestGreeting.
func TestOrdinaryPlanSelectsItsVerification(t *testing.T) {
	t.Parallel()
	raw, err := ordinaryPlan()
	if err != nil {
		t.Fatal(err)
	}
	ret, err := planner.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if ret.Outcome != "complete" || len(ret.Tasks) != 1 || ret.Tasks[0].Evidence.Judge != ordinaryVerifier ||
		ret.Tasks[0].Writer != workflow.Writer || ret.Tasks[0].Evidence.Kind != evidence.KindTest {
		t.Fatalf("plan %+v, want one complete task whose test evidence the verifier judges", ret)
	}
	var keyed struct {
		Verification string `json:"verification"`
	}
	if err = json.Unmarshal(raw, &keyed); err != nil {
		t.Fatal(err)
	}
	requirements := []store.ChangeRequirement{{ID: workflow.Requirement, Item: ret.Tasks[0].Evidence}}
	if got := kinds.PlannedSelectionRefusals(keyed.Verification, []string{workflow.Gate}, requirements); got != nil {
		t.Errorf("selection %s refused: %q", keyed.Verification, got)
	}
}
