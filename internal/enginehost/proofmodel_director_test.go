package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The Director receives exactly the question and return schema a fresh verifier would, and no step starts.
func TestPrepareAssessmentAsksTheVerifierQuestionWithoutAStep(t *testing.T) {
	t.Parallel()
	verifier := newAssessFixture(assessApplies)
	verifier.judgment.Request.GetRequest().GetApplicability().Source.Scope.Candidate = "earlier"
	if _, _, err := verifier.assess(t); err != nil {
		t.Fatal(err)
	}
	asked := verifier.probe.starts[0]

	f := newAssessFixture(assessApplies)
	f.judgment.Request.GetRequest().GetApplicability().Source.Scope.Candidate = "earlier"
	got, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.probe.starts) != 0 {
		t.Fatalf("preparing a Director assessment started %d steps", len(f.probe.starts))
	}
	if !strings.Contains(got.Prompt, "Inspect the source diff") ||
		strings.Count(asked.Prompt, proof.PageRule("yes")) != 1 {
		t.Error("missing Director revision comparison or repeated paging instructions")
	}
	// Only the step needs an inline request. Reconstruct its expected projection
	// from the Director's full request independently of the prompt renderer.
	inline := proto.CloneOf(got.Request)
	inline.Actor, inline.RequestId = "", ""
	inline.Scope = &v1.ProofRecord_Scope{Change: "yes", Candidate: "tip"}
	standalone := got.Prompt + fmt.Sprintf("\nRequest %s\nCitations %q\nEvidence null", inline, got.Citations)
	if standalone != asked.Prompt || got.Schema != asked.Schema {
		t.Fatalf("the Director's question differs from the verifier's:\n%s\n%s\nwant\n%s\n%s",
			standalone, got.Schema, asked.Prompt, asked.Schema)
	}
	if !proto.Equal(got.Request, f.judgment.Request) || got.Request == f.judgment.Request {
		t.Fatalf("outstanding request is not an independent copy: %v", got.Request)
	}
	ids := make([]string, 0, len(f.judgment.Citations))
	for _, c := range f.judgment.Citations {
		ids = append(ids, c.GetId())
	}
	if !slices.Equal(got.Citations, ids) {
		t.Fatalf("citations %v, want %v", got.Citations, ids)
	}
}

// The prompt's read tokens belong to the answering session itself. A verifier step gets its own session.
func TestPrepareAssessmentBindsReadsToTheResponder(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	reader := &accessProbe{Reader: f.probe}
	f.model.Reader = reader
	if _, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation); err != nil {
		t.Fatal(err)
	}
	if len(reader.seen) == 0 {
		t.Fatal("prepared no proof context")
	}
	for _, a := range reader.seen {
		if a.PromptSession != "" || a.Principal.ID != "session" {
			t.Fatalf("Director reads bound to %q as %q", a.PromptSession, a.Principal.ID)
		}
	}

	verifier := newAssessFixture(assessApplies)
	steps := &accessProbe{Reader: verifier.probe}
	verifier.model.Reader = steps
	if _, _, err := verifier.assess(t); err != nil {
		t.Fatal(err)
	}
	if steps.seen[0].PromptSession == "" || steps.seen[0].PromptSession != verifier.probe.starts[0].ID {
		t.Fatalf("verifier reads bound to %q, step %q", steps.seen[0].PromptSession, verifier.probe.starts[0].ID)
	}
}

func TestPrepareAssessmentBindsEveryIdentityFirst(t *testing.T) {
	t.Parallel()
	f := newAssessFixture(assessApplies)
	f.expectation = proto.CloneOf(f.expectation)
	f.expectation.Id = "other-exp"
	if _, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation); !errors.Is(err, proof.ErrInvalid) {
		t.Fatalf("uncited expectation: %v", err)
	}
	f = newAssessFixture(assessApplies)
	f.judgment.Request.Actor = "someone else"
	if _, err := f.model.PrepareAssessment(
		t.Context(),
		f.judgment,
		f.expectation,
	); !errors.Is(
		err,
		proof.ErrForbidden,
	) {
		t.Fatalf("unbound actor: %v", err)
	}
}

// A Director answer yields the same verdicts, with distinct responder attribution.
func TestAnswerAssessmentMatchesTheVerifierResult(t *testing.T) {
	t.Parallel()
	verifier := newAssessFixture(assessApplies)
	wantDecision, wantPair, err := verifier.assess(t)
	if err != nil {
		t.Fatal(err)
	}
	f := newAssessFixture(assessApplies)
	decision, pair, err := f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(assessApplies))
	if err != nil {
		t.Fatal(err)
	}
	wantDecision.Reason += " Responder: working Director session " + wantDecision.GetActor() + "."
	if !proto.Equal(decision, wantDecision) || !proto.Equal(pair, wantPair) {
		t.Fatalf("Director answer filed differently:\n%v\n%v\nwant\n%v\n%v", decision, pair, wantDecision, wantPair)
	}
	if len(f.probe.starts) != 0 {
		t.Fatalf("answering started %d steps", len(f.probe.starts))
	}

	const missing = `{"status":"done","reason":"receiver toolchain is unknown","action":"MISSING","basis":"",` +
		`"execution":"MISSING","assertion":"MISSING","executionReason":"","assertionReason":"","reviewUncertainties":[]}`
	f = newAssessFixture(missing)
	f.judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	decision, pair, err = f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(missing))
	if err != nil || pair != nil || decision.GetState() != proofMissing {
		t.Fatalf("coverage gap: %v %v %v", decision, pair, err)
	}
}

