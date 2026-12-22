package suite

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

func TestOrdinaryWork(t *testing.T) {
	t.Parallel()
	data, _ := json.Marshal(released.Counts{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: 1})
	event := journeys.Event{Name: "publication", Source: "observer", Kind: journeys.Proof, Outcome: "ok", Data: data}
	if !ordinaryProofWork([]journeys.Event{event}) || ordinaryProofWork([]journeys.Event{event, event}) {
		t.Fatal("expected one publication")
	}
	for _, changed := range []released.Counts{
		{Published: 1, Checked: 1, Discover: 12, Run: 4, Gates: 1},
		{Published: 1, Checked: 2, Discover: 13, Run: 4, Gates: 1},
		{Published: 1, Checked: 2, Discover: 12, Run: 5, Gates: 1},
		{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: 2},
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
		// Separate command_metrics reads for the package gate and the greeting captures.
		"event/director/combined": 1, "director/orrery": 29, "director/tee": 1,
		"implementer/git": 7, "implementer/tee": 2,
		"verifier/git": 6, "verifier/orrery": 17,
	}
}

func ordinaryProofWork(events []journeys.Event) bool {
	return ordinaryProofWorkForGates(events, 1)
}

func ordinaryProofWorkForGates(events []journeys.Event, gates int) bool {
	return publicationWork(events, released.Counts{Published: 1, Checked: 2, Discover: 12, Run: 4, Gates: gates})
}

func publicationWork(events []journeys.Event, want released.Counts) bool {
	var seen bool
	for _, e := range events {
		if e.Kind != journeys.Proof || e.Name != "publication" {
			continue
		}
		var got released.Counts
		if seen || e.Source != "observer" || e.Outcome != "ok" || json.Unmarshal(e.Data, &got) != nil ||
			got != want {
			return false
		}
		seen = true
	}
	return seen
}

func TestOrdinaryAssessmentsMeasured(t *testing.T) {
	t.Parallel()
	page := journeys.Event{
		Source:  "observer",
		Role:    "director",
		Kind:    journeys.Protocol,
		Name:    "assessment-page",
		Outcome: "question",
		Bytes:   10,
	}
	settled := page
	settled.Outcome = "settled"
	if !ordinaryAssessmentWork([]journeys.Event{page, page, settled}) {
		t.Fatal("two questions and settlement missing")
	}
	if ordinaryAssessmentWork([]journeys.Event{page, page, page, settled}) ||
		ordinaryAssessmentWork([]journeys.Event{page, settled, page}) {
		t.Fatal("accepted additional or late question")
	}
	page.Bytes = 0
	if ordinaryAssessmentWork([]journeys.Event{page, page, settled}) {
		t.Fatal("accepted unmeasured work")
	}
}

// Two individual answers and the final collection status arrive over
// tools. Count the pages here, and measure their size independently.
func ordinaryAssessmentWork(events []journeys.Event) bool {
	var pages []string
	for _, e := range events {
		if e.Name != "assessment-page" {
			continue
		}
		if e.Source != "observer" || e.Role != "director" || e.Kind != journeys.Protocol || e.Bytes <= 0 {
			return false
		}
		pages = append(pages, e.Outcome)
	}
	return slices.Equal(pages, []string{"question", "question", "settled"}) ||
		slices.Equal(pages, []string{"pair", "settled"})
}

// A single page containing both requests saves exactly one proof_get.
// The Director must still read and assess both named obligations.
func ordinaryCommands(events []journeys.Event) map[string]int {
	budget := ordinaryBudget()
	for _, e := range events {
		if e.Name == "assessment-page" && e.Outcome == "pair" {
			budget["director/orrery"]--
			break
		}
	}
	return budget
}

func TestOrdinaryAssessmentsCanArriveTogether(t *testing.T) {
	t.Parallel()
	pair := journeys.Event{
		Source:  "observer",
		Role:    "director",
		Kind:    journeys.Protocol,
		Name:    "assessment-page",
		Outcome: "pair",
		Bytes:   60,
	}
	settled := pair
	settled.Outcome = "settled"
	if !ordinaryAssessmentWork([]journeys.Event{pair, settled}) ||
		ordinaryAssessmentWork([]journeys.Event{pair, pair, settled}) {
		t.Fatal("count both entries on a single page exactly once")
	}
}
