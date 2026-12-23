package enginehost

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// priorFixture reviews a correction after two reviews that left three findings, the last from a comparison.
func priorFixture(answer string) *releaseFixture {
	f := newReleaseFixture(answer)
	f.brief.PriorReviews = []ReleasePriorReview{
		{Step: "first", Revision: "older", Findings: []ReleaseFinding{
			{Duty: "conformance", Challenge: "greeting text", Finding: "goodbye printed"},
			{Finding: "no load measurement"},
		}},
		{Step: "second", Revision: "newer", Findings: []ReleaseFinding{
			{Challenge: "Comparison 1, task greet slot 1", Finding: "does not hold: the base did not compile"},
		}},
	}
	return f
}

func priorAnswer(t *testing.T, edit func(map[string]any, []map[string]any)) string {
	t.Helper()
	return editRelease(t, func(a map[string]any) {
		rows := make([]map[string]any, 0, 3)
		for i, reason := range []string{"it prints hello", "load was measured", "the base now compiles"} {
			rows = append(rows, map[string]any{
				"index": i + 1, "resolved": true, "reason": reason, "uncertainties": []string{},
			})
		}
		a["priorFindings"] = rows
		if edit != nil {
			edit(a, rows)
		}
	})
}

// The one integrated review disposes of every earlier finding by the index it is given. A review with none is not
// asked.
func TestReleaseReviewDisposesOfEveryPriorFinding(t *testing.T) {
	t.Parallel()
	answer := priorAnswer(t, nil)
	f := priorFixture(answer)
	verdicts, err := f.review(t)
	if err != nil || len(verdicts) != 2 || len(f.probe.starts) != 1 {
		t.Fatalf("starts=%d verdicts=%d: %v", len(f.probe.starts), len(verdicts), err)
	}
	for i, v := range verdicts {
		if v.Err != nil || !cleanVerdict(v.Verdicts.GetExecution()) || !cleanVerdict(v.Verdicts.GetAssertion()) {
			t.Errorf("claim %d lost its clean verdict to resolved findings: %+v", i+1, v)
		}
		for _, want := range []string{"step first", "goodbye printed", "it prints hello", "the base now compiles"} {
			if !strings.Contains(v.Decision.GetReason(), want) {
				t.Errorf("claim %d does not record %q: %s", i+1, want, v.Decision.GetReason())
			}
		}
	}
	start := f.probe.starts[0]
	for _, want := range []string{
		`{"index":1,"duty":"conformance","challenge":"greeting text","finding":"goodbye printed"}`,
		`{"index":2,"finding":"no load measurement"}`,
		`{"index":3,"challenge":"Comparison 1, task greet slot 1",`,
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("the prompt lacks %s", want)
		}
	}
	if err = validateReturn(start.Schema, json.RawMessage(answer)); err != nil {
		t.Errorf("schema refused a complete answer: %v", err)
	}
	if validateReturn(start.Schema, json.RawMessage(releaseClean)) == nil {
		t.Error("schema accepted an answer that disposes of no finding")
	}
	plain := newReleaseFixture(releaseClean)
	if _, err = plain.review(t); err != nil {
		t.Fatal(err)
	}
	if start = plain.probe.starts[0]; strings.Contains(start.Prompt+start.Schema, "priorFindings") {
		t.Error("a review with no earlier finding was asked to dispose of one")
	}
}

