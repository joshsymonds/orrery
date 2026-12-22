package suite

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestRegressionSelected(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-"+regressionCase, true)
	if err != nil || len(cases) != 1 || cases[0].Smoke || !cases[0].Sad {
		t.Fatalf("select %s: %v", regressionCase, err)
	}
	for _, name := range []string{
		"sound-contributions", "interaction-found", "correction-regressed", "review-interrupted", "settled-once",
		"attributed-histories", "corrected-release", "publication", "go-test-invocations",
		"delivery-work", "verification-work", "assessment-reads", "owner-conversation",
	} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

// regressionExample is a complete run's facts. Tests change one before it becomes events.
type regressionExample struct {
	runs      map[string]*regressionRun
	reviews   []*regressionVerdict
	reviewers []string
	plans     []string
	restarted bool
	confirmed string
	closed    string
	approved  string
	record    regressionRecord
}

func regressionCommit(digit string) string { return strings.Repeat(digit, 40) }

func newRegressionExample() *regressionExample {
	c1, c2, c3 := regressionCommit("1"), regressionCommit("2"), regressionCommit("3")
	first := regressionFinding(c1, "standard output", "ready\nhello\n", findingHello)
	second := regressionFinding(c2, "standard error", "ready\n", "")
	run := func(of, commit, stdout, stderr string) *regressionRun {
		return &regressionRun{Of: of, Commit: commit, Stdout: stdout, Stderr: stderr, Green: true}
	}
	x := &regressionExample{
		runs: map[string]*regressionRun{
			"T1": run("T1", regressionCommit("a"), findingHello, ""),
			"T2": run("T2", regressionCommit("b"), "before\n", ""),
			"C1": run("candidate", c1, "ready\nhello\n", ""),
			"C2": run("candidate", c2, findingHello, "ready\n"),
			"C3": run("candidate", c3, findingHello, ""),
		},
		reviews: []*regressionVerdict{
			{Commit: c1, Claims: []string{first}}, {Commit: c2, Claims: []string{second}}, {Commit: c3},
		},
		reviewers: []string{"process-1", "process-3", "process-4"},
		plans:     []string{"contributions", "T3", "resume", "T4"},
		restarted: true, confirmed: c1, closed: c2, approved: c3,
		record: regressionRecord{
			Ledger: []*v1.EpicLedgerFinding{{
				Id: regressionFirst, Reviewer: regressionReviewer, Claim: first, Result: "confirmed", Step: "review-1",
				Closures: []*v1.EpicClosure{{Round: 1, Step: "closure-1", Result: "closed", Reason: "At " + c2}},
			}},
			Releases: []*v1.EpicReleaseRun{
				{
					Part:    "review",
					Attempt: 0,
					Step:    regressionReviewer,
					Head:    c2,
					End:     "engine_restarted",
					Reason:  regressionLost,
				},
				{
					Part:    "review",
					Attempt: 1,
					Step:    regressionReviewer,
					Head:    c2,
					End:     "gate_failed",
					Reason:  "refused: " + second,
				},
				{Part: "review", Attempt: 2, Step: regressionReviewer, Head: c3, End: "done", Passed: true},
			},
			Released: c3,
		},
	}
	for _, commit := range []string{c1, c2, c3} {
		x.record.Gates = append(x.record.Gates, commit+" 0")
	}
	for _, digit := range []string{"a", "b", "c", "d", "e"} {
		x.record.Gates = append(x.record.Gates, regressionCommit(digit)+" 0")
	}
	return x
}

func (x *regressionExample) events(t *testing.T) []journeys.Event {
	t.Helper()
	encode := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	fact := func(name, data string) journeys.Event {
		return journeys.Event{Source: "observer", Kind: journeys.Proof, Name: name, Outcome: "ok", Data: []byte(data)}
	}
	ran := func(of string) journeys.Event { return fact(regressionRan, string(encode(x.runs[of]))) }
	review := func(i int) journeys.Event {
		return journeys.Event{
			Source: "reviewer", Kind: journeys.Proof, Name: regressionReviewed, Role: regressionRole,
			Attempt: x.reviewers[i], Data: encode(x.reviews[i]),
		}
	}
	held := fact(regressionHeld, regressionCommit("2"))
	held.Attempt = "process-2"
	events := []journeys.Event{
		ran("T1"), ran("T2"), ran("C1"), review(0), fact(regressionConfirmed, x.confirmed),
		fact(regressionClosed, x.closed), held,
	}
	if x.restarted {
		for _, phase := range []string{"exit", "ready"} {
			events = append(events, journeys.Event{
				Source: "fixture", Kind: journeys.Process, Name: blockedDaemonName, Phase: phase,
			})
		}
	}
	events = append(events, ran("C2"), review(1), ran("C3"), review(2))
	for i := 3; i < len(x.reviews); i++ {
		events = append(events, review(i))
	}
	for _, plan := range x.plans {
		events = append(events, fact(regressionPlanned, plan))
	}
	return append(
		events,
		journeys.Event{
			Source:  "reviewer",
			Kind:    journeys.Proof,
			Name:    ordinaryReviewEvent,
			Role:    "verifier",
			Outcome: ordinaryApproved,
			Data:    encode(ordinaryReviewed{Candidate: x.approved, Claims: ordinaryObligations()}),
		},
		journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "publication", Outcome: "ok"},
		journeys.Event{
			Source:  "owner",
			Kind:    journeys.Protocol,
			Name:    regressionHistory,
			Outcome: "ok",
			Data:    encode(x.record),
		},
	)
}

