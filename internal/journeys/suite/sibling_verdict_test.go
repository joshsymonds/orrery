package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/planner"
)

// siblingCommands is the required detour's work and one more weekly baseline.
func siblingCommands() map[string]int {
	want := detourRequired.goTests()
	want["weekly-capture"]++
	return want
}

// siblingBudget adds one ruling and one more weekly writer to the required
// detour. The weekly turns run seven and four git commands where it ran six.
// The conflicting writer also edits accounting.go. Resolving that takes two
// more rulings and a writer that inspects, clears and commits the overlap.
func (w *sibling) siblingBudget() map[string]int {
	want := detourRequired.reportBudget()
	for key, extra := range map[string]int{
		"start/planner": 1, "prompt/planner": 1, "start/implementer": 1, "prompt/implementer": 1, "implementer/git": 5,
	} {
		want[key] += extra
	}
	if w.conflict {
		for key, extra := range map[string]int{
			"start/planner": 2, "prompt/planner": 2, "start/implementer": 1, "prompt/implementer": 1,
			"implementer/git": 6, "implementer/tee": 2,
		} {
			want[key] += extra
		}
	}
	return want
}

func (w *sibling) siblingWork(events []journeys.Event) bool {
	want, got := w.siblingBudget(), map[string]int{}
	if slices.ContainsFunc(events, func(e journeys.Event) bool {
		return e.Name == "assessment-page" && e.Outcome == "pair"
	}) {
		want["director/orrery"]--
	}
	var decisions, actions int
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
		if e.Source == "owner" && e.Name == "planner-decision" {
			decisions++
		}
		if e.Source == "owner" && e.Name == "change-decision" && e.Outcome == "orreryd" {
			actions++
		}
	}
	// The split, the revised dependency and each ruling, including T1's.
	recorded := 4
	if w.conflict {
		recorded += 2
	}
	return decisions == 2 && actions == recorded && repairAttempts(events) && commissionAttribution(events) &&
		ordinaryAssessmentWork(events) && maps.Equal(got, want)
}

// liveCheckout holds when accounting landed while the first weekly writer was
// live and that writer's checkout stayed on its own commit.
func liveCheckout(events []journeys.Event) bool {
	if !reportOrder(events, "written-T5", "early-base-T3", "early-red-T3", "retained-T3", "repair-released",
		"written-T6", "sibling-landed", "stable-T3", "base-selected") {
		return false
	}
	attempt := events[jointOne(events, jointNamed("early-base-T3"))].Attempt
	for _, name := range []string{"retained-T3", "sibling-landed", "stable-T3"} {
		if attempt == "" || events[jointOne(events, jointNamed(name))].Attempt != attempt {
			return false
		}
	}
	retained := movedHead(events, "retained-T3")
	return retained != "" && movedHead(events, "stable-T3") == retained
}

// movedCheckout holds when another writer received the selected base and
// returned a new commit there.
func movedCheckout(events []journeys.Event) bool {
	if !reportOrder(
		events,
		"stable-T3",
		"base-selected",
		"base-T3",
		"red-T3",
		"writing-T3",
		"written-T3",
		"composed-T3",
	) {
		return false
	}
	base, written := movedHead(events, "base-T3"), movedHead(events, "written-T3")
	first := events[jointOne(events, jointNamed("stable-T3"))].Attempt
	return base != "" && base == movedHead(events, "sibling-landed") && base != movedHead(events, "early-base-T3") &&
		written != "" && written != movedHead(events, "retained-T3") &&
		events[jointOne(events, jointNamed("written-T3"))].Attempt != first
}

// noStaleCredit holds when the release review cites weekly's new baseline and
// final commit and nowhere cites the receipt from the abandoned base. The
// reviewer separately matches every red and green pair (reportReceipts).
func noStaleCredit(events []journeys.Event) bool {
	early, red := jointOne(events, jointNamed("early-red-T3")), jointOne(events, jointNamed("red-T3"))
	if early < 0 || red < 0 || len(events[early].Data) != 32 || len(events[red].Data) != 32 {
		return false
	}
	review := jointOne(events, func(e journeys.Event) bool {
		return e.Source == "peer" && e.Kind == journeys.Prompt && e.Phase == "start" && e.Role == "verifier"
	})
	written := movedHead(events, "written-T3")
	if review < red || written == "" {
		return false
	}
	text := string(events[review].Data)
	return strings.Contains(text, string(events[red].Data)) && strings.Contains(text, written) &&
		!strings.Contains(text, string(events[early].Data))
}

