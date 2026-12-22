package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestSteplessTurnSelectsNoVerification: a succeeded turn with no step is no assignment, whatever its outcome says.
func TestSteplessTurnSelectsNoVerification(t *testing.T) {
	t.Parallel()
	gates := func() []kinds.DoneGate { return []kinds.DoneGate{{Name: "required", Always: true}} }
	for _, outcome := range []string{"assigned", store.PlanOutcomeComplete} {
		for name, result := range map[string]string{"new run": "", "started run": `{"verification":{"turn":1}}`} {
			epic := store.ChangeRow{
				Tasks: []store.ChangeTask{{Seq: 1, Turn: 1}},
				Turns: []store.EpicTurn{{Seq: 1, State: turnSucceeded, Outcome: outcome}},
			}
			got, err := plannedVerification(t.Context(), turnSteps{}, epic, result, gates, kinds.VerifyScope{})
			if err != nil || got.Unplanned == "" || got.Assignment {
				t.Errorf("%s, %s: a missing planner step was trusted: %+v %v", outcome, name, got, err)
			}
		}
	}
}
