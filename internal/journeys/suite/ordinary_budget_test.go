package suite

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

func TestOrdinaryWork(t *testing.T) {
	t.Parallel()
	data, _ := json.Marshal(released.Counts{Published: 1, Checked: 2, Discover: 24, Run: 4, Gates: 1})
	event := journeys.Event{Name: "publication", Source: "observer", Kind: journeys.Proof, Outcome: "ok", Data: data}
	if !ordinaryProofWork([]journeys.Event{event}) || ordinaryProofWork([]journeys.Event{event, event}) {
		t.Fatal("expected one publication")
	}
	for _, changed := range []released.Counts{
		{Published: 1, Checked: 1, Discover: 24, Run: 4, Gates: 1},
		{Published: 1, Checked: 2, Discover: 25, Run: 4, Gates: 1},
		{Published: 1, Checked: 2, Discover: 24, Run: 5, Gates: 1},
		{Published: 1, Checked: 2, Discover: 24, Run: 4, Gates: 2},
	} {
		event.Data, _ = json.Marshal(changed)
		if ordinaryProofWork([]journeys.Event{event}) {
			t.Error("accepted", changed)
		}
	}
}

// Counts are actual process and command starts, including tools called
// during an assignment. Every additional unit needs its own explanation.
func ordinaryBudget() map[string]int {
	return map[string]int{
		"start/director": 1, "prompt/director": 2,
		"start/planner": 1, "prompt/planner": 1,
		"start/implementer": 1, "prompt/implementer": 1,
		"start/verifier": 1, "prompt/verifier": 1,
		"director/combined": 1, "director/orrery": 28, "director/tee": 1,
		"implementer/git": 8, "implementer/tee": 2,
		"verifier/git": 6, "verifier/orrery": 17,
	}
}

func ordinaryProofWork(events []journeys.Event) bool {
	var seen bool
	for _, e := range events {
		if e.Kind != journeys.Proof || e.Name != "publication" {
			continue
		}
		var got released.Counts
		if seen || e.Source != "observer" || e.Outcome != "ok" || json.Unmarshal(e.Data, &got) != nil ||
			got != (released.Counts{Published: 1, Checked: 2, Discover: 24, Run: 4, Gates: 1}) {
			return false
		}
		seen = true
	}
	return seen
}
