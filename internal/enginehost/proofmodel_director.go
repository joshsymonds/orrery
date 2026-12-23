package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// assessRule is what a joint answer must satisfy beyond its schema. A refusal quotes it so the responder can correct
// its answer.
const assessRule = "an applicable answer (action SUCCEEDED, only on a request with no unresolved uncertainties) " +
	"needs non-empty basis, executionReason and assertionReason. List only blocking verdict doubts in " +
	"reviewUncertainties ([] if none). A coverage gap requires action MISSING and no positive or negative verdict"

// PrepareAssessment asks the joint assessment AssessProof asks, for a responder that answers in the bound principal's
// own session instead of a fresh verifier step. It starts nothing. The question and schema are a verifier's, with
// the request and citations in separate fields. The prompt's read tokens belong to the principal.
func (m ProofModel) PrepareAssessment(
	ctx context.Context,
	j proof.Judgment,
	expectation *proof.Record,
) (OutstandingAssessment, error) {
	if !m.bound(j.Request) {
		return OutstandingAssessment{}, proof.ErrForbidden
	}
	if !assessBound(j, expectation) {
		return OutstandingAssessment{}, proof.ErrInvalid
	}
	question, fields := assessmentOffer(j, expectation)
	start, err := m.prepare(ctx, j, question, proofQuestion{fields: fields})
	if err != nil {
		return OutstandingAssessment{}, err
	}
	return OutstandingAssessment{
		Request:   proto.CloneOf(j.Request),
		Citations: citationIDs(j),
		Prompt:    start.Prompt,
		Schema:    start.Schema,
	}, nil
}

// AnswerAssessment files a responder's answer to a prepared assessment as AssessProof files a verifier's. Without a
// step to validate the return, it applies the same schema first. A refusal wraps proof.ErrInvalid and names what is
// wrong.
func (m ProofModel) AnswerAssessment(
	j proof.Judgment,
	expectation *proof.Record,
	raw json.RawMessage,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if !m.bound(j.Request) {
		return nil, nil, proof.ErrForbidden
	}
	if !assessBound(j, expectation) {
		return nil, nil, proof.ErrInvalid
	}
	if err := validateAssessment(j, raw); err != nil {
		return nil, nil, fmt.Errorf("%w: %s", proof.ErrInvalid, err.Error())
	}
	var answer proofAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, nil, fmt.Errorf("%w: %s", proof.ErrInvalid, err.Error())
	}
	if answer.Status != verdictDone || strings.TrimSpace(answer.Reason) == "" {
		return nil, nil, fmt.Errorf("%w: give status done and a non-empty reason", proof.ErrInvalid)
	}
	decision, pair, err := answer.assessment(j, expectation)
	if err == nil {
		decision.Reason += " Responder: working Director session " + decision.GetActor() + "."
	}
	return decision, pair, err
}

// An outstanding Director question may have offered the full MISSING
// verdicts before a restart. Accept that exact schema too, never a mixture.
func validateAssessment(j proof.Judgment, raw json.RawMessage) error {
	check := func(fields string) error {
		schema, err := proofSchema(fields, j.Request)
		if err != nil {
			return err
		}
		return validateReturn(schema, raw)
	}
	if len(j.Request.Uncertainties) > 0 {
		if err := check(applicabilityFields); err == nil {
			return nil
		}
	}
	return check(assessFields)
}

// assessment checks how the applicability ruling and both verdicts relate, then binds them to the request. A MISSING
// applicability returns the decision and no verdict.
func (answer proofAnswer) assessment(
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if len(j.Request.Uncertainties) > 0 && answer.Action == missingOutcome && answer.Uncertainties == nil &&
		answer.Execution == "" && answer.Assertion == "" && answer.ExecutionReason == "" &&
		answer.AssertionReason == "" && answer.ReviewUncertainties == nil {
		decision, err := answer.decision(j)
		return decision, nil, err
	}
	if !answer.assessed(len(j.Request.Uncertainties) == 0) {
		return nil, nil, fmt.Errorf("%w: %s", proof.ErrInvalid, assessRule)
	}
	decision, err := answer.decision(j)
	if err != nil || decision.State == proofMissing {
		return decision, nil, err
	}
	req := j.Request.GetRequest()
	review := &v1.ProofRecord_Request{Receiver: req.Receiver, Operation: &v1.ProofRecord_Request_Review{
		Review: &v1.ProofRecord_Review{
			ObservationIds: []string{req.GetApplicability().ObservationId},
			ExpectationIds: []string{expectation.Id},
		},
	}}
	answer.Uncertainties = answer.ReviewUncertainties
	return decision, answer.pair(review, expectation.GetExpectation().Member), nil
}
