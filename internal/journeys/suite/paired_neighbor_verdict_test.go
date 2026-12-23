package suite

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func (w *pairedNeighbor) check(sc journeys.Scenario) journeys.Scenario {
	sc.Name, sc.Smoke, sc.Groups = pairedNeighborCase, false, []string{"paired"}
	checks := []struct {
		name string
		pass func([]journeys.Event) bool
	}{
		{"neighbor-alone", neighborAlone},
		{"retained-author", neighborAuthors},
		{"mutual-repairs", pairNecessary},
		{"independent-review", func(events []journeys.Event) bool { return independentApprovals(events) }},
		{"assessment-reads", ordinaryAssessmentWork},
		{"delivery-work", func(events []journeys.Event) bool {
			return withinDeliveryBudget(events, neighborBudget(events))
		}},
		{"verification-work", func(events []journeys.Event) bool { return ordinaryProofWorkForGates(events, 3) }},
		{"owner-conversation", func(events []journeys.Event) bool { return conversationFor(events, w.prompt) }},
	}
	for _, c := range checks {
		sc.Required = append(sc.Required, c.name)
	}
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		got := base(events)
		for _, c := range checks {
			got = append(got, journeys.Check{Name: c.name, Pass: c.pass(events)})
		}
		return got
	}
	// The neighbor's own commit, its merge and the whole group's merge each pass the mandatory gate once. Each of the
	// two merges also reproduces the agreement's test on the base, one more run than when only the pair lands.
	return countGoWork(sc, map[string]int{"direct": 2, "recipe": 4, "gate": 3, "checkout": 1})
}

// neighborAlone holds when the neighbor's commit and its merge passed the package gate and landed without either
// author's work, the owner then saw the opening done and waiting, and only the approved candidate joined both authors.
func neighborAlone(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	checks, checkErr := pairChecks(events)
	if err != nil || checkErr != nil || len(checks) != 3 {
		return false
	}
	for i, want := range []pairChecked{
		{movedHead(events, "pair-written-"+pairNeighbor), []string{pairNeighbor}},
		{movedHead(events, pairLanded), []string{pairNeighbor}},
		{candidate, []string{"opening", "closing", pairNeighbor}},
	} {
		if checks[i].Candidate != want.Candidate || !slices.Equal(checks[i].Holds, want.Holds) {
			return false
		}
	}
	var order []string
	for _, e := range events {
		switch e.Name {
		case pairPremature, pairNeedless, pairTriaged, pairDecision, pairStopped:
			return false
		case pairCheck, pairWaiting:
			if e.Outcome != "ok" || e.Name == pairWaiting && (e.Source != "owner" || string(e.Data) != pairWaits) {
				return false
			}
			order = append(order, e.Name)
		case "pair-written-opening", pairHandedOff, "pair-written-neighbor", pairLanded, "pair-written-closing",
			ordinaryReviewEvent:
			order = append(order, e.Name)
		}
	}
	return slices.Equal(order, []string{
		"pair-written-opening", pairHandedOff, "pair-written-neighbor", pairCheck, pairCheck, pairLanded, pairWaiting,
		"pair-written-closing", pairCheck, ordinaryReviewEvent,
	})
}

// neighborAuthors holds when each of the three authors needed one attempt from the agreed base, one failing and one
// passing capture and its own gate.
func neighborAuthors(events []journeys.Event) bool {
	pair := slices.DeleteFunc(slices.Clone(events), func(e journeys.Event) bool {
		return strings.HasSuffix(e.Name, "-"+pairNeighbor)
	})
	base, written := movedHead(events, "pair-base-neighbor"), movedHead(events, "pair-written-neighbor")
	if !(&pairedTwo{}).retainedAuthor(pair) || base != movedHead(events, "pair-base-opening") || written == "" {
		return false
	}
	attempts := map[string]bool{}
	for _, p := range neighborParts() {
		attempts[events[jointOne(events, jointNamed("pair-written-"+p.name))].Attempt] = true
	}
	var runs []string
	for _, e := range events {
		if e.Name == "pair-capture-neighbor" || e.Name == "pair-gate-neighbor" {
			runs = append(runs, e.Name+" "+e.Outcome+" "+string(e.Data))
		}
	}
	return len(attempts) == 3 && !attempts[""] &&
		slices.Equal(runs, []string{"pair-capture-neighbor failed " + base, "pair-capture-neighbor ok " + written})
}

// neighborBudget is one Planner, one reviewer and three authors. Each author reads its head twice and commits once, and
// writes and adds each of its files, seven in all.
func neighborBudget(events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	b["start/implementer"], b["prompt/implementer"] = 3, 3
	b["implementer/git"], b["implementer/tee"] = 3*3+7, 7
	b["verifier/git"] = 2 + 7 // Ancestry, the paths and each file.
	return b
}

