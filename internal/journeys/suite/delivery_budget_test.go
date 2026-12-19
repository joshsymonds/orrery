package suite

import (
	"bytes"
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
	c := released.Counts{Published: 1, Checked: 2, Discover: 63, Run: 11, Gates: 1}
	if !expectedProofWork(c) {
		t.Fatal("lost planned work")
	}
	for _, n := range []*int{&c.Published, &c.Checked, &c.Discover, &c.Run, &c.Gates} {
		*n++
		if expectedProofWork(c) {
			t.Fatal("extra proof work")
		}
		*n--
	}
}

func TestDeliveryRejectsSubstitutedVerifierPrompts(t *testing.T) {
	t.Parallel()
	ordinary := journeys.Event{Kind: journeys.Prompt, Phase: "start", Source: "peer", Role: "verifier"}
	joint := ordinary
	joint.Data = []byte("instructions\nReview expectation \"expectation-id\"\n")
	for _, tc := range []struct {
		first, second journeys.Event
		want          bool
	}{
		{ordinary, joint, true},
		{ordinary, ordinary, false},
		{joint, joint, false},
	} {
		remaining := map[string]int{"prompt/verifier": 2, "joint/verifier": 1}
		if withinDeliveryBudget([]journeys.Event{tc.first, tc.second}, remaining) != tc.want {
			t.Errorf("wrong verdict for %q and %q", tc.first.Data, tc.second.Data)
		}
	}
}

// These are regression expectations for this specific request. They never
// constrain what an actual planner or a recovering delivery can do.
func deliveryBudget() map[string]int {
	work := map[string]int{
		"joint/verifier":            9,
		"director/orrery":           8,
		"director/tee":              1,
		"implementer/git":           7,
		"implementer/tee":           2,
		"judge/orrery":              1,
		"judge/cat":                 4,
		"judge/git":                 1,
		"planner/orrery":            4,
		"verifier/git":              17,
		"verifier/orrery":           99,
		"gatherer/evidence_capture": 3,
		"gatherer/evidence_attach":  1,
		"director/combined":         1,
		"director/released":         1,
		"director/fulfilled":        1,
		"director/stale-wake":       6,
		"director/accepted-notice":  1,
	}
	// The four gatherers supply their own purpose. They and the integration
	// verification choice keep their generic judges. The proof caller checks
	// the 21 verifier responses itself. Nine answer both questions for one capture.
	for role, n := range map[string]int{
		"closure": 3, "director": 1, "epic-report": 1, "epic-summary": 1, "headline": 1,
		"implementer": 1, "judge": 5, "planner": 6, "step-judge": 5, "title": 1, "verifier": 21,
	} {
		work["start/"+role], work["prompt/"+role] = n, n
	}
	work["prompt/director"] = 11
	for _, review := range []string{"floor", "conformance", "integration", "release", "security"} {
		role := "orrery-reviewer-" + review
		work["start/"+role], work["prompt/"+role], work[role+"/git"] = 1, 1, 5
	}
	return work
}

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
			if e.Role == "verifier" && bytes.Contains(e.Data, []byte("\nReview expectation ")) {
				remaining["joint/verifier"]--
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

// deliveryRuns is the ordinary greeting's physical proof executions.
const deliveryRuns = 11

// The 11 proof executions are observed on the executor that launched them.
// Reusing the launch recipe saves 11 discoveries and joint assessment saves nine on each side of the verdict.
func expectedProofWork(c released.Counts) bool {
	return c == (released.Counts{Published: 1, Checked: 2, Discover: 63, Run: deliveryRuns, Gates: 1})
}
