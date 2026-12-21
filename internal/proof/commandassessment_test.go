package proof

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

type commandProposal struct {
	calls int
	edit  func(*ReviewReturn)
}

func (p *commandProposal) Review(ctx context.Context, in ReviewInput) (*ReviewReturn, error) {
	p.calls++
	answer, err := new(reviewProbe).Review(ctx, in)
	if err != nil {
		return nil, err
	}
	answer.Verdicts[0].Execution.Outcome = passed
	answer.Finding.Observed = "unrelated words outside the retained report"
	p.edit(answer)
	return answer, nil
}

// Exercise the ordinary checker on a valid direct pre-fix command. Only a
// rejected return is open to correction on the original observation.
func TestCommandAssessmentRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(*ReviewReturn)
		want v1.ProofRecord_Outcome
	}{
		{"attribution", func(*ReviewReturn) {}, 0},
		{"missing outcome", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Outcome = 0 }, 0},
		{"missing reason", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Reason = "" }, 0},
		{"valid", func(a *ReviewReturn) { a.Finding.Observed = "count=2" }, passed},
		{"failed", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Outcome = failed }, failed},
		{"incomplete", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Outcome = missing }, missing},
		{"contradiction", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Outcome = contradictory }, contradictory},
		{"doubt", func(a *ReviewReturn) { a.Verdicts[0].Execution.Uncertainties = []string{"control unclear"} }, missing},
		{"weakened", func(a *ReviewReturn) { a.Finding.Unweakened = false }, missing},
		{"recovery", func(a *ReviewReturn) { a.Recovery = []*v1.ProofRecord_Recovery{{Interruption: "need a sample"}} }, missing},
		{"missing literal", func(*ReviewReturn) {}, missing},
		{"unchanged literal", func(*ReviewReturn) {}, missing},
		{"available literal", func(*ReviewReturn) {}, 0},
		{"missing test", func(*ReviewReturn) {}, missing},
		{"failed command", func(*ReviewReturn) {}, missing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 0)
			run := slot.Candidate
			run.CommandExit = proto.Int32(0)
			receiver := run.Expectation.GetExpectation().Consumer
			receiver.Phase = "red"
			receiver.Scope.Candidate = "base"
			run.Expectation.GetExpectation().Assertion = "inspect the total"
			claim := &ClaimExpectation{
				Receiver:   receiver,
				ItemDigest: "item",
				Assertion:  "inspect the total",
				Conclusion: "the total changes",
			}
			switch tc.name {
			case "missing test":
				claim.Tests = []string{"TestAbsent"}
			case "failed command":
				run.CommandExit = proto.Int32(1)
			case "missing literal":
				claim.Literal = "different=1"
			case "unchanged literal":
				claim.Literal = "count=2"
			case "available literal":
				claim.Literal = "count=3"
			}
			if claim.Literal != "" {
				claim.Conclusion = claim.Literal
			}
			spec := ActivationSpec{
				TaskStage:      "task-witness",
				ExecutionBase:  "base",
				EvidenceDigest: "item",
				Claim:          claim,
				ClaimBasis:     Direct,
			}
			req := &Record{
				Id:    "request",
				Actor: "judge",
				Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
					Receiver: receiver, Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
						ObservationIds: []string{run.Observation.Id}, ExpectationIds: []string{run.Expectation.Id},
					}}}},
			}
			judge := &commandProposal{edit: tc.edit}
			pair, err := run.AssessCommand(t.Context(), judge, req, spec)
			if judge.calls != 1 {
				t.Fatalf("review calls %d, error %v", judge.calls, err)
			}
			if tc.want == 0 {
				if pair != nil || !isAssessmentIssue(err) {
					t.Fatalf("want rejected proposal, got %v err %v", pair, err)
				}
				return
			}
			if err != nil || pair.GetAssertion().GetOutcome() != tc.want {
				t.Fatalf("want terminal %s, got %v err %v", tc.want, pair, err)
			}
		})
	}
}

func isAssessmentIssue(err error) bool {
	issue, ok := errors.AsType[*CommandAssessmentError](err)
	return ok && strings.TrimSpace(issue.Issue) != ""
}
