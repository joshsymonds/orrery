package enginehost

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	comparisonFail = "--- FAIL: TestGreeting (0.00s)"
	comparisonPass = "--- PASS: TestGreeting (0.00s)"
	comparisonKeep = "--- PASS: TestFarewell (0.00s)"
)

// comparisonFixture reviews a defect pair and a preservation pair along with the two release claims.
func comparisonFixture(answer string) *releaseFixture {
	f := newReleaseFixture(answer)
	capture := func(id, stdout, stderr string, exit int) store.NodeCheck {
		return store.NodeCheck{
			ID: id, State: store.NodeEnded, Argv: []string{"private-argv"}, Stdout: stdout, Stderr: stderr, Exit: exit,
		}
	}
	claim := func(name string) *proof.ClaimExpectation {
		return &proof.ClaimExpectation{
			ItemDigest: "private-digest", Conclusion: name + " holds.", Assertion: name + " passes",
			Tests: []string{name},
		}
	}
	f.brief.Comparisons = []ReleaseComparison{
		{
			Task: "greet", Slot: 1, Basis: proof.Defect, Claim: claim("TestGreeting"),
			Before: capture("before-greet", "raw-before-report\n"+comparisonFail, "exit status 1", 1),
			After:  capture("after-greet", comparisonPass, "raw-after-report", 0),
		},
		{
			Task: "keep", Slot: 2, Basis: proof.Preservation, Claim: claim("TestFarewell"),
			Before: capture("before-keep", comparisonKeep, "", 0),
			After:  capture("after-keep", comparisonKeep, "", 0),
		},
	}
	return f
}

func comparisonAnswer(t *testing.T, edit func(map[string]any, []map[string]any)) string {
	t.Helper()
	return editRelease(t, func(a map[string]any) {
		rows := []map[string]any{
			{
				"index": 1, "before": comparisonFail, "after": comparisonPass, "holds": true,
				"reason": "The greeting was missing and now prints", "uncertainties": []string{},
			},
			{
				"index": 2, "before": comparisonKeep, "after": comparisonKeep, "holds": true,
				"reason": "The farewell is untouched", "uncertainties": []string{},
			},
		}
		a["comparisons"] = rows
		if edit != nil {
			edit(a, rows)
		}
	})
}

func comparisonChecks(f *releaseFixture) []store.NodeCheck {
	checks := make([]store.NodeCheck, 0, 2*len(f.brief.Comparisons))
	for _, c := range f.brief.Comparisons {
		checks = append(checks, c.Before, c.After)
	}
	return checks
}

// The one integrated review challenges every pair. Its prompt carries compact references and no capture.
func TestReleaseReviewChallengesComparisonsInOneStart(t *testing.T) {
	t.Parallel()
	answer := comparisonAnswer(t, nil)
	f := comparisonFixture(answer)
	verdicts, err := f.review(t)
	if err != nil || len(f.probe.starts) != 1 {
		t.Fatalf("starts=%d: %v", len(f.probe.starts), err)
	}
	for i, v := range verdicts {
		if v.Err != nil || !cleanVerdict(v.Verdicts.GetExecution()) || !cleanVerdict(v.Verdicts.GetAssertion()) {
			t.Errorf("claim %d lost its clean verdict to pairs that hold: %+v", i+1, v)
		}
		if !strings.Contains(v.Decision.GetReason(), "The greeting was missing and now prints") {
			t.Errorf("claim %d does not record what the pairs demonstrated: %s", i+1, v.Decision.GetReason())
		}
	}
	start := f.probe.starts[0]
	want := `"comparisons":[{"task":"greet","slot":1,"basis":"defect","assertion":"TestGreeting passes",` +
		`"conclusion":"TestGreeting holds.","tests":["TestGreeting"],"before":"before-greet","after":"after-greet"},{"task":"keep","slot":2,` +
		`"basis":"preservation","assertion":"TestFarewell passes","conclusion":"TestFarewell holds.","tests":["TestFarewell"],` +
		`"before":"before-keep","after":"after-keep"}]`
	if !strings.Contains(start.Prompt, want) || !strings.Contains(start.Prompt, releaseComparisonInstruction) {
		t.Errorf("the prompt lacks the compact references or their instruction:\n%s", start.Prompt)
	}
	for _, private := range []string{"raw-before-report", "raw-after-report", "private-argv", "private-digest"} {
		if strings.Contains(start.Prompt, private) {
			t.Errorf("the prompt serializes %s", private)
		}
	}
	if err = validateReturn(start.Schema, json.RawMessage(answer)); err != nil {
		t.Errorf("schema refused a complete answer: %v", err)
	}
	if validateReturn(start.Schema, json.RawMessage(releaseClean)) == nil {
		t.Error("schema accepted an answer without its comparisons")
	}
	plain := newReleaseFixture(releaseClean)
	if _, err = plain.review(t); err != nil {
		t.Fatal(err)
	}
	start = plain.probe.starts[0]
	if strings.Contains(start.Prompt, "comparisons") || strings.Contains(start.Schema, "comparisons") {
		t.Error("a review with no pairs was asked about comparisons")
	}
}

