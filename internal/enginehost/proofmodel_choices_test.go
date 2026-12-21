package enginehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func TestSelectionSharedExplanation(t *testing.T) {
	t.Parallel()
	js := []proof.Judgment{selectionRequest("a"), selectionRequest("b"), selectionRequest("c")}
	js[0].Exclusion, js[2].Exclusion = "excluded", "excluded"
	schema, err := proofSchema("choices", js[0].Request)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"status":"done","choices":[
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
        {"index":2,"also":[3],"action":"run","reason":"second","uncertainties":[]}]}`)
	var answer proofAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	got := answer.selections(js)
	if got[0] == nil || got[1] != nil || got[2] == nil || got[3] != nil {
		t.Fatalf("conflicting or missing choice: %v", got)
	}
}

func TestSelectionOfferAndRowReferences(t *testing.T) {
	t.Parallel()
	const run = `{"status":"done","action":"run","reason":"fresh","basis":"","separateSample":true,"uncertainties":[]}`
	j := selectionRequest("a")
	schema, err := judgmentSchema("action observation basis "+sampleField, j)
	if err != nil || validateReturn(schema, []byte(run)) != nil {
		t.Errorf("run without observation: %s, %v", schema, err)
	}
	for _, action := range []string{"reuse", "inapplicable", "invented"} {
		if validateReturn(schema, []byte(strings.Replace(run, `"run"`, `"`+action+`","observation":"o"`, 1))) == nil {
			t.Errorf("offered %s without evidence", action)
		}
	}
	obs := &proof.Record{Id: "o", Payload: &v1.ProofRecord_Observation_{Observation: new(v1.ProofRecord_Observation)}}
	j.Citations = []*proof.Record{obs}
	answer := proofAnswer{Choices: []indexedChoice{{
		Index: 1, Also: []int{2}, Action: "reuse", Reason: "same", Basis: "same tree", Observation: "o",
		SeparateSample: new(false), Uncertainties: []string{},
	}}}
	got := answer.selections([]proof.Judgment{j, selectionRequest("b")})
	if got[0] == nil || got[1] != nil {
		t.Errorf("reuse must be offered for each index: %v", got)
	}
}

func TestSelectionFreshRunCannotReuseAnEchoedObservation(t *testing.T) {
	t.Parallel()
	answer := proofAnswer{Choices: []indexedChoice{{
		Index: 1, Action: "run", Reason: "need new measurement", Observation: "old",
		SeparateSample: new(true), Uncertainties: []string{"check new inputs"},
	}}}
	rows := answer.selections([]proof.Judgment{selectionRequest("a")})
	d := rows[0].GetDecision().GetSelection().GetDispositions()
	if len(d) != 1 || d[0].Action != "run" || len(d[0].GetCoverage().GetMembers()) != 0 ||
		!d[0].GetSeparateSample() || !slices.Equal(d[0].Uncertainties, answer.Choices[0].Uncertainties) {
		t.Fatalf("expected a fresh measurement with its own doubts and no reuse, got %v", d)
	}
}
