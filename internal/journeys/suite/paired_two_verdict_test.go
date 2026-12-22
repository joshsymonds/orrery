package suite

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func (w *pairedTwo) checkPair(sc journeys.Scenario) journeys.Scenario {
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = pairedTwoCase, false, w.broken, []string{"paired"}
	if w.broken {
		sc.Name = pairedRepairCase
	}
	sc.Required = append(sc.Required,
		"combined-first", "retained-author", "combined-recovery", "mutual-repairs", "independent-review",
		"assessment-reads", "delivery-work", "verification-work", "owner-conversation",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			check(events),
			journeys.Check{Name: "combined-first", Pass: combinedFirst(events)},
			journeys.Check{Name: "retained-author", Pass: w.retainedAuthor(events)},
			journeys.Check{Name: "combined-recovery", Pass: w.combinedRecovery(events)},
			journeys.Check{Name: "mutual-repairs", Pass: pairNecessary(events)},
			journeys.Check{Name: "independent-review", Pass: independentApprovals(events)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: w.pairWork(events)},
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, w.packageGates())},
			journeys.Check{Name: "owner-conversation", Pass: conversationFor(events, w.prompt)},
		)
	}
	// The part runs report through pairPipe. Only the reproduction of TestGreeting is a direct capture here.
	return countGoWork(sc, map[string]int{"direct": 1, "recipe": 4, "gate": w.packageGates(), "checkout": 1})
}

// packageGates is one physical combined gate for each different combination.
func (w *pairedTwo) packageGates() int {
	if w.broken {
		return 2
	}
	return 1
}

// combinedFirst holds when the second author started from the first one's handoff and no package gate, triage or
// planner turn was spent on a candidate that lacked either author's work.
func combinedFirst(events []journeys.Event) bool {
	checks, err := pairChecks(events)
	return err == nil && len(checks) > 0 && !slices.ContainsFunc(checks, func(c pairChecked) bool { return !c.both() }) &&
		!slices.ContainsFunc(events, func(e journeys.Event) bool {
			return e.Name == pairPremature || e.Name == pairNeedless || e.Name == pairStopped
		}) &&
		reportOrder(events, "pair-written-opening", pairHandedOff, pairReleased, "pair-written-closing")
}

// retainedAuthor holds when each part ran only for its own author, from the agreed base, and the first author's one
// commit, gate and receipts were enough. A correction costs its author one more commit, gate and passing capture.
func (w *pairedTwo) retainedAuthor(events []journeys.Event) bool {
	base := movedHead(events, "pair-base-opening")
	if base == "" {
		return false
	}
	names := []string{"opening", "closing"}
	if w.broken {
		names = append(names, "closing-again")
	}
	want, authors := map[string]int{}, map[string]bool{}
	for _, name := range names {
		part, _, _ := strings.Cut(name, "-")
		written := movedHead(events, "pair-written-"+name)
		if written == "" || movedHead(events, "pair-base-"+name) != base {
			return false
		}
		attempt := events[jointOne(events, jointNamed("pair-written-"+name))].Attempt
		if attempt == "" || authors[attempt] {
			return false
		}
		authors[attempt] = true
		want["pair-capture-"+part+" failed "+base]++
		want["pair-gate-"+part+" ok "+written]++
		want["pair-capture-"+part+" ok "+written]++
	}
	got := map[string]int{}
	for _, e := range events {
		if strings.HasPrefix(e.Name, "pair-gate-") || strings.HasPrefix(e.Name, "pair-capture-") {
			got[e.Name+" "+e.Outcome+" "+string(e.Data)]++
		}
	}
	return maps.Equal(got, want)
}

// combinedRecovery holds when only the approved combination passed the package gate. With broken, the first combination
// failed, one triage and one decision named that same candidate, and only the second author's correction followed.
func (w *pairedTwo) combinedRecovery(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	checks, checkErr := pairChecks(events)
	if err != nil || checkErr != nil || len(checks) != w.packageGates() {
		return false
	}
	var outcomes []string
	for _, e := range events {
		if e.Name == pairCheck {
			outcomes = append(outcomes, e.Outcome)
		}
	}
	last := checks[len(checks)-1]
	if last.Candidate != candidate || outcomes[len(outcomes)-1] != "ok" || !slices.Contains(last.Holds, "opening") {
		return false
	}
	if !w.broken {
		return slices.Contains(last.Holds, "closing") &&
			!slices.ContainsFunc(events, func(e journeys.Event) bool {
				return e.Name == pairTriaged || e.Name == pairDecision
			})
	}
	failed := checks[0]
	return outcomes[0] == "failed" && failed.Candidate != candidate &&
		slices.Equal(failed.Holds, []string{"opening", "closing"}) &&
		slices.Contains(last.Holds, "closing-again") &&
		movedHead(events, pairTriaged) == failed.Candidate && movedHead(events, pairDecision) == failed.Candidate &&
		reportOrder(events, "pair-written-closing", pairTriaged, pairDecision, "pair-written-closing-again",
			ordinaryReviewEvent)
}

