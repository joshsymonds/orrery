package suite

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
)

// The release reviewer must see the same immutable failures the writers
// received and the passing results on their actual commits, even after boot.
func (v reportVariant) reportReceipts(text string, events []journeys.Event) bool {
	tasks, repro, ok := strings.Cut(text, "\nReproduction R1 ")
	if !ok || strings.Count(text, "\nReproduction ") != 1 || !strings.Contains(repro, "(overlay ") ||
		!strings.Contains(repro, "exit 1,") ||
		!strings.Contains(repro, "--- FAIL: TestGreeting ") {
		return false
	}
	seen := map[string]bool{}
	for _, r := range v.assignments() {
		_, body, ok := strings.Cut(tasks, "\n"+r.id+" ")
		if !ok {
			return false
		}
		if next := fanoutHeading.FindStringIndex(body); next != nil {
			body = body[:next[0]]
		}
		revs := fanoutRevisions.FindStringSubmatch(body)
		pair := fanoutReceipt.FindAllStringSubmatch(body, -1)
		command, err := json.Marshal(r.assignment().Evidence.Capture)
		if err != nil || !strings.Contains(body, "\nCommand: "+string(command)+" (limit ") || revs == nil ||
			len(pair) != 2 ||
			revs[1] != movedHead(events, "base-"+r.id) ||
			revs[2] != movedHead(events, "written-"+r.id) {
			return false
		}
		red, green := pair[0], pair[1]
		i := jointOne(events, jointNamed("red-"+r.id))
		if i < 0 || string(events[i].Data) != red[2] {
			return false
		}
		for _, run := range pair {
			if seen[run[2]] {
				return false
			}
			seen[run[2]] = true
		}
		_, out, _ := strings.Cut(body, red[0])
		before, after, _ := strings.Cut(out, green[0])
		if red[1] != "red" || red[3] != revs[1] || red[4] != "1" ||
			!strings.Contains(before, "--- FAIL: "+r.test+" ") ||
			green[1] != "green" ||
			green[3] != revs[2] ||
			green[4] != "0" ||
			!strings.Contains(after, "--- PASS: "+r.test+" ") {
			return false
		}
	}
	return true
}

func (v reportVariant) reportReview(
	events []journeys.Event,
) func(witness.Call, ordinaryBrief) ([]ordinaryChallenge, error) {
	return func(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
		if b.Origin == "" || b.AgreementBase != b.Origin || b.Target == "" || len(b.Steps) == 0 ||
			!v.reportReceipts(b.BeforeAfter, events) {
			return nil, errors.New("incomplete report review")
		}
		for _, s := range b.Steps {
			if s.Target == "" || s.Undo == "" {
				return nil, errors.New("missing rollback")
			}
		}
		if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
			return nil, err
		}
		diff, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
		if err != nil {
			return nil, err
		}
		want := map[string]string{}
		for _, r := range v.assignments() {
			want[r.files()[0]] = "package main\n\n" + r.source + "\n"
			want[r.files()[1]] = r.testSource()
		}
		paths := slices.Sorted(maps.Keys(want))
		if string(diff) != strings.Join(paths, "\n")+"\n" {
			return nil, errors.New("unexpected scope")
		}
		for _, path := range paths {
			got, err := call(nil, "git", "show", b.Candidate+":"+path)
			if err != nil || string(got) != want[path] {
				return nil, errors.New("unexpected report implementation")
			}
		}
		return append([]ordinaryChallenge{
			{
				Source:    "agreement",
				Duty:      "conformance",
				Challenge: "Are both reports and the greeting wired to the renderer?",
				Finding:   "Checked the committed implementations and examples at " + b.Candidate,
			},
			{
				Source:    "risk",
				Duty:      "security",
				Challenge: "Were the gates or deployment changed?",
				Finding:   "Only the five Go files and their tests changed.",
			},
			{
				Source:    "risk",
				Duty:      "performance",
				Challenge: "Do retries cause duplicate work?",
				Finding:   "One pass deduplicates entries and the test challenges redelivery.",
			},
			{
				Source:    "before-after",
				Duty:      "assurance",
				Challenge: "Were failures preserved?",
				Finding:   "Five distinct red and green pairs match the commands and commits. The original greeting fails reproduction.",
			},
			{
				Source:    "destination",
				Duty:      "release",
				Challenge: "Can both steps be undone?",
				Finding:   "The candidate fast-forwards the agreed base and both steps declare undo.",
			},
		}, ordinarySkips(paths, b)...), nil
	}
}

