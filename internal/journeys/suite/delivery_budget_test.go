package suite

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// Mutate each dimension independently. Unexpected roles cannot hide behind
// a matching total, and an extra wake costs work even on a reused process.
func TestDeliveryWorkRejectsExtraCalls(t *testing.T) {
	t.Parallel()
	for _, e := range []journeys.Event{
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "step-judge", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "purpose", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "warden", Phase: "start"},
		{Source: "peer", Kind: journeys.Prompt, Name: "turn", Role: "director", Phase: "start"},
		{Source: "peer", Kind: journeys.Process, Name: "model", Role: "verifier", Phase: "start"},
		{Source: "peer", Kind: journeys.Command, Name: "orrery", Role: "verifier", Phase: "start"},
		{Source: "gatherer", Kind: journeys.Proof, Name: "evidence_capture"},
		{Source: "owner", Kind: journeys.Intervention, Name: "ask"},
		{Source: "director", Kind: journeys.Protocol, Name: "stale-wake"},
	} {
		if withinDeliveryBudget([]journeys.Event{e}, map[string]int{}) {
			t.Errorf("missed extra %s %s", e.Role, e.Name)
		}
	}
	if withinDeliveryBudget(nil, map[string]int{"start/verifier": 1}) {
		t.Fatal("missed absent work")
	}
	if !withinDeliveryBudget(nil, map[string]int{}) {
		t.Fatal("empty budget")
	}
	c := released.Counts{Published: 1, Checked: 2, Discover: 20, Run: 4, Gates: 1}
	measured := func() bool {
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return ordinaryProofWork(
			[]journeys.Event{
				{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data},
			},
		)
	}
	if !measured() {
		t.Fatal("lost planned work")
	}
	for _, n := range []*int{&c.Published, &c.Checked, &c.Discover, &c.Run, &c.Gates} {
		*n++
		if measured() {
			t.Fatal("extra proof work")
		}
		*n--
	}
}

func TestDeliveryRejectsSubstitutedVerifierPrompts(t *testing.T) {
	t.Parallel()
	review := journeys.Event{
		Kind:   journeys.Prompt,
		Phase:  "start",
		Source: "peer",
		Role:   "verifier",
		Data:   []byte(ordinaryTestPrompt(t, ordinaryTestBrief, ordinaryObligations()...)),
	}
	for _, prompt := range []string{string(review.Data), "", "Judge execution separately.\nReview expectation \"exp\"\nEvidence null"} {
		got := review
		got.Data = []byte(prompt)
		if withinDeliveryBudget(
			[]journeys.Event{got},
			map[string]int{"prompt/verifier": 1},
		) != (prompt == string(review.Data)) {
			t.Errorf("wrong verdict for %q", prompt)
		}
	}
}

func deliveryBudget() map[string]int { return ordinaryBudget() }

func withinDeliveryBudget(events []journeys.Event, remaining map[string]int) bool {
	for _, e := range events {
		var key string
		switch {
		case e.Kind == journeys.Intervention || e.Kind == journeys.Recovery || e.Kind == journeys.Ruling:
			return false
		case e.Source == "director" || e.Source == "gatherer":
			key = e.Source + "/" + e.Name
		case e.Source != "peer" || e.Phase != "start":
			continue
		case e.Kind == journeys.Process && e.Name == "model":
			key = "start/" + e.Role
		case e.Kind == journeys.Prompt:
			key = "prompt/" + e.Role
			if e.Role == "verifier" {
				if _, err := parseOrdinaryReview(string(e.Data)); err != nil {
					return false
				}
			}
		case e.Kind == journeys.Command:
			key = e.Role + "/" + e.Name
		default:
			continue
		}
		if remaining[key] <= 0 {
			return false
		}
		remaining[key]--
	}
	for _, n := range remaining {
		if n != 0 {
			return false
		}
	}
	return true
}

const deliveryRuns = 4