// A pair the review refuses, doubts or misquotes blocks every claim with its reason, and the next review receives the
// same finding from the stored step.
func TestReleaseReviewComparisonFindingsBlockAndPersist(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit func(map[string]any)
		want string
	}{
		"candid negative without quotes": {func(row map[string]any) {
			row["holds"], row["before"], row["after"] = false, "", ""
			row["reason"] = "The before run failed to compile"
		}, "The before run failed to compile"},
		"unresolved": {func(row map[string]any) {
			row["uncertainties"] = []string{"The merge changed the test helper"}
		}, "The merge changed the test helper"},
		"fabricated quote": {func(row map[string]any) {
			row["after"] = "--- PASS: TestInvented (0.00s)"
		}, "TestInvented"},
	} {
		f := comparisonFixture(comparisonAnswer(t, func(_ map[string]any, rows []map[string]any) { tc.edit(rows[0]) }))
		verdicts, err := f.review(t)
		if err != nil || len(verdicts) != 2 {
			t.Errorf("%s: a completed review was refused: %v", name, err)
			continue
		}
		for i, v := range verdicts {
			doubts := strings.Join(v.Verdicts.GetAssertion().GetUncertainties(), "\n")
			if v.Err != nil || cleanVerdict(v.Verdicts.GetAssertion()) || !strings.Contains(doubts, tc.want) ||
				!strings.Contains(doubts, "task greet slot 1") {
				t.Errorf("%s: claim %d is not blocked by its finding: %+v", name, i+1, v)
			}
		}
		start := f.probe.starts[0]
		row := store.StepRow{ID: start.ID, Revision: "tip", Prompt: start.Prompt, Result: f.probe.answer}
		prior, open := PriorReleaseReview(row, comparisonChecks(f)...)
		if !open || len(prior.Findings) != 1 || !strings.Contains(prior.Findings[0].Finding, tc.want) ||
			!strings.Contains(prior.Findings[0].Challenge, "task greet slot 1") {
			t.Errorf("%s: the next review lost the finding: %+v", name, prior)
		}
	}
}

// Two pairs of one task can prove different Requirements. The prompt, a finding and the next review name the subject.
func TestReleaseComparisonKeepsItsRequirement(t *testing.T) {
	t.Parallel()
	f := comparisonFixture(comparisonAnswer(t, func(_ map[string]any, rows []map[string]any) {
		rows[1]["holds"] = false
	}))
	for i, id := range []string{"R1", "R2"} {
		f.brief.Comparisons[i].Task, f.brief.Comparisons[i].Requirement = "T1", id
	}
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	start := f.probe.starts[0]
	if !strings.Contains(start.Prompt, `"slot":1,"requirement":"R1"`) ||
		!strings.Contains(start.Prompt, `"slot":2,"requirement":"R2"`) {
		t.Errorf("the prompt does not say which Requirement each pair proves:\n%s", start.Prompt)
	}
	row := store.StepRow{ID: start.ID, Revision: "tip", Prompt: start.Prompt, Result: f.probe.answer}
	prior, open := PriorReleaseReview(row, comparisonChecks(f)...)
	if !open || len(prior.Findings) != 1 || !strings.Contains(prior.Findings[0].Challenge, "task T1 slot 2 for R2") {
		t.Errorf("the next review lost the subject: %+v", prior)
	}
}