// A finding the review leaves open or doubts blocks every claim with the original finding and the reason. The next
// review still reads the original from the step that found it, so this one adds no copy.
func TestReleaseReviewOpenPriorFindingBlocksWithoutACopy(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit func(map[string]any)
		want string
	}{
		"not resolved": {func(row map[string]any) {
			row["resolved"], row["reason"] = false, "the merge base is still broken"
		}, "the merge base is still broken"},
		"uncertain": {func(row map[string]any) {
			row["uncertainties"] = []string{"the base ran on another host"}
		}, "the base ran on another host"},
	} {
		f := priorFixture(priorAnswer(t, func(_ map[string]any, rows []map[string]any) { tc.edit(rows[2]) }))
		verdicts, err := f.review(t)
		if err != nil || len(verdicts) != 2 {
			t.Errorf("%s: a completed review was refused: %v", name, err)
			continue
		}
		for i, v := range verdicts {
			doubts := v.Verdicts.GetAssertion().GetUncertainties()
			if v.Err != nil || len(doubts) != 1 || !strings.Contains(doubts[0], tc.want) ||
				!strings.Contains(
					doubts[0],
					"step second",
				) || !strings.Contains(doubts[0], "the base did not compile") {
				t.Errorf("%s: claim %d is not blocked by the finding: %+v", name, i+1, v)
			}
		}
		start := f.probe.starts[0]
		row := store.StepRow{ID: start.ID, Revision: "tip", Prompt: start.Prompt, Result: f.probe.answer}
		if prior, open := PriorReleaseReview(row); open {
			t.Errorf("%s: the review copied an earlier finding: %+v", name, prior)
		}
	}
}

// Every earlier finding needs one explained disposition. A gap refuses the whole review, naming the finding.
func TestReleaseReviewRejectsIncompleteDispositions(t *testing.T) {
	t.Parallel()
	type rows = []map[string]any
	for name, tc := range map[string]struct {
		edit func(map[string]any, rows)
		want string
	}{
		"none":            {func(a map[string]any, _ rows) { delete(a, "priorFindings") }, "prior finding 1 is unanswered"},
		"missing":         {func(a map[string]any, r rows) { a["priorFindings"] = r[:2] }, "prior finding 3 is unanswered"},
		"repeated":        {func(_ map[string]any, r rows) { r[1]["index"] = 1 }, "prior finding 1 is repeated"},
		"unknown":         {func(_ map[string]any, r rows) { r[2]["index"] = 4 }, "prior finding 4 is unknown"},
		"unexplained":     {func(_ map[string]any, r rows) { r[0]["reason"] = " " }, "prior finding 1"},
		"no doubts field": {func(_ map[string]any, r rows) { delete(r[0], "uncertainties") }, "prior finding 1"},
	} {
		f := priorFixture(priorAnswer(t, tc.edit))
		verdicts, err := f.review(t)
		if !errors.Is(err, proof.ErrInvalid) || verdicts != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v %v", name, verdicts, err)
		}
	}
}

// The reviewer can return a defect that survived a correction without
// duplicating the challenge. A new defect does not hide the earlier one.
func TestReturnUnresolvedPriorFinding(t *testing.T) {
	t.Parallel()
	for _, another := range []bool{false, true} {
		answer := priorAnswer(t, func(a map[string]any, rows []map[string]any) {
			a["returnToEngineer"] = true
			rows[0]["resolved"], rows[0]["reason"] = false, "the corrected command still says goodbye"
			if another {
				ch := challengeAnswer(a, 2)
				ch["blocking"], ch["claims"], ch["finding"] = true, []int{2}, "Wrong case."
				claimAnswer(a, 1)["reviewUncertainties"] = []string{"Wrong case."}
			}
		})
		f := priorFixture(answer)
		f.brief.Commissioned = true
		verdicts, err := f.review(t)
		if err != nil || len(verdicts) != 2 {
			t.Errorf("extra challenge %t: %v", another, err)
			continue
		}
		for _, v := range verdicts {
			c := v.Correction
			if c == nil || !strings.Contains(c.Findings, "goodbye printed") ||
				!strings.Contains(c.Findings, "still says goodbye") ||
				strings.Contains(c.Findings, "Wrong case.") != another ||
				strings.Contains(c.Findings, "no load measurement") {
				t.Errorf("extra challenge %t: missing or misattributed correction %v", another, c)
			}
		}
	}
}
