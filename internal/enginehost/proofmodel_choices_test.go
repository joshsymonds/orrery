package enginehost

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
)

func TestSelectionSharedExplanation(t *testing.T) {
	t.Parallel()
	js := []proof.Judgment{selectionRequest("a"), selectionRequest("b"), selectionRequest("c")}
	schema, err := proofSchema("choices", js[0].Request)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"status":"done","reason":"scope","choices":[
        {"index":3,"also":[1],"action":"inapplicable","reason":"unchanged reader","observation":"",
        "basis":"shared manifest","separateSample":false,"uncertainties":["check scope"]},
        {"index":2,"action":"run","reason":"new reader","observation":"","basis":"","separateSample":true,"uncertainties":[]}]}`)
	if err = validateReturn(schema, raw); err != nil {
		t.Error(err)
	}
	var answer proofAnswer
	if err = json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	got := answer.selections(js)
	for i, id := range []string{"ob-a", "ob-b", "ob-c"} {
		choices := got[i].GetDecision().GetSelection().GetDispositions()
		if len(choices) != 1 || choices[0].ObligationId != id {
			t.Fatalf("row %d: %v", i, got[i])
		}
		c := choices[0]
		if i == 1 {
			if c.Action != "run" || !c.GetSeparateSample() || len(c.Uncertainties) > 0 {
				t.Fatal(c)
			}
			continue
		}
		if c.Action != "inapplicable" || !slices.Equal(c.Uncertainties, []string{"check scope"}) ||
			c.Reason != "unchanged reader" || c.Coverage.Basis != "shared manifest" {
			t.Fatal(c)
		}
		c.Uncertainties[0] = "mutated"
	}
}

func TestSelectionOverlappingGroups(t *testing.T) {
	t.Parallel()
	js := []proof.Judgment{selectionRequest("a"), selectionRequest("b"), selectionRequest("c"), selectionRequest("d")}
	raw := []byte(`{"choices":[
        {"index":1,"also":[2],"action":"run","reason":"first","uncertainties":[]},
        {"index":2,"also":[3],"action":"reuse","reason":"second","uncertainties":[]}]}`)
	var answer proofAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	got := answer.selections(js)
	if got[0] == nil || got[1] != nil || got[2] == nil || got[3] != nil {
		t.Fatalf("conflicting or missing choice: %v", got)
	}
}
