package suite

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

const ordinaryVerifier = "verifier"

// TestOrdinaryPlanSelectsItsVerification: the ordinary plan is workflow.Planner's complete return with its one task's
// evidence judged by the verifier, and a selection the integrate run records as written for the Journey's epic, whose
// Done gate is check and whose R1 names TestGreeting.
func TestOrdinaryPlanSelectsItsVerification(t *testing.T) {
	t.Parallel()
	raw, err := workflow.Planner()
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