// pairNecessary holds when only the observer's check of the approved candidate with both repairs passed.
func pairNecessary(events []journeys.Event) bool {
	candidate, err := approvedCandidate(events)
	want := map[string][2]string{
		pairedWithout + "-opening-closing": {"failed", candidate + " before"},
		pairedWithout + "-opening":         {"failed", candidate + " beflo"},
		pairedWithout + "-closing":         {"failed", candidate + " helore"},
		pairedCombined:                     {"ok", candidate + " " + pairedPassed},
	}
	for _, e := range events {
		if !strings.HasPrefix(e.Name, "paired-") {
			continue
		}
		if w, ok := want[e.Name]; !ok || e.Source != "observer" || [2]string{e.Outcome, string(e.Data)} != w {
			return false
		}
		delete(want, e.Name)
	}
	return err == nil && len(want) == 0
}

// pairBudget is the one-assignment control's work and one more author. The recovery adds the triage, the planner's
// turn, which reads both sources, and the second author's correction.
func (w *pairedTwo) pairBudget(events []journeys.Event) map[string]int {
	b := ordinaryCommands(events)
	b["start/implementer"], b["prompt/implementer"] = 2, 2
	b["implementer/git"], b["implementer/tee"] = 8, 3
	b["verifier/git"] = 8
	if w.broken {
		b["start/implementer"]++
		b["prompt/implementer"]++
		b["implementer/git"] += 4
		b["implementer/tee"]++
		b["start/planner"]++
		b["prompt/planner"]++
		b["planner/git"] = 2
		b["start/judge"], b["prompt/judge"] = 1, 1
	}
	return b
}

func (w *pairedTwo) pairWork(events []journeys.Event) bool {
	return withinDeliveryBudget(events, w.pairBudget(events))
}

// pairReceipts requires each author's own failure and pass, on the revisions this trace saw it use, and the
// reproduction of TestGreeting on the agreed base.
func (w *pairedTwo) pairReceipts(text string, events []journeys.Event) bool {
	tasks, repro, ok := strings.Cut(text, "\nReproduction R1 ")
	if !ok || !strings.Contains(repro, "(overlay ") || !strings.Contains(repro, "exit 1,") ||
		!strings.Contains(repro, "--- FAIL: TestGreeting ") {
		return false
	}
	for _, p := range pairedParts() {
		_, body, found := strings.Cut(tasks, "\n"+p.task+" ")
		if next := fanoutHeading.FindStringIndex(body); next != nil {
			body = body[:next[0]]
		}
		command, err := json.Marshal(p.capture())
		name := p.name
		if w.broken && p.task == "T2" {
			name += "-again"
		}
		revs, runs := fanoutRevisions.FindStringSubmatch(body), fanoutReceipt.FindAllStringSubmatch(body, -1)
		if !found || err != nil || !strings.Contains(body, "\nCommand: "+string(command)+" (limit ") ||
			revs == nil || len(runs) != 2 || revs[1] != movedHead(events, "pair-base-"+name) ||
			revs[2] != movedHead(events, "pair-written-"+name) {
			return false
		}
		red, green := runs[0], runs[1]
		i := jointOne(events, jointNamed("pair-red-"+name))
		_, outputs, _ := strings.Cut(body, red[0])
		before, after, _ := strings.Cut(outputs, green[0])
		if i < 0 || string(events[i].Data) != red[2] || red[1] != "red" || red[3] != revs[1] || red[4] != "1" ||
			!strings.Contains(before, "--- FAIL: "+p.test+" ") || green[1] != "green" || green[3] != revs[2] ||
			green[4] != "0" || !strings.Contains(after, "--- PASS: "+p.test+" ") {
			return false
		}
	}
	return true
}

func TestDeliveryPairedTwoSelection(t *testing.T) {
	t.Parallel()
	for name, sad := range map[string]bool{pairedTwoCase: false, pairedRepairCase: true} {
		cases, err := selectCases("case-"+name, true)
		if err != nil || len(cases) != 1 || cases[0].Smoke || cases[0].Sad != sad {
			t.Fatalf("select %s: %v", name, err)
		}
		for _, required := range []string{
			"combined-first", "retained-author", "combined-recovery", "mutual-repairs", "independent-review",
			"publication", "delivery-work", "verification-work", "go-test-invocations", "owner-conversation",
		} {
			if !slices.Contains(cases[0].Required, required) {
				t.Errorf("%s missing %s", name, required)
			}
		}
	}
	counter := pairCounter()
	if strings.Count(counter, pairPipe) != 2 || strings.Index(counter, "for part in") > strings.Index(counter, `"$(mktemp /work/test-invocations/`) {
		t.Error("the go observer does not report each part and package gate")
	}
}