func neighborTrace() []journeys.Event {
	base, landed := fanoutCommit("d"), fanoutCommit("6")
	by := func(attempt, name, data string) journeys.Event {
		e := wakeFact(name, data)
		e.Attempt = attempt
		return e
	}
	red := func(part string) journeys.Event {
		e := wakeFact("pair-capture-"+part, base)
		e.Outcome = "failed"
		return e
	}
	check := func(candidate string, holds ...string) journeys.Event {
		data, _ := json.Marshal(pairChecked{Candidate: candidate, Holds: holds})
		return wakeFact(pairCheck, string(data))
	}
	opening, closing, neighbor := fanoutCommit("1"), fanoutCommit("2"), fanoutCommit("3")
	waiting := wakeFact(pairWaiting, pairWaits)
	waiting.Source = "owner"
	events := []journeys.Event{
		red("opening"), red("closing"), red(pairNeighbor),
		by("first", "pair-base-opening", base), by("second", "pair-base-closing", base),
		by("third", "pair-base-neighbor", base),
		by("first", "pair-written-opening", opening), wakeFact("pair-gate-opening", opening),
		wakeFact("pair-capture-opening", opening), wakeFact(pairHandedOff, opening),
		by("third", "pair-written-neighbor", neighbor), check(neighbor, pairNeighbor),
		wakeFact("pair-capture-neighbor", neighbor), check(landed, pairNeighbor),
		by("second", pairLanded, landed), waiting,
		by("second", "pair-written-closing", closing), wakeFact("pair-gate-closing", closing),
		wakeFact("pair-capture-closing", closing), check(wakeCandidate, "opening", "closing", pairNeighbor),
		wakeReview("reviewer", wakeCandidate, "fresh"),
	}
	for _, e := range pairedTrace() {
		if strings.HasPrefix(e.Name, pairedWithout) || e.Name == pairedCombined {
			events = append(events, e)
		}
	}
	return events
}

func TestDeliveryPairedNeighborVerdict(t *testing.T) {
	t.Parallel()
	holds := func(es []journeys.Event) bool { return neighborAlone(es) && neighborAuthors(es) && pairNecessary(es) }
	good := neighborTrace()
	if !holds(good) {
		t.Fatal("rejected a neighbor that landed alone")
	}
	for i, e := range good {
		if holds(slices.Delete(slices.Clone(good), i, i+1)) {
			t.Errorf("accepted a delivery without event %d, %s", i, e.Name)
		}
		if holds(slices.Insert(slices.Clone(good), i, e)) {
			t.Errorf("accepted a repeated %s", e.Name)
		}
	}
	replaced := func(old, changed string) func(*journeys.Event) {
		return func(e *journeys.Event) { e.Data = []byte(strings.Replace(string(e.Data), old, changed, 1)) }
	}
	for name, edit := range map[string]func(*journeys.Event){
		"the opening still open":       replaced("T1 done/integrate", "T1 open/green"),
		"the opening integrated early": replaced("T1 done/integrate", "T1 done/integrated"),
		"the closing not held":         replaced("T2 open/implement", "T2 done/integrate"),
		"a half candidate":             replaced(`"holds":["neighbor"]`, `"holds":["opening","neighbor"]`),
		"a final half candidate":       replaced(`"opening","closing"`, `"opening"`),
		"a failed gate": func(e *journeys.Event) {
			if e.Name == pairCheck {
				e.Outcome = "failed"
			}
		},
		"an ungated landing": func(e *journeys.Event) {
			if e.Name == pairLanded {
				e.Data = []byte(fanoutCommit("7"))
			}
		},
		"the pair's author for the neighbor": func(e *journeys.Event) {
			if e.Attempt == "third" {
				e.Attempt = "first"
			}
		},
	} {
		events := neighborTrace()
		for i := range events {
			edit(&events[i])
		}
		if holds(events) {
			t.Errorf("accepted %s", name)
		}
	}
	for _, name := range []string{pairPremature, pairNeedless, pairTriaged, pairDecision, pairStopped} {
		if holds(append(neighborTrace(), wakeFact(name, fanoutCommit("5")))) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDeliveryPairedNeighborSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-"+pairedNeighborCase, true)
	if err != nil || len(cases) != 1 || cases[0].Smoke || cases[0].Sad {
		t.Fatalf("select %s: %v", pairedNeighborCase, err)
	}
	for _, required := range []string{
		"neighbor-alone", "retained-author", "mutual-repairs", "independent-review", "publication", "delivery-work",
		"verification-work", "go-test-invocations", "owner-conversation",
	} {
		if !slices.Contains(cases[0].Required, required) {
			t.Errorf("missing %s", required)
		}
	}
	counter := neighborCounter()
	if !strings.Contains(counter, "opening closing neighbor;") ||
		!strings.Contains(counter, `"-overlay=$part-overlay.json"`) {
		t.Error("the go observer does not report the neighbor's part or the overlaid captures")
	}
}