func (w *detour) admissions(t *turn) error {
	for _, check := range []struct {
		name string
		argv []string
		n    int
	}{
		{"gate", []string{gateCheckScript}, w.gates()}, {"reproduction", fanoutArgv("TestGreeting"), 5}, {"baseline", fanoutArgv("TestAccounting"), 1},
	} {
		if err := w.checkGrants(t, check.name, check.argv, check.n); err != nil {
			return err
		}
	}
	for _, r := range w.assignments() {
		if err := w.checkGrants(t, r.file, r.assignment().Evidence.Capture, 2); err != nil {
			return err
		}
	}
	moveFact(t, "reports-admitted", "")
	return nil
}

func (w *detour) checkGrants(t *turn, name string, argv []string, n int) error {
	runs, err := gateMetrics(t, w.rt.Repo, argv)
	if err != nil || len(runs) != n {
		t.rec.Emit(
			journeys.Event{
				Source:  "observer",
				Kind:    journeys.Proof,
				Name:    "admissions-" + name,
				Outcome: fmt.Sprintf("got-%d-want-%d", len(runs), n),
			},
		)
		return errors.New("incomplete command admissions")
	}
	for _, r := range runs {
		if !r.Granted || r.Ruled {
			return errors.New("missing grant or unexpected ruling")
		}
	}
	return nil
}

// reportBudget is the work each variant's deterministic participants cause.
func (v reportVariant) reportBudget() map[string]int {
	// Eight command_metrics queries plus proposal and combined judgment.
	// T1's blocked writer reads its checkout twice and takes one ruling.
	b := map[string]int{
		"start/director":           1,
		"prompt/director":          2,
		"director/orrery":          35,
		"director/tee":             1,
		"event/director/combined":  1,
		"start/planner":            3,
		"prompt/planner":           3,
		"start/implementer":        6,
		"prompt/implementer":       6,
		"implementer/git":          26,
		"implementer/tee":          10,
		"start/verifier":           1,
		"prompt/verifier":          1,
		"verifier/git":             12,
		"verifier/orrery":          17,
		"reviewer/ordinary-review": 1,
		"gate/gate-observation":    1,
		"gate/package-gate":        v.gates(),
		"gate/recipe-discovery":    12,
		"gate/recipe-run":          4,
	}
	switch v {
	case detourHappy, detourLong, detourRestart, detourStalled, detourStalledAll:
		// No additional writer commands.
	case detourRequired, detourDailyRequired:
		b["implementer/git"] += 2
	case detourRepairs:
		// Each rejection costs one gate, one read-only triage and one more
		// turn of the same writer, which edits and commits accounting.go.
		b["prompt/implementer"] += sessionRepairs
		b["implementer/git"] += 4 * sessionRepairs
		b["implementer/tee"] += sessionRepairs
		b["start/judge"], b["prompt/judge"], b["judge/git"] = sessionRepairs, sessionRepairs, sessionRepairs
	}
	return b
}

func (v reportVariant) reportWork(events []journeys.Event) bool {
	b := v.reportBudget()
	if !ordinaryAssessmentWork(events) {
		return false
	}
	// Two assessment requests in one response save exactly one proof_get.
	if slices.ContainsFunc(
		events,
		func(e journeys.Event) bool { return e.Name == "assessment-page" && e.Outcome == "pair" },
	) {
		b["director/orrery"]--
	}
	wantActions := 2 // The ruling on T1 and its split.
	if v.ledgerRequired() {
		wantActions++
	}
	got := map[string]int{}
	var decisions, actions int
	for _, e := range events {
		if k := commissionKey(e); k != "" {
			got[k]++
		}
		if e.Source == "owner" && e.Name == "planner-decision" {
			decisions++
		}
		if e.Source == "owner" && e.Name == "change-decision" && e.Outcome == "orreryd" {
			actions++
		}
	}
	return decisions == 2 && actions == wantActions && repairAttempts(v.singleTurns(events)) &&
		commissionAttribution(events) &&
		maps.Equal(got, b)
}

func reportOrder(events []journeys.Event, names ...string) bool {
	last := -1
	for _, name := range names {
		i := jointOne(events, jointNamed(name))
		if i <= last {
			return false
		}
		last = i
	}
	return true
}

