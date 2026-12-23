package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// destinationBudget is the commission's own work and what the outage adds: the planner's one decision, four Director
// turns, and the authority the resumed attempt needs before its step may run, which is one independent review of both
// release obligations, each measured again.
func destinationBudget(events []journeys.Event) map[string]int {
	b := commissionBudget(commissionCLI, events)
	b["start/planner"]++
	b["prompt/planner"]++
	// The Director is told of the stop, the wait and the resume, and the owner says the worker is back.
	b["prompt/director"] += 4
	// The refused judgment makes four calls, and the resume one.
	b["director/orrery"] += 5
	b["start/verifier"]++
	b["prompt/verifier"]++
	b["reviewer/"+destinationReviewed]++
	b["verifier/git"] += 7
	b["verifier/orrery"] += 18
	b["gate/recipe-run"] += len(ordinaryObligations())
	b["gate/recipe-discovery"] += 4
	return b
}

func destinationWork(events []journeys.Event) bool {
	got := map[string]int{}
	for _, e := range events {
		if key := commissionKey(e); key != "" {
			got[key]++
		}
	}
	return maps.Equal(got, destinationBudget(events))
}

// destinationTests requires the commission's test processes and the two recipes of the resumed attempt.
func destinationTests(events []journeys.Event) bool {
	got := map[string]int{}
	for _, e := range events {
		if e.Source == "go-tests" && e.Kind == journeys.Command {
			got[e.Name]++
		}
	}
	return maps.Equal(got, map[string]int{"direct": 3, "recipe": 13, "coverage": 2, "changed": 1})
}

// destinationFacts are the observations of the outage and the activation in the only order that shows a recovery.
func destinationFacts() []string {
	return []string{
		destinationOffline, "publication-restart", destinationStopped, destinationQueued, destinationRefused,
		destinationReconnected, destinationResumed, destinationTold, destinationReviewed,
		"controller-active", "workers-active", "combined", "fulfilled",
	}
}

func destinationOrdered(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	if err != nil {
		return false
	}
	var got []string
	for _, e := range events {
		if !slices.Contains(destinationFacts(), e.Name) {
			continue
		}
		var pass bool
		switch e.Name {
		case "combined":
			pass = e.Source == "director"
		case destinationReviewed:
			var r ordinaryReviewed
			pass = e.Source == "reviewer" && e.Outcome == ordinaryApproved && json.Unmarshal(e.Data, &r) == nil &&
				r.Candidate == candidate && len(r.Blocking) == 0
			slices.Sort(r.Claims)
			pass = pass && slices.Equal(r.Claims, ordinaryObligations())
		case destinationOffline:
			// The worker went offline while the agreement's base was all that existed.
			pass = e.Source == "observer" && e.Outcome == "ok" && string(e.Data) != candidate
		default:
			pass = e.Source == "observer" && e.Outcome == "ok" && string(e.Data) == candidate
		}
		if !pass {
			return false
		}
		got = append(got, e.Name)
	}
	return slices.Equal(got, destinationFacts())
}

// destinationRecorded requires one passed run of each step, and of the workers' step one failed run before it, all at
// the candidate. Only that step ran in the resumed attempt.
func destinationRecorded(events []journeys.Event) bool {
	var out published
	i := jointOne(events, jointNamed(destinationRecord))
	candidate, err := approvedCandidate(events)
	if i < 0 || err != nil || events[i].Source != "observer" || json.Unmarshal(events[i].Data, &out) != nil ||
		out.Candidate != candidate || len(out.Runs) == 0 {
		return false
	}
	first := out.Runs[0].Attempt
	return slices.Equal(out.Runs, destinationReleaseRuns(first, candidate)) &&
		slices.Equal(out.Steps, slices.Repeat([]string{"passed"}, destinationStep))
}

func destinationReleaseRuns(attempt int64, candidate string) []publishedRun {
	runs := make([]publishedRun, 0, destinationStep+1)
	for position := int64(1); position <= destinationStep; position++ {
		runs = append(runs, publishedRun{position, attempt, position != destinationStep, candidate})
	}
	return append(runs, publishedRun{destinationStep, attempt + 1, true, candidate})
}

func TestDestinationSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-"+destinationName, true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("select the case: %v", err)
	}
	sc := cases[0]
	if sc.Smoke || !slices.Equal(sc.Groups, []string{"delivery-fulfillment"}) {
		t.Errorf("selected with smoke %v in %v", sc.Smoke, sc.Groups)
	}
	for _, name := range []string{
		destinationOrder, destinationRecord, "workers-active", "fulfilled", "delivery-work", "go-test-invocations",
	} {
		if !slices.Contains(sc.Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

// destinationTrace holds the approval and every fact of a recovered outage.
func destinationTrace(t *testing.T) []journeys.Event {
	t.Helper()
	review, err := json.Marshal(ordinaryReviewed{Candidate: wakeCandidate, Claims: ordinaryObligations()})
	if err != nil {
		t.Fatal(err)
	}
	approval := journeys.Event{
		Source: "reviewer", Kind: journeys.Proof, Name: ordinaryReviewEvent, Role: "verifier",
		Outcome: ordinaryApproved, Data: review,
	}
	events := make([]journeys.Event, 0, 1+len(destinationFacts()))
	events = append(events, approval)
	for _, name := range destinationFacts() {
		e := wakeFact(name, wakeCandidate)
		switch name {
		case destinationOffline:
			e.Data = []byte(strings.Repeat("0", len(wakeCandidate)))
		case destinationReviewed:
			e = approval
			e.Name = name
		case "combined":
			e = journeys.Event{Source: "director", Kind: journeys.Protocol, Name: name}
		}
		events = append(events, e)
	}
	return events
}

func TestDestinationOrder(t *testing.T) {
	t.Parallel()
	events := destinationTrace(t)
	if !destinationOrdered(events) {
		t.Fatal("rejected a recovered outage")
	}
	for i := 1; i < len(events); i++ {
		if destinationOrdered(slices.Delete(slices.Clone(events), i, i+1)) {
			t.Errorf("accepted a delivery without %s", events[i].Name)
		}
		if destinationOrdered(slices.Insert(slices.Clone(events), i, events[i])) {
			t.Errorf("accepted %s twice", events[i].Name)
		}
		if i > 1 {
			swapped := slices.Clone(events)
			swapped[i-1], swapped[i] = swapped[i], swapped[i-1]
			if destinationOrdered(swapped) {
				t.Errorf("accepted %s before %s", events[i].Name, events[i-1].Name)
			}
		}
		forged := slices.Clone(events)
		forged[i].Source = "participant"
		if destinationOrdered(forged) {
			t.Errorf("accepted %s from a participant", events[i].Name)
		}
		if name := events[i].Name; name != "combined" && name != destinationOffline {
			other := slices.Clone(events)
			other[i].Data = []byte(strings.Repeat("0", len(wakeCandidate)))
			if destinationOrdered(other) {
				t.Errorf("accepted %s of another revision", name)
			}
		}
	}
}

func TestDestinationReleaseRecord(t *testing.T) {
	t.Parallel()
	accepts := func(change func(*published)) bool {
		out := published{
			Candidate: wakeCandidate, Runs: destinationReleaseRuns(0, wakeCandidate),
			Steps: slices.Repeat([]string{"passed"}, destinationStep),
		}
		change(&out)
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return destinationRecorded(append(destinationTrace(t), wakeFact(destinationRecord, string(data))))
	}
	if !accepts(func(*published) {}) {
		t.Fatal("rejected the recovered release")
	}
	for name, change := range map[string]func(*published){
		"no failed observation":  func(p *published) { p.Runs = slices.Delete(p.Runs, 4, 5) },
		"a queued update passed": func(p *published) { p.Runs[4].Passed = true },
		"no second observation":  func(p *published) { p.Runs = p.Runs[:5] },
		"another publication": func(p *published) {
			p.Runs = append(p.Runs, publishedRun{1, 1, true, wakeCandidate})
		},
		"the same attempt":     func(p *published) { p.Runs[5].Attempt = 0 },
		"another revision":     func(p *published) { p.Runs[5].Head = strings.Repeat("0", 40) },
		"a step still stopped": func(p *published) { p.Steps[4] = "failed" },
	} {
		if accepts(change) {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestDestinationWork(t *testing.T) {
	t.Parallel()
	var events []journeys.Event
	for key, n := range destinationBudget(nil) {
		for range n {
			events = append(events, budgetExample(key))
		}
	}
	if !destinationWork(events) {
		t.Fatal("rejected the outage's own work")
	}
	if commissionWork(commissionCLI, events) {
		t.Error("the outage cost nothing")
	}
	for _, key := range []string{
		"start/planner", "prompt/director", "start/verifier", "gate/recipe-run", "gate/recipe-discovery",
		"gate/package-gate", "reviewer/" + destinationReviewed,
	} {
		extra := budgetExample(key)
		if destinationWork(append(slices.Clone(events), extra)) {
			t.Errorf("accepted another %s", key)
		}
		i := slices.IndexFunc(events, func(e journeys.Event) bool { return commissionKey(e) == key })
		if i < 0 || destinationWork(slices.Delete(slices.Clone(events), i, i+1)) {
			t.Errorf("accepted one %s fewer", key)
		}
	}
}

// An offline worker's update must never satisfy the deployment order that the uninterrupted commission requires.
func TestDestinationNeedsItsRecheck(t *testing.T) {
	t.Parallel()
	const log = "pin check rev\npin run rev\npin settled rev\npin check rev\n" +
		"controller check rev\ncontroller run rev\ncontroller check rev\n" +
		"workers check rev\nworkers run rev\nworkers check rev\n"
	recheck := destinationCheck + " rev\n"
	for extra, want := range map[string]bool{
		"": false, recheck: true, recheck + recheck: false, "workers run rev\n" + recheck: false,
	} {
		if deploymentOrder([]byte(log+extra), "rev", destinationCheck) != want {
			t.Errorf("wrong result for a release ending in %q", extra)
		}
	}
	if deploymentOrder([]byte(log+recheck), "rev") {
		t.Error("the uninterrupted commission accepted a recheck")
	}
}

func TestDestinationQueue(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-queued", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("missing queued release: %v", err)
	}
	for _, name := range []string{"undetermined", "queue-receipt", "delivery-work", "assessment-reads"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}
