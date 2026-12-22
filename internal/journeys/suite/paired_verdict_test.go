package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestDeliveryPairedSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-paired", true)
	if err != nil || len(cases) != 1 || cases[0].Smoke {
		t.Fatalf("select delivery-paired: %v", err)
	}
	for _, name := range []string{
		"mutual-repairs", "ordinary-acceptance", "ordinary-decisions", "publication", "delivery-work",
		"verification-work", "go-test-invocations", "participant-tools", "owner-conversation",
	} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
		for _, c := range cases[0].Verdict([]journeys.Event{budgetExample("start/warden")}) {
			if c.Name == name && c.Pass {
				t.Errorf("missing evidence passed %s", name)
			}
		}
	}
}

// pairedTrace is a correct delivery: one writer's two repairs, their integration and the observer's four checks.
func pairedTrace() []journeys.Event {
	base, written := fanoutCommit("d"), fanoutCommit("e")
	byWriter := func(name, commit string) journeys.Event {
		e := wakeFact(name, commit)
		e.Role, e.Attempt = "implementer", "writer"
		return e
	}
	rejected := func(name, greeting string) journeys.Event {
		e := wakeFact(name, wakeCandidate+" "+greeting)
		e.Outcome = "failed"
		return e
	}
	return []journeys.Event{
		byWriter(pairedBase, base),
		byWriter(pairedWritten, written),
		wakeReview("reviewer", wakeCandidate, "fresh"),
		wakeFact(pairedParents, base+" "+written),
		wakeFact(pairedGated, wakeCandidate),
		rejected("paired-without-opening-closing", "before"),
		rejected("paired-without-opening", "beflo"),
		rejected("paired-without-closing", "helore"),
		wakeFact(pairedCombined, wakeCandidate+" "+pairedPassed),
	}
}

func TestDeliveryPairedNeedsBothRepairs(t *testing.T) {
	t.Parallel()
	good := pairedTrace()
	if !mutuallyRepaired(good) {
		t.Fatal("rejected two necessary repairs")
	}
	// The delivery's own gate is another observer's launch, counted apart from these checks.
	if !mutuallyRepaired(append(slices.Clone(good), gateObservation("package-gate"))) {
		t.Error("mistook the delivery's gate for a private check")
	}
	for i, e := range good {
		if mutuallyRepaired(slices.Delete(slices.Clone(good), i, i+1)) {
			t.Errorf("accepted a delivery without %s", e.Name)
		}
		if mutuallyRepaired(append(slices.Clone(good), e)) {
			t.Errorf("accepted a repeated %s", e.Name)
		}
	}
	for name, edit := range map[string]func([]journeys.Event){
		"one repair suffices":        func(es []journeys.Event) { es[6].Outcome = "ok" },
		"another failure":            func(es []journeys.Event) { es[7].Data = []byte(wakeCandidate + " before") },
		"combination fails":          func(es []journeys.Event) { es[8].Outcome = "failed" },
		"another revision checked":   func(es []journeys.Event) { es[8].Data = []byte(fanoutCommit("e") + " passed") },
		"gate on the contribution":   func(es []journeys.Event) { es[4].Data = []byte(fanoutCommit("e")) },
		"contribution not released":  func(es []journeys.Event) { es[3].Data = []byte(fanoutCommit("d")) },
		"participant's own evidence": func(es []journeys.Event) { es[8].Source = "peer" },
		"second writer":              func(es []journeys.Event) { es[1].Attempt = "second" },
	} {
		bad := slices.Clone(good)
		edit(bad)
		if mutuallyRepaired(bad) {
			t.Errorf("accepted %s", name)
		}
	}
}