// Each control changes one fact of an accepted run. The check named must refuse it.
func TestRegressionVerdict(t *testing.T) {
	t.Parallel()
	c1, c2 := regressionCommit("1"), regressionCommit("2")
	for name, tc := range map[string]struct {
		refuses string
		change  func(*regressionExample)
	}{
		"complete run":                {"", func(*regressionExample) {}},
		"contribution breaks tests":   {"sound-contributions", func(x *regressionExample) { x.runs["T2"].Green = false }},
		"contribution prints alone":   {"sound-contributions", func(x *regressionExample) { x.runs["T1"].Stdout = "ready\nhello\n" }},
		"no interaction":              {"interaction-found", func(x *regressionExample) { x.runs["C1"].Stdout = findingHello }},
		"gate catches interaction":    {"interaction-found", func(x *regressionExample) { x.runs["C1"].Green = false }},
		"finding confirmed elsewhere": {"interaction-found", func(x *regressionExample) { x.confirmed = c2 }},
		"closed at the old candidate": {"interaction-found", func(x *regressionExample) { x.closed = c1 }},
		"correction is clean":         {"correction-regressed", func(x *regressionExample) { x.runs["C2"].Stderr = "" }},
		"first claim raised again": {"correction-regressed", func(x *regressionExample) {
			x.reviews[1].Claims = x.reviews[0].Claims
		}},
		"no restart":           {"review-interrupted", func(x *regressionExample) { x.restarted = false }},
		"lost reviewer answer": {"review-interrupted", func(x *regressionExample) { x.reviewers[1] = "process-2" }},
		"second answer for one candidate": {"settled-once", func(x *regressionExample) {
			x.reviews, x.reviewers = append(x.reviews, x.reviews[1]), append(x.reviewers, "process-5")
		}},
		"gate repeated": {"settled-once", func(x *regressionExample) { x.record.Gates[7] = x.record.Gates[0] }},
		"gate failed":   {"settled-once", func(x *regressionExample) { x.record.Gates[2] = regressionCommit("3") + " 1" }},
		"planner asked twice": {"settled-once", func(x *regressionExample) {
			x.plans = append(x.plans, "resume")
		}},
		"first history deleted": {"attributed-histories", func(x *regressionExample) { x.record.Ledger = nil }},
		"first never closed":    {"attributed-histories", func(x *regressionExample) { x.record.Ledger[0].Closures = nil }},
		"first claim replaced": {"attributed-histories", func(x *regressionExample) {
			x.record.Ledger[0].Claim = x.reviews[1].Claims[0]
		}},
		"second history lost": {"attributed-histories", func(x *regressionExample) {
			x.record.Releases = slices.Delete(x.record.Releases, 1, 2)
		}},
		"second on another candidate": {"attributed-histories", func(x *regressionExample) {
			x.record.Releases[1].Head = c1
		}},
		"interruption credited": {"attributed-histories", func(x *regressionExample) {
			x.record.Releases[2].Passed, x.record.Releases[2].End = true, "engine_restarted"
		}},
		"old candidate credited": {"attributed-histories", func(x *regressionExample) { x.record.Releases[0].Passed = true }},
		"old candidate released": {"corrected-release", func(x *regressionExample) { x.approved, x.record.Released = c2, c2 }},
		"last still regressed":   {"corrected-release", func(x *regressionExample) { x.runs["C3"].Stderr = "ready\n" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newRegressionExample()
			tc.change(x)
			s := scanRegression(x.events(t))
			for _, c := range regressionChecks() {
				if got := c.pass(s); tc.refuses == "" && !got || tc.refuses == c.name && got {
					t.Errorf("%s = %v", c.name, got)
				}
			}
		})
	}
}
