package suite

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// The processes of the traced fan-out: each writer's and the task integrator's.
const (
	fanoutInterfaceAttempt  = "process-11"
	fanoutFormalAttempt     = "process-12"
	fanoutBriefAttempt      = "process-13"
	fanoutIntegratorAttempt = "process-14"
)

// fanoutCommit is a distinct commit for each digit.
func fanoutCommit(digit string) string { return strings.Repeat(digit, 40) }

func fanoutData(t *testing.T, f fanoutFact) []byte {
	t.Helper()
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fanoutTrace is the fan-out events of a delivery in which the product did what is wanted: the interface writer
// commits, both dependents start after its integration, overlap at the barrier and commit, and the task integrator
// meets the original conflict despite the recorded resolution before the release is checked.
func fanoutTrace(t *testing.T) []journeys.Event {
	t.Helper()
	turn := func(id, attempt, phase string) journeys.Event {
		e := journeys.Event{
			ID: id, Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: phase, Role: "implementer",
			Attempt: attempt,
		}
		if phase == "end" {
			e.Outcome = "ok"
		}
		return e
	}
	step := func(id, role, attempt string, kind journeys.Kind, name, phase string, f fanoutFact) journeys.Event {
		e := journeys.Event{
			ID: id, Source: "peer", Kind: kind, Name: name, Phase: phase, Role: role, Attempt: attempt,
			Data: fanoutData(t, f),
		}
		if phase == "end" {
			e.Outcome = "ok"
		}
		return e
	}
	written := func(id, attempt, task, commit string) journeys.Event {
		return step(id, "implementer", attempt, journeys.Command, fanoutWritten, "end",
			fanoutFact{Task: task, Commit: commit})
	}
	base := func(id, attempt, task string) journeys.Event {
		return step(id, "implementer", attempt, journeys.Proof, fanoutBase, "end",
			fanoutFact{Task: task, Interface: fanoutCommit("1")})
	}
	hold := func(id, attempt, task string) journeys.Event {
		return step(id, "implementer", attempt, journeys.Barrier, fanoutWriters, "hold", fanoutFact{Task: task})
	}
	observer := func(id string, name string, f fanoutFact) journeys.Event {
		return journeys.Event{
			ID: id, Source: "observer", Kind: journeys.Proof, Name: name, Phase: "end", Outcome: "ok",
			Data: fanoutData(t, f),
		}
	}
	both := fanoutDependents()
	recorded := observer("recorded", fanoutRecorded, fanoutFact{Path: fanoutPath, Entries: 1})
	recorded.Kind = journeys.Command
	review, err := json.Marshal(ordinaryReviewed{Candidate: fanoutCommit("5"), Claims: ordinaryObligations()})
	if err != nil {
		t.Fatal(err)
	}
	return []journeys.Event{
		recorded,
		turn("t1-start", fanoutInterfaceAttempt, "start"),
		written("t1-written", fanoutInterfaceAttempt, fanoutInterface, fanoutCommit("1")),
		turn("t1-end", fanoutInterfaceAttempt, "end"),
		turn("t2-start", fanoutFormalAttempt, "start"),
		base("t2-base", fanoutFormalAttempt, fanoutFormal),
		hold("t2-hold", fanoutFormalAttempt, fanoutFormal),
		turn("t3-start", fanoutBriefAttempt, "start"),
		base("t3-base", fanoutBriefAttempt, fanoutBrief),
		hold("t3-hold", fanoutBriefAttempt, fanoutBrief),
		{ID: "met", Source: "owner", Kind: journeys.Barrier, Name: fanoutWriters, Phase: "met"},
		written("t2-written", fanoutFormalAttempt, fanoutFormal, fanoutCommit("2")),
		turn("t2-end", fanoutFormalAttempt, "end"),
		written("t3-written", fanoutBriefAttempt, fanoutBrief, fanoutCommit("3")),
		turn("t3-end", fanoutBriefAttempt, "end"),
		step("conflict", "integrator", fanoutIntegratorAttempt, journeys.Command, fanoutConflict, "end", fanoutFact{
			Task: fanoutBrief, Path: fanoutPath, Stages: fanoutStages, Markers: true, Sides: both,
		}),
		step("resolved", "integrator", fanoutIntegratorAttempt, journeys.Command, fanoutResolved, "end",
			fanoutFact{Task: fanoutBrief, Commit: fanoutCommit("4"), Sides: both}),
		{ID: "reviewed", Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent, Role: "verifier",
			Attempt: "process-15", Phase: "end", Outcome: ordinaryApproved, Data: review},
		observer("publication", "publication", fanoutFact{}),
		observer("combined", fanoutCombined, fanoutFact{Commit: fanoutCommit("5"), Passed: fanoutTests()}),
	}
}

func fanoutEdited(t *testing.T, edits ...fleetEdit) []journeys.Event {
	t.Helper()
	events := fanoutTrace(t)
	for _, edit := range edits {
		events = edit(events)
	}
	return events
}

// fanoutSet changes the fact of the event id. A fact that does not decode is a broken trace, as fleetIndex treats a
// missing event.
func fanoutSet(id string, f func(*fanoutFact)) fleetEdit {
	return fleetChange(id, func(e *journeys.Event) {
		var fact fanoutFact
		if err := json.Unmarshal(e.Data, &fact); err != nil {
			panic("undecodable fact of " + id)
		}
		f(&fact)
		data, err := json.Marshal(fact)
		if err != nil {
			panic("unencodable fact of " + id)
		}
		e.Data = data
	})
}

func TestFanoutCaseRegistered(t *testing.T) {
	t.Parallel()
	sc := fanoutCase()
	want := slices.Concat(
		newDelivery().scenario().Required,
		fanoutRequired(),
		[]string{"delivery-work", "verification-work"},
	)
	if sc.Name != "repair-fanout" || sc.Smoke || sc.Sad || !slices.Equal(sc.Groups, []string{"repair"}) ||
		!slices.Equal(sc.Required, want) {
		t.Errorf("%s: smoke=%v sad=%v groups=%v required=%v", sc.Name, sc.Smoke, sc.Sad, sc.Groups, sc.Required)
	}
	if sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil || sc.Cleanup == nil {
		t.Errorf("%s lacks a stage", sc.Name)
	}
	if _, err := registry.Select([]journeys.Scenario{sc}, []string{"repair-fanout"}); err != nil {
		t.Fatal(err)
	}
	// The case's verdict keeps the delivery's checks and adds the fan-out's.
	checks := sc.Verdict(fanoutTrace(t))
	for _, name := range fanoutRequired() {
		i := slices.IndexFunc(checks, func(c journeys.Check) bool { return c.Name == name })
		if i < 0 || !checks[i].Pass {
			t.Errorf("the case's verdict does not pass %q on the wanted trace", name)
		}
	}
}

// `scripts/test-journeys prove repair` selects the case through the shared registry, and it is no smoke case.
func TestFanoutCaseSelected(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("repair", true)
	selected := func(sc journeys.Scenario) bool { return sc.Name == "repair-fanout" }
	if err != nil || !slices.ContainsFunc(cases, selected) {
		t.Errorf("repair selection lacks repair-fanout: %v", err)
	}
	smoke, err := smokeNames()
	if err != nil || slices.Contains(smoke, "repair-fanout") {
		t.Errorf("smoke set %v includes repair-fanout: %v", smoke, err)
	}
}

func TestFanoutVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	other := func(id, role, attempt, phase string) journeys.Event {
		e := journeys.Event{
			ID: id, Source: "peer", Kind: journeys.Prompt, Name: "turn", Phase: phase, Role: role, Attempt: attempt,
		}
		if phase == "end" {
			e.Outcome = "ok"
		}
		return e
	}
	toFormal := func(f *fanoutFact) { f.Task = fanoutFormal }
	for name, edits := range map[string][]fleetEdit{
		"complete": nil,
		"the brief writer starts and holds first": {
			fleetMove("t3-start", "t2-start", false),
			fleetMove("t3-base", "t2-start", false),
			fleetMove("t3-hold", "t2-start", false),
		},
		"the brief writer commits first": {
			fleetMove("t3-written", "t2-written", false),
			fleetMove("t3-end", "t2-written", false),
		},
		// Either dependent can be the one whose integration conflicts.
		"the formal task conflicts": {fanoutSet("conflict", toFormal), fanoutSet("resolved", toFormal)},
		"unrelated turns between": {
			inspectionInsert("met", other("review", "reviewer", "process-20", "start")),
			inspectionInsert("conflict", other("review-end", "reviewer", "process-20", "end")),
			inspectionInsert("conflict", other("judge", "judge", "process-21", "start")),
			inspectionInsert("resolved", other("judge-end", "judge", "process-21", "end")),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if err := journeys.Verify(fanoutRequired(), fanoutChecks(fanoutEdited(t, edits...))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each fault is one thing the product, a participant or the case's barrier could get wrong. It fails exactly the
// checks it names and leaves the others passing. Writers that never overlap fail the overlap check and nothing else, so
// a serialized fan-out reads as itself and not as a delivery failure.
func TestFanoutVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	type fault struct {
		name  string
		fails []string
		edits []fleetEdit
	}
	set := func(id string, f func(*fanoutFact)) []fleetEdit { return []fleetEdit{fanoutSet(id, f)} }
	event := func(id string, f func(*journeys.Event)) []fleetEdit { return []fleetEdit{fleetChange(id, f)} }
	attempt := func(a string) func(*journeys.Event) { return func(e *journeys.Event) { e.Attempt = a } }
	failed := func(e *journeys.Event) { e.Outcome = "failed" }
	formalOnly := func(f *fanoutFact) { f.Sides = []string{fanoutFormal} }
	serialized := []fleetEdit{fleetMove("t2-written", "t3-start", false), fleetMove("t2-end", "t3-start", false)}
	prerequisite := []fault{
		{"a dependent began before the interface was written", []string{fanoutPrerequisiteCheck}, []fleetEdit{
			fleetMove("t2-start", "t1-written", false),
		}},
		{"a dependent's tree lacks the integrated interface", []string{fanoutPrerequisiteCheck},
			set("t3-base", func(f *fanoutFact) { f.Interface = "" })},
		{"a dependent built on another interface commit", []string{fanoutPrerequisiteCheck},
			set("t2-base", func(f *fanoutFact) { f.Interface = fanoutCommit("9") })},
		{"a dependent never read its base", []string{fanoutPrerequisiteCheck, fanoutOverlapCheck},
			[]fleetEdit{fleetDrop("t3-base")}},
		{"a base read outside the writer's turn", []string{fanoutPrerequisiteCheck, fanoutOverlapCheck},
			event("t3-base", attempt("process-99"))},
		{"the interface never written", []string{fanoutPrerequisiteCheck}, []fleetEdit{fleetDrop("t1-written")}},
		{"the interface written by another role", []string{fanoutPrerequisiteCheck},
			event("t1-written", func(e *journeys.Event) { e.Role = "reviewer" })},
		{"the interface written twice", []string{fanoutPrerequisiteCheck}, []fleetEdit{fleetRepeat("t1-written")}},
	}
	overlap := []fault{
		{"writers serialized", []string{fanoutOverlapCheck}, serialized},
		{"writers serialized and the barrier never met", []string{fanoutOverlapCheck},
			append(slices.Clone(serialized), fleetDrop("met"))},
		{"barrier met before both held", []string{fanoutOverlapCheck}, []fleetEdit{
			fleetMove("met", "t3-hold", false),
		}},
		{"barrier unmet", []string{fanoutOverlapCheck}, event("met", func(e *journeys.Event) { e.Phase = "unmet" })},
		{"barrier met by a participant", []string{fanoutOverlapCheck},
			event("met", func(e *journeys.Event) { e.Source = "peer" })},
		{"one writer held twice", []string{fanoutOverlapCheck}, event("t3-hold", attempt(fanoutFormalAttempt))},
		{"the interface writer held", []string{fanoutOverlapCheck}, []fleetEdit{
			fleetChange("t3-hold", attempt(fanoutInterfaceAttempt)),
			fanoutSet("t3-hold", func(f *fanoutFact) { f.Task = fanoutInterface }),
		}},
		{"held before establishing its base", []string{fanoutOverlapCheck}, []fleetEdit{
			fleetMove("t2-hold", "t2-base", false),
		}},
		{"held outside the writer's turn", []string{fanoutOverlapCheck}, []fleetEdit{
			fleetMove("t3-hold", "t3-start", false),
		}},
		{"a writer committed before the barrier was met", []string{fanoutOverlapCheck}, []fleetEdit{
			fleetMove("t3-written", "met", false),
		}},
		{"a third hold", []string{fanoutOverlapCheck}, []fleetEdit{inspectionInsert("met", journeys.Event{
			ID: "t4-hold", Source: "peer", Kind: journeys.Barrier, Name: fanoutWriters, Phase: "hold",
			Role: "implementer", Attempt: "process-15", Data: fanoutData(t, fanoutFact{Task: "T4"}),
		})}},
		{"a writer's turn failed", []string{fanoutOverlapCheck}, event("t2-end", failed)},
	}
	conflict := []fault{
		{"no recorded resolution", []string{fanoutConflictCheck}, []fleetEdit{fleetDrop("recorded")}},
		{"resolution recorded during the delivery", []string{fanoutConflictCheck}, []fleetEdit{
			fleetMove("recorded", "t1-start", true),
		}},
		{"the recorded resolution was applied", []string{fanoutConflictCheck},
			set("conflict", func(f *fanoutFact) { f.Prior = true })},
		{"the conflict was already staged", []string{fanoutConflictCheck},
			set("conflict", func(f *fanoutFact) { f.Stages, f.Markers = 0, false })},
		{"the conflict lost a side", []string{fanoutConflictCheck}, set("conflict", formalOnly)},
		{"the conflict in another file", []string{fanoutConflictCheck},
			set("conflict", func(f *fanoutFact) { f.Path = "main.go" })},
		{"the conflict met by another role", []string{fanoutConflictCheck},
			event("conflict", func(e *journeys.Event) { e.Role = "reviewer" })},
		{"the conflict before both writers committed", []string{fanoutConflictCheck}, []fleetEdit{
			fleetMove("conflict", "t3-written", false),
		}},
		{"no conflict", []string{fanoutConflictCheck, fanoutResolutionCheck}, []fleetEdit{fleetDrop("conflict")}},
	}
	resolution := []fault{
		{"no resolution", []string{fanoutResolutionCheck}, []fleetEdit{fleetDrop("resolved")}},
		{"the resolution dropped a side", []string{fanoutResolutionCheck}, set("resolved", formalOnly)},
		{"resolved in another process", []string{fanoutResolutionCheck}, event("resolved", attempt("process-99"))},
		{"resolved before the conflict was seen", []string{fanoutResolutionCheck}, []fleetEdit{
			fleetMove("resolved", "conflict", false),
		}},
		{"resolved without a commit", []string{fanoutResolutionCheck},
			set("resolved", func(f *fanoutFact) { f.Commit = "" })},
		{"resolved another task", []string{fanoutResolutionCheck},
			set("resolved", func(f *fanoutFact) { f.Task = fanoutFormal })},
	}
	combined := []fault{
		{"unreviewed release", []string{fanoutCombinedCheck}, []fleetEdit{fleetDrop("reviewed")}},
		{
			"review after publication",
			[]string{fanoutCombinedCheck},
			[]fleetEdit{fleetMove("reviewed", "publication", true)},
		},
		{"repeated approval", []string{fanoutCombinedCheck}, []fleetEdit{fleetRepeat("reviewed")}},
		{
			"different reviewed commit",
			[]string{fanoutCombinedCheck},
			set("combined", func(f *fanoutFact) { f.Commit = fanoutCommit("6") }),
		},
		{"no combined check", []string{fanoutCombinedCheck}, []fleetEdit{fleetDrop("combined")}},
		{"a dependent's test absent from the release", []string{fanoutCombinedCheck},
			set("combined", func(f *fanoutFact) { f.Passed = []string{"TestGreeting", "TestFormal"} })},
		{"checked before the publication", []string{fanoutCombinedCheck}, []fleetEdit{
			fleetMove("combined", "publication", false),
		}},
		{"the combined check failed", []string{fanoutCombinedCheck}, event("combined", failed)},
		{"claimed by a participant", []string{fanoutCombinedCheck},
			event("combined", func(e *journeys.Event) { e.Source = "peer" })},
	}
	for _, f := range slices.Concat(prerequisite, overlap, conflict, resolution, combined) {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			inspectionFails(t, fanoutRequired(), fanoutChecks(fanoutEdited(t, f.edits...)), f.fails)
		})
	}
}

// The reviewer must see one distinct red and green per task. A successful run
// cannot answer another task, even if both dependents started at the same base.
func TestFanoutReceipts(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i, test := range fanoutTests() {
		base, commit := fanoutCommit("0"), fanoutCommit(fmt.Sprint(i+1))
		argv, err := json.Marshal(fanoutArgv(test))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "\nT%d Task\nTask base %s, candidate %s\nCommand: %s (limit 300s)\n", i+1, base, commit, argv)
		fmt.Fprintf(&b, "red receipt %032d at %s: exit 1, ran\n--- FAIL: %s (0.00s)\n", 2*i+1, base, test)
		fmt.Fprintf(&b, "green receipt %032d at %s: exit 0, ran\n--- PASS: %s (0.00s)\n", 2*i+2, commit, test)
	}
	b.WriteString("Reproduction R1 at check (overlay q), exit 1, stdout --- FAIL: TestGreeting")
	valid := b.String()
	if !fanoutReceipts(valid) {
		t.Fatal("refused complete evidence")
	}
	for _, change := range [][2]string{
		{"--- FAIL: TestBrief", "[no tests to run]"},
		{"--- PASS: TestFormal", "--- PASS: TestBrief"},
		{"^TestBrief$", "^TestFormal$"},
		{fmt.Sprintf("%032d", 6), fmt.Sprintf("%032d", 4)},
		{"at " + fanoutCommit("2"), "at " + fanoutCommit("3")},
		{"exit 0,", "exit 1,"},
		{"Reproduction R1", "Other"},
	} {
		if fanoutReceipts(strings.Replace(valid, change[0], change[1], 1)) {
			t.Errorf("accepted %q replaced by %q", change[0], change[1])
		}
	}
}