// Nothing validates the Director's answer except this call, so it applies the step schema and the joint rules, and
// names what is wrong so the Director can correct it.
func TestAnswerAssessmentRefusesWhatTheVerifierCouldNotReturn(t *testing.T) {
	t.Parallel()
	var full map[string]any
	if err := json.Unmarshal([]byte(assessApplies), &full); err != nil {
		t.Fatal(err)
	}
	edit := func(key string, value any) string {
		answer := maps.Clone(full)
		if value == nil {
			delete(answer, key)
		} else {
			answer[key] = value
		}
		data, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, tc := range map[string]struct{ answer, names string }{
		"not json":                {`{"status":`, "JSON"},
		"not an object":           {`["done"]`, "$"},
		"blank reason":            {edit("reason", " "), "reason"},
		"blank basis":             {edit("basis", ""), "basis"},
		"missing basis":           {edit("basis", nil), "basis"},
		"blank assertion reason":  {edit("assertionReason", ""), "assertionReason"},
		"unknown action":          {edit("action", "OK"), "action"},
		"unknown assertion":       {edit("assertion", "PASSED"), "assertion"},
		"missing review doubts":   {edit("reviewUncertainties", nil), "reviewUncertainties"},
		"blank review doubt":      {edit("reviewUncertainties", []string{" "}), "reviewUncertainties"},
		"top-level uncertainties": {edit("uncertainties", []string{}), "uncertainties"},
		"extra field":             {edit("verdict", "holds"), "verdict"},
		"not done":                {edit("status", "working"), "status"},
		"verdict without coverage": {
			strings.Replace(assessApplies, `"action":"SUCCEEDED"`, `"action":"MISSING"`, 1), "MISSING",
		},
	} {
		f := newAssessFixture(assessApplies)
		decision, pair, err := f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(tc.answer))
		if !errors.Is(err, proof.ErrInvalid) || decision != nil || pair != nil {
			t.Errorf("%s: accepted %v %v %v", name, decision, pair, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.names) {
			t.Errorf("%s: refusal %q does not name %q", name, err, tc.names)
		}
	}

	f := newAssessFixture(assessApplies)
	f.judgment.Request.Uncertainties = []string{"missing toolchain inventory"}
	if _, _, err := f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(assessApplies)); !errors.Is(
		err, proof.ErrInvalid) {
		t.Fatalf("accepted success over unresolved request gaps: %v", err)
	}
	f = newAssessFixture(assessApplies)
	f.judgment.Request.Actor = "someone else"
	if _, _, err := f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(assessApplies)); !errors.Is(
		err, proof.ErrForbidden) {
		t.Fatalf("answered for another actor: %v", err)
	}
	f = newAssessFixture(assessApplies)
	f.expectation = f.judgment.Citations[2]
	if _, _, err := f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(assessApplies)); !errors.Is(
		err, proof.ErrInvalid) {
		t.Fatalf("answered for the source expectation: %v", err)
	}
}

// accessProbe records the access of every proof read it forwards.
type accessProbe struct {
	proof.Reader
	seen []proof.Access
}

func (p *accessProbe) ReadProofs(
	ctx context.Context, a proof.Access, q *v1.ProofsGetRequest,
) (*v1.ProofsGetResponse, error) {
	p.seen = append(p.seen, a)
	return p.Reader.ReadProofs(ctx, a, q)
}

func TestKnownCoverageGapNeedsOnlyApplicability(t *testing.T) {
	t.Parallel()
	const gap = `{"status":"done","action":"MISSING","reason":"toolchain unknown","basis":"missing pin"}`
	f := newAssessFixture(gap)
	f.judgment.Request.Uncertainties = []string{"missing toolchain"}
	d, pair, err := f.assess(t)
	if err != nil || d.GetState() != proofMissing || pair != nil {
		t.Errorf("unresolved input should produce only a coverage decision: %v %v %v", d, pair, err)
	}
	offer, err := f.model.PrepareAssessment(t.Context(), f.judgment, f.expectation)
	if err != nil || strings.Contains(offer.Schema, "executionReason") ||
		strings.Contains(offer.Prompt, "Judge execution separately") {
		t.Errorf("unusable review requested: %s %v", offer.Schema, err)
	}
	d, pair, err = f.model.AnswerAssessment(f.judgment, f.expectation, json.RawMessage(gap))
	if err != nil || d.GetState() != proofMissing || pair != nil {
		t.Errorf("Director coverage gap: %v %v %v", d, pair, err)
	}
	for _, bad := range []string{
		strings.Replace(gap, "MISSING", "SUCCEEDED", 1),
		`{"execution":"SUCCEEDED",` + gap[1:],
		`{"reviewUncertainties":[],` + gap[1:],
	} {
		if _, _, err = f.model.AnswerAssessment(
			f.judgment,
			f.expectation,
			json.RawMessage(bad),
		); !errors.Is(
			err,
			proof.ErrInvalid,
		) {
			t.Errorf("accepted malformed coverage answer %s: %v", bad, err)
		}
	}
}