// Every pair needs one explained entry. A gap refuses the whole review, naming the pair, and stays open afterwards.
func TestReleaseReviewRejectsIncompleteComparisons(t *testing.T) {
	t.Parallel()
	type rows = []map[string]any
	for name, tc := range map[string]struct {
		edit func(map[string]any, rows)
		want string
	}{
		"none":            {func(a map[string]any, _ rows) { delete(a, "comparisons") }, "comparison 1"},
		"missing":         {func(a map[string]any, r rows) { a["comparisons"] = r[:1] }, "comparison 2"},
		"repeated":        {func(_ map[string]any, r rows) { r[1]["index"] = 1 }, "comparison 2"},
		"unknown":         {func(_ map[string]any, r rows) { r[1]["index"] = 3 }, "comparison 3"},
		"unexplained":     {func(_ map[string]any, r rows) { r[0]["reason"] = " " }, "comparison 1"},
		"no doubts field": {func(_ map[string]any, r rows) { delete(r[0], "uncertainties") }, "comparison 1"},
		"blank doubt":     {func(_ map[string]any, r rows) { r[0]["uncertainties"] = []string{" "} }, "comparison 1"},
	} {
		f := comparisonFixture(comparisonAnswer(t, tc.edit))
		verdicts, err := f.review(t)
		if !errors.Is(err, proof.ErrInvalid) || verdicts != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v %v", name, verdicts, err)
		}
		start := f.probe.starts[0]
		row := store.StepRow{ID: start.ID, Prompt: start.Prompt, Result: f.probe.answer}
		prior, open := PriorReleaseReview(row, comparisonChecks(f)...)
		var found bool
		for _, finding := range prior.Findings {
			found = found || strings.Contains(finding.Finding, tc.want)
		}
		if !open || !found {
			t.Errorf("%s: the next review lost the gap: %+v", name, prior)
		}
	}
}

// A clean pair leaves nothing for the next review when its captures are supplied. Without them it stays open.
func TestPriorReleaseReviewRechecksComparisonCaptures(t *testing.T) {
	t.Parallel()
	f := comparisonFixture(comparisonAnswer(t, nil))
	if _, err := f.review(t); err != nil {
		t.Fatal(err)
	}
	row := store.StepRow{ID: "earlier", Prompt: f.probe.starts[0].Prompt, Result: f.probe.answer}
	if prior, open := PriorReleaseReview(row, comparisonChecks(f)...); open {
		t.Errorf("clean pairs left findings: %+v", prior)
	}
	if prior, open := PriorReleaseReview(row, comparisonChecks(f)[:3]...); !open || len(prior.Findings) != 1 ||
		!strings.Contains(prior.Findings[0].Finding, "after-keep") {
		t.Errorf("an unchecked pair passed as clean: %+v", prior)
	}
}

// A pair without two finished captures and a claim is refused before any model starts.
func TestReleaseReviewBindsComparisonsBeforeAsking(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*ReleaseComparison){
		"no task":      func(c *ReleaseComparison) { c.Task = "" },
		"no claim":     func(c *ReleaseComparison) { c.Claim = nil },
		"no before":    func(c *ReleaseComparison) { c.Before = store.NodeCheck{} },
		"same capture": func(c *ReleaseComparison) { c.After = c.Before },
		"running":      func(c *ReleaseComparison) { c.After.State = store.NodeRunning },
		"timed out":    func(c *ReleaseComparison) { c.Before.TimedOut = true },
		"not run":      func(c *ReleaseComparison) { c.After.NotRun = "host lost" },
		"stopped":      func(c *ReleaseComparison) { c.After.Stopped = "cancelled" },
	} {
		f := comparisonFixture(comparisonAnswer(t, nil))
		mutate(&f.brief.Comparisons[1])
		if _, err := f.review(t); !errors.Is(err, proof.ErrInvalid) || len(f.probe.starts) != 0 {
			t.Errorf("%s: starts=%d: %v", name, len(f.probe.starts), err)
		}
	}
}
