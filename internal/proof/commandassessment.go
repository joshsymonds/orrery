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
	response := &commandResponse{judge: judge, injected: spec.TaskStage == "task-witness" && len(spec.Overlay) > 0}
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
	obs := run.Observation.GetObservation()
	report := string(run.Report)
	if !run.Current || !run.Complete || obs.GetTruncated() || obs.GetIntegrity() != passed || obs.ExitCode == nil ||
		strings.TrimSpace(report) == "" {
		return false
	}
	before := spec.TaskStage == "task-witness"
	failure := before && spec.ClaimBasis == Defect
	want := passed
	if failure {
		want = failed
	}
	member, gap := claimMember(run)
	if gap != "" || member.GetState() != want || CommandOutcome(*run.CommandExit) != want ||
		execution.GetOutcome() != want {
		return false
	}
	if !before || spec.ClaimBasis != Direct && !failure {
		return spec.Claim.SolutionReport(report)
	}
	if spec.Claim.reportGap(report, failure) != "" {
		return false
	}
	// A quote cannot recover a missing discriminating pre-fix value.
	if literal := spec.Claim.Literal; literal != "" {
		name, _, _ := strings.Cut(literal, "=")
		for field := range strings.FieldsSeq(report) {
			key, value, ok := strings.Cut(field, "=")
			if ok && key == name && value != "" && field != literal {
				return true
			}
		}
		return false
	}
	return true
}