// conflictKept holds when git's refusal reached a ruling, the refused commit
// stayed under its own ref, and a different writer cleared the overlap before
// the base was selected again.
func conflictKept(events []journeys.Event) bool {
	if !reportOrder(events, "stable-T3", "base-selected", "move-refused", "kept-T3", "cleared-T3", "base-reselected",
		"base-T3") {
		return false
	}
	cleared := movedHead(events, "cleared-T3")
	writer := events[jointOne(events, jointNamed("cleared-T3"))].Attempt
	return movedHead(events, "kept-T3") != "" && cleared != "" && cleared != movedHead(events, "retained-T3") &&
		cleared != movedHead(events, "written-T3") && writer != "" &&
		writer != events[jointOne(events, jointNamed("stable-T3"))].Attempt &&
		writer != events[jointOne(events, jointNamed("base-T3"))].Attempt
}

type siblingCheck struct {
	name string
	pass func([]journeys.Event) bool
}

func (w *sibling) checkSibling(sc journeys.Scenario) journeys.Scenario {
	checks := []siblingCheck{
		{"live-checkout", liveCheckout},
		{"moved-checkout", movedCheckout},
		{"no-stale-credit", noStaleCredit},
		{"demonstrated-behaviors", w.demonstratedBehaviors},
		{
			"recovery-progress",
			func(es []journeys.Event) bool { return blockageRecovered(es, "repair-held") },
		},
		{"report-overlap", w.reportsOverlap},
		{"accounting-consumer", w.control},
		{"independent-review", func(es []journeys.Event) bool {
			return independentApprovals(es) &&
				reportOrder(es, "written-T4", ordinaryReviewEvent, "publication", "reports-verified", "combined")
		}},
		{"assessment-reads", ordinaryAssessmentWork},
		{"delivery-work", w.siblingWork},
		{"verification-work", func(es []journeys.Event) bool {
			return ordinaryProofWorkForGates(es, w.gates()) && jointOne(es, jointNamed("reports-admitted")) >= 0
		}},
		{"owner-conversation", func(es []journeys.Event) bool { return conversationFor(es, w.prompt) }},
	}
	if w.conflict {
		checks = append(checks, siblingCheck{"conflict-kept", conflictKept})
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
	requireWardenWork(&sc)
	return countGoWork(sc, siblingCommands())
}

func TestDeliverySiblingSelection(t *testing.T) {
	t.Parallel()
	common := []string{
		"live-checkout", "moved-checkout", "no-stale-credit", "demonstrated-behaviors", "delivery-work",
		"go-test-invocations", "warden-work",
	}
	for journey, required := range map[string][]string{
		siblingCase:     common,
		siblingConflict: append(slices.Clone(common), "conflict-kept"),
	} {
		cases, err := selectCases("case-"+journey, true)
		if err != nil || len(cases) != 1 {
			t.Fatalf("missing %s: %v", journey, err)
		}
		passed := map[string]bool{}
		for _, c := range cases[0].Verdict([]journeys.Event{budgetExample("start/warden")}) {
			passed[c.Name] = c.Pass
		}
		for _, name := range required {
			if pass, ok := passed[name]; !ok || pass || !slices.Contains(cases[0].Required, name) {
				t.Errorf("%s: missing evidence satisfied %s", journey, name)
			}
		}
	}
}

func TestDeliverySiblingConflictEvidence(t *testing.T) {
	t.Parallel()
	fact := func(name, attempt, data string) journeys.Event {
		e := wakeFact(name, data)
		e.Attempt = attempt
		return e
	}
	retained, cleared := fanoutCommit("3"), fanoutCommit("7")
	trace := []journeys.Event{
		fact("retained-T3", "first", retained),
		fact("stable-T3", "first", retained),
		fact("base-selected", "ruling", ""),
		fact("move-refused", "refusal", ""),
		fact("kept-T3", "second", fanoutCommit("8")),
		fact("cleared-T3", "second", cleared),
		fact("base-reselected", "again", ""),
		fact("base-T3", "third", fanoutCommit("2")),
		fact("written-T3", "third", fanoutCommit("4")),
	}
	if !conflictKept(trace) {
		t.Fatal("rejected a kept and resolved conflict")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"nothing kept":          func(es []journeys.Event) { es[4].Data = nil },
		"no refusal":            func(es []journeys.Event) { es[3].Name = "other" },
		"overlap never cleared": func(es []journeys.Event) { es[5].Data = []byte(retained) },
		"cleared by its author": func(es []journeys.Event) { es[5].Attempt = "first" },
		"moved before clearing": func(es []journeys.Event) { es[5], es[7] = es[7], es[5] },
	} {
		events := slices.Clone(trace)
		edit(events)
		if conflictKept(events) {
			t.Errorf("accepted %s", name)
		}
	}
}

// Weekly must be freed early, or no writer is live when accounting lands.
func TestDeliverySiblingSplit(t *testing.T) {
	t.Parallel()
	raw, err := siblingSplit()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Parse(raw)
	if err != nil || len(plan.Actions) != 2 || plan.Actions[0].Kind != "split" ||
		plan.Actions[1].Args != `{"task":4,"depends_on":[3]}` {
		t.Fatalf("unexpected recovery %+v: %v", plan, err)
	}
	var split struct{ Dependents []reportDependent }
	if err = json.Unmarshal([]byte(plan.Actions[0].Args), &split); err != nil {
		t.Fatal(err)
	}
	if len(split.Dependents) != 2 || split.Dependents[1].Task != 3 ||
		!slices.Equal(split.Dependents[1].Children, []int{1}) {
		t.Fatalf("weekly waits for accounting: %+v", split.Dependents)
	}
}

func TestDeliverySiblingEvidence(t *testing.T) {
	t.Parallel()
	writer := func(name, attempt, data string) journeys.Event {
		e := wakeFact(name, data)
		e.Role, e.Attempt = "implementer", attempt
		return e
	}
	oldBase, newBase, retained, merged := fanoutCommit("1"), fanoutCommit("2"), fanoutCommit("3"), fanoutCommit("4")
	trace := []journeys.Event{
		writer("written-T5", "renderer", fanoutCommit("5")),
		writer("early-base-T3", "first", oldBase),
		writer("early-red-T3", "first", stalledRed),
		writer("retained-T3", "first", retained),
		writer("repair-released", "accounting", ""),
		writer("written-T6", "accounting", fanoutCommit("6")),
		writer("sibling-landed", "first", newBase),
		writer("stable-T3", "first", retained),
		writer("base-selected", "ruling", ""),
		writer("base-T3", "second", newBase),
		writer("red-T3", "second", stalledBase),
		writer("writing-T3", "second", newBase),
		writer("written-T3", "second", merged),
		{Source: "observer", Kind: journeys.Barrier, Phase: "met", Name: "composed-T3"},
		{
			Source: "peer", Kind: journeys.Prompt, Phase: "start", Role: "verifier",
			Data: []byte("red receipt " + stalledBase + " candidate " + merged),
		},
	}
	holds := func(es []journeys.Event) bool { return liveCheckout(es) && movedCheckout(es) && noStaleCredit(es) }
	if !holds(trace) {
		t.Fatal("rejected a real move onto the sibling's base")
	}
	for name, edit := range map[string]func([]journeys.Event){
		"moved under the writer":   func(es []journeys.Event) { es[7].Data = []byte(newBase) },
		"writer already gone":      func(es []journeys.Event) { es[6].Attempt = "observer" },
		"landed after the handoff": func(es []journeys.Event) { es[6], es[8] = es[8], es[6] },
		"stale base":               func(es []journeys.Event) { es[9].Data = []byte(oldBase) },
		"old commit returned":      func(es []journeys.Event) { es[12].Data = []byte(retained) },
		"same writer":              func(es []journeys.Event) { es[12].Attempt = "first" },
		"stale receipt cited": func(es []journeys.Event) {
			es[14].Data = []byte(string(es[14].Data) + " red receipt " + stalledRed)
		},
		"missing new receipt": func(es []journeys.Event) { es[14].Data = []byte(merged) },
	} {
		events := slices.Clone(trace)
		edit(events)
		if holds(events) {
			t.Errorf("accepted %s", name)
		}
	}
}
