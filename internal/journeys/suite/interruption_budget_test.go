package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestFleetCutCountsSupportingWork(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-interruption", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range cases {
		for _, check := range []string{"warden-work", "all-model-work"} {
			if !slices.Contains(sc.Required, check) {
				t.Errorf("%s missing %s", sc.Name, check)
			}
		}
	}
}

// The two conversations each have a title, headline and two closure decisions.
// Each step needs a purpose and one return judgment. Holding the first step
// adds a prompt in the same worker, without a second judgment or write.
func interruptionBudget(held bool) map[string]int {
	b := map[string]int{"director/orrery": 4, fleetWorkAgent + "/sh": 2}
	for role, n := range map[string]int{"director": 2, fleetWorkAgent: 2, "step-judge": 2, "closure": 4, "purpose": 2, "headline": 2, "title": 2} {
		b["start/"+role], b["prompt/"+role] = n, n
	}
	b["prompt/director"] = 4
	if held {
		b["prompt/"+fleetWorkAgent]++
	}
	return b
}

func interruptionWork(events []journeys.Event, held bool) bool {
	// The fixture's four partition/restore events are checked by interrupted.
	work := slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool {
		return e.Source == "fleet" && e.Kind == journeys.Recovery && (e.Name == "partition" || e.Name == "restore")
	})
	return exactPeerWork(work, interruptionBudget(held))
}

func requireInterruptionWork(sc *journeys.Scenario) {
	requireWardenWork(sc)
	sc.Required = append(sc.Required, "all-model-work")
	verdict, held := sc.Verdict, sc.Name == cutHeld().name
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(verdict(events), journeys.Check{Name: "all-model-work", Pass: interruptionWork(events, held)})
	}
}

func TestFleetCutUnexpectedWork(t *testing.T) {
	t.Parallel()
	var events []journeys.Event
	for key, n := range interruptionBudget(true) {
		for range n {
			events = append(events, budgetExample(key))
		}
	}
	if !interruptionWork(events, true) || interruptionWork(events, false) || interruptionWork(events[1:], true) {
		t.Fatal("lost a start or counted a hold as free")
	}
	for _, e := range []journeys.Event{budgetExample("start/warden"), budgetExample("start/title"), budgetExample("director/orrery"), {Kind: journeys.Intervention}, {Kind: journeys.Recovery}} {
		if interruptionWork(append(events, e), true) {
			t.Fatalf("unexpected work ignored: %v", e)
		}
	}
}
