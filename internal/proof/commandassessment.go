package proof

import (
	"context"
	"errors"
	"fmt"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// CommandAssessmentError describes a rejected proposal, before a verdict
// exists. Only the verifier can supply the correction.
type CommandAssessmentError struct{ Issue string }

func (e *CommandAssessmentError) Error() string { return "command assessment: " + e.Issue }

// commandResponse remembers what the judge proposed before ReviewCommand
// checks the proposal against the measurement and annotates the verdicts.
type commandResponse struct {
	judge       WitnessReviewer
	injected    bool
	positive    bool
	outputIssue string
}

func (r *commandResponse) Review(ctx context.Context, in ReviewInput) (*ReviewReturn, error) {
	answer, err := r.judge.Review(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("command reviewer: %w", err)
	}
	if answer == nil || len(answer.Verdicts) != 1 || answer.Finding == nil {
		return answer, nil
	}
	pair, finding := answer.Verdicts[0], answer.Finding
	execution, assertion := pair.GetExecution(), pair.GetAssertion()
	switch {
	case execution.GetOutcome() == 0:
		r.outputIssue = "execution needs a recognized outcome for the measured command"
	case assertion.GetOutcome() == 0:
		r.outputIssue = "assertion needs a recognized outcome for the specified expectation"
	case strings.TrimSpace(execution.GetReason()) == "":
		r.outputIssue = "executionReason needs the evidence for the execution outcome"
	case strings.TrimSpace(assertion.GetReason()) == "":
		r.outputIssue = "assertionReason needs the evidence for the assertion outcome"
	}
	r.positive = assertion.GetOutcome() == passed && len(answer.Recovery) == 0 &&
		len(execution.GetUncertainties())+len(assertion.GetUncertainties()) == 0 &&
		finding.Relevant && finding.Unweakened && (!r.injected || finding.TestOnly)
	return answer, nil
}

// AssessCommand distinguishes output rejected by the checker from a missing
// or negative verdict made by the verifier. All credit still comes from
// ReviewCommand, including the exact same checks on a corrected proposal.
func (run *WitnessRun) AssessCommand(
	ctx context.Context,
	judge WitnessReviewer,
	req *Record,
	spec ActivationSpec,
) (*v1.ProofRecord_Verdicts, error) {
	if judge == nil {
		return nil, ErrForbidden
	}
	response := &commandResponse{judge: judge, injected: spec.TaskStage == taskWitnessStage && len(spec.Overlay) > 0}
	pair, err := run.ReviewCommand(ctx, response, req, spec)
	if response.outputIssue != "" && (err == nil || errors.Is(err, ErrInvalid)) {
		return nil, &CommandAssessmentError{Issue: response.outputIssue}
	}
	if err != nil || !response.positive || pair.GetAssertion().GetOutcome() != missing ||
		!run.hasCommandEvidence(spec, pair.Execution) {
		return pair, err
	}
	return nil, &CommandAssessmentError{Issue: pair.Assertion.Reason}
}

// Only a complete observation with the expected physical result can
// distinguish a rejected positive attribution from missing evidence.
func (run *WitnessRun) hasCommandEvidence(spec ActivationSpec, execution *v1.ProofRecord_Verdict) bool {
	member, gap := claimMember(run)
	if gap != "" || len(run.Report) == 0 {
		return false
	}
	before := spec.TaskStage == taskWitnessStage
	failure := before && spec.ClaimBasis == Defect
	if run.executionGap(member, execution, failure) != "" {
		return false
	}
	report := string(run.Report)
	if strings.TrimSpace(report) == "" || spec.Claim.reportGap(report, failure) != "" {
		return false
	}
	if literal := spec.Claim.Literal; literal != "" {
		// Reassessing a quotation cannot repair a missing or ambiguous measurement.
		value, issue := readLiteral(report, literal)
		different := failure || before && spec.ClaimBasis == Direct
		return issue == "" && (value.text != literal) == different
	}
	return true
}
