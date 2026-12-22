package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestAssignmentVerification(t *testing.T) {
	t.Parallel()
	turn := store.EpicTurn{Seq: 1, State: turnSucceeded, Outcome: "assigned"}
	gates := func() []kinds.DoneGate { return []kinds.DoneGate{{Name: "required", Always: true}, {Name: "selected"}} }
	scope := kinds.VerifyScope{Tests: []string{"R1"}, TakeMain: true}
	got, err := plannedVerification(t.Context(), nil, store.ChangeRow{Turns: []store.EpicTurn{turn}}, "", gates, scope)
	if err != nil || got.Turn != 1 || got.Step != "Director assignment" || got.Unplanned != "" ||
		len(got.Gates) != 2 || !got.Gates[0].Run || !got.Gates[1].Run || got.Deferred != kinds.DeferredToRelease {
		t.Fatalf("assignment did not preserve verification: %+v %v", got, err)
	}
	turn.Outcome = store.PlanOutcomeComplete
	got, err = plannedVerification(t.Context(), nil, store.ChangeRow{Turns: []store.EpicTurn{turn}}, "", gates, scope)
	if err != nil || got.Unplanned == "" {
		t.Errorf("missing planner step accepted: %+v %v", got, err)
	}
}
