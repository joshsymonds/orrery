package enginehost

import (
	"errors"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

func assessmentFixture(t *testing.T, edit func(map[string]any)) *releaseFixture {
	t.Helper()
	f := newReleaseFixture(editRelease(t, func(a map[string]any) {
		delete(a, "challenges")
		edit(a)
	}))
	key := releaseKey(t)
	key.Stage = TaskGate
	for _, c := range f.claims {
		c.Judgment.Request.GetRequest().GetApplicability().ObservationId = "shared"
		c.Judgment.Citations[1].Id = "shared"
	}
	for i := range f.claims {
		f.claims[i].Judgment.Stage = key
	}
	return f
}

func TestBatchAssessmentBindsEachComparison(t *testing.T) {
	t.Parallel()
	f := assessmentFixture(t, func(a map[string]any) {
		missing := claimAnswer(a, 0)
		missing["action"], missing["execution"], missing["assertion"] = "MISSING", "MISSING", "MISSING"
		missing["reason"] = "toolchain unknown"
		failed := claimAnswer(a, 1)
		failed["assertion"], failed["assertionReason"] = "FAILED", "wrong greeting"
		failed["reviewUncertainties"] = []string{"check punctuation"}
		slices.Reverse(answerList(a, "claims"))
	})
	f.claims[0].Judgment.Request.Uncertainties = []string{"unmeasured toolchain"}
	got, err := f.model.AssessProofs(t.Context(), f.claims)
	if err != nil || len(got) != 2 || len(f.probe.starts) != 1 {
		t.Fatalf("starts %d, answers %v: %v", len(f.probe.starts), got, err)
	}
	start := f.probe.starts[0]
	if err := validateReturn(start.Schema, []byte(f.probe.answer)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"proof_get", "Snapshot snap", "unmeasured toolchain", "shared", f.claims[0].Expectation.Id, f.claims[1].Expectation.Id} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("missing %q in %s", want, start.Prompt)
		}
	}
	if got[0].Err != nil || got[0].Decision.GetState() != proofMissing || got[0].Verdicts != nil ||
		!strings.Contains(got[0].Decision.GetReason(), "toolchain unknown") {
		t.Fatalf("refusal: %+v", got[0])
	}
	v := got[1]
	assertion := v.Verdicts.GetAssertion()
	if v.Err != nil || v.Decision.GetState() != proofIntact || !strings.Contains(v.Decision.GetReason(), start.ID) ||
		v.Decision.GetRequestId() != f.claims[1].Judgment.Request.Id ||
		assertion.GetOutcome() != v1.ProofRecord_OUTCOME_FAILED || assertion.GetReason() != "wrong greeting" ||
		!slices.Equal(assertion.GetUncertainties(), []string{"check punctuation"}) ||
		!slices.Equal(assertion.GetExpectationIds(), []string{f.claims[1].Expectation.Id}) ||
		!slices.Equal(assertion.GetObservationIds(), []string{"shared"}) {
		t.Fatalf("failed assertion: %+v", v)
	}
}

func TestBatchAssessmentRejectsMalformedAnswers(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(map[string]any){
		"duplicate":            func(a map[string]any) { claimAnswer(a, 1)["index"] = 1 },
		"unknown":              func(a map[string]any) { claimAnswer(a, 1)["index"] = 3 },
		"missing":              func(a map[string]any) { a["claims"] = answerList(a, "claims")[:1] },
		"blank reason":         func(a map[string]any) { claimAnswer(a, 0)["reason"] = " " },
		"success despite gaps": func(map[string]any) {},
		"no verdict doubts":    func(a map[string]any) { delete(claimAnswer(a, 1), "reviewUncertainties") },
	} {
		f := assessmentFixture(t, edit)
		if name == "success despite gaps" {
			f.claims[1].Judgment.Request.Uncertainties = []string{"missing input"}
		}
		got, err := f.model.AssessProofs(t.Context(), f.claims)
		if !errors.Is(err, proof.ErrInvalid) || got != nil {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}