func (v reportVariant) reportsOverlap(events []journeys.Event) bool {
	if !reportOrder(events, "repair-held", "written-T5", "writing-T2", "written-T2", "composed-T2", "repair-released") {
		return false
	}
	held := events[jointOne(events, jointNamed("repair-held"))]
	released := events[jointOne(events, jointNamed("repair-released"))]
	for _, e := range []journeys.Event{held, released} {
		if e.Source != "peer" || e.Kind != journeys.Barrier || e.Role != "implementer" || e.Attempt == "" ||
			e.Attempt != held.Attempt {
			return false
		}
	}
	if held.Phase != "hold" || released.Phase != "met" {
		return false
	}
	ids := []string{"T2"}
	if !v.ledgerRequired() {
		if !reportOrder(events, "written-T5", "writing-T3", "written-T2") ||
			!reportOrder(events, "writing-T2", "written-T3", "composed-T3", "repair-released") ||
			!reportOrder(events, "writing-T3", "written-T3") ||
			!reportOrder(events, "composed-T2", "composed-T3") {
			return false
		}
		ids = append(ids, "T3")
	}
	seen := map[string]bool{held.Attempt: true}
	for _, id := range ids {
		start := events[jointOne(events, jointNamed("writing-"+id))]
		end := events[jointOne(events, jointNamed("written-"+id))]
		gate := events[jointOne(events, jointNamed("composed-"+id))]
		if gate.Source != "observer" || gate.Kind != journeys.Barrier || gate.Phase != "met" ||
			start.Role != "implementer" || end.Role != "implementer" || start.Attempt == "" || seen[start.Attempt] ||
			end.Attempt != start.Attempt || movedHead(events, "written-"+id) == "" ||
			movedHead(events, "writing-"+id) != movedHead(events, "writing-T2") {
			return false
		}
		seen[start.Attempt] = true
	}
	return movedHead(events, "writing-T2") != ""
}

func (w *detour) checkReports(sc journeys.Scenario) journeys.Scenario {
	sc.Required = append(
		sc.Required,
		"demonstrated-behaviors",
		"recovery-progress",
		"report-overlap",
		"accounting-consumer",
		"independent-review",
		"assessment-reads",
		"delivery-work",
		"verification-work",
		"owner-conversation",
	)
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		return append(
			check(events),
			journeys.Check{Name: "demonstrated-behaviors", Pass: w.demonstratedBehaviors(events)},
			journeys.Check{Name: "recovery-progress", Pass: blockageRecovered(events, "repair-held")},
			journeys.Check{Name: "report-overlap", Pass: w.reportsOverlap(events)},
			journeys.Check{
				Name: "accounting-consumer",
				Pass: reportOrder(events, "repair-released", "written-T6", "base-T4", "writing-T4", "written-T4"),
			},
			journeys.Check{
				Name: "independent-review",
				Pass: independentApprovals(events) &&
					reportOrder(
						events,
						"written-T4",
						ordinaryReviewEvent,
						"publication",
						"reports-verified",
						"combined",
					),
			},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "delivery-work", Pass: w.reportWork(events)},
			journeys.Check{
				Name: "verification-work",
				Pass: ordinaryProofWorkForGates(events, w.gates()) &&
					jointOne(events, jointNamed("reports-admitted")) >= 0,
			},
			journeys.Check{Name: "owner-conversation", Pass: conversationFor(events, w.prompt)},
		)
	}
	if w.reportVariant != detourHappy {
		kind := strings.TrimPrefix(sc.Name, "delivery-")
		sc.Required = append(sc.Required, kind)
		ordinary := sc.Verdict
		sc.Verdict = func(events []journeys.Event) []journeys.Check {
			return append(ordinary(events), journeys.Check{Name: kind, Pass: w.control(events)})
		}
	}
	requireWardenWork(&sc)
	return countGoWork(sc, w.goTests())
}

// goTests counts the go test processes each variant runs. Only gates grow
// with rejected repairs. Every task keeps its one red and one green capture.
func (v reportVariant) goTests() map[string]int {
	return map[string]int{
		"direct": 5, "recipe": 4, "gate": v.gates(), "checkout": 1, "accounting-base": 1, "greeting-capture": 2,
		"daily-capture": 2, "weekly-capture": 2, "report-capture": 2, "accounting-capture": 2,
	}
}

func (v reportVariant) control(events []journeys.Event) bool {
	switch v {
	case detourRequired, detourDailyRequired:
		return reportOrder(
			events,
			"written-T6",
			"base-T3",
			"writing-T3",
			"written-T3",
			"composed-T3",
			"base-T4",
			ordinaryReviewEvent,
		)
	case detourRestart:
		if !reportOrder(events, "red-T5", "before-restart", "after-restart", "written-T5", "writing-T2") ||
			!reportOrder(events, "red-T6", "before-restart", "after-restart", "written-T6", ordinaryReviewEvent) {
			return false
		}
		var phases []string
		for _, e := range events[jointOne(events, jointNamed("before-restart")):jointOne(events, jointNamed("after-restart"))] {
			if e.Source == "fixture" && e.Kind == journeys.Process && e.Name == "daemon" {
				if e.Phase == "exit" && e.Outcome != "killed" {
					return false
				}
				phases = append(phases, e.Phase)
			}
		}
		return slices.Equal(phases, []string{"exit", "start", "ready"})
	case detourRepairs:
		return repairsObserved(events)
	case detourLong:
		return reportOrder(events, "written-T6", ordinaryReviewEvent, "all-histories", "combined") &&
			movedHead(
				events,
				"all-histories",
			) != "" && movedHead(events, "all-histories") == movedHead(events, "reports-verified")
	default:
		return false
	}
}
