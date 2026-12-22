package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// CommandReviewer retains the distinction between an interrupted verifier
// and a rejected return. The row of the step it started or joined supplies
// the terminal cause.
type CommandReviewer struct{ ProofModel }

type commandStep struct {
	EvidenceSteps
	id string
}

func (s *commandStep) Start(ctx context.Context, start StepStart) (string, error) {
	id, err := s.EvidenceSteps.Start(ctx, start)
	if err != nil {
		return id, fmt.Errorf("start command verifier: %w", err)
	}
	s.id = id
	return id, nil
}

// Subscribe also names a verifier that was already answering the same question.
func (s *commandStep) Subscribe(ctx context.Context, ids []string) (*StepSubscription, error) {
	s.id = ids[0]
	sub, err := s.EvidenceSteps.Subscribe(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("observe command verifier: %w", err)
	}
	return sub, nil
}

// Review distinguishes a rejected verifier response from a failure to run the verifier.
func (c CommandReviewer) Review(ctx context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	return c.ProofModel.reviewCommand(ctx, func(m ProofModel) (*proof.ReviewReturn, error) { return m.Review(ctx, in) })
}

func (m ProofModel) reviewCommand(
	ctx context.Context, review func(ProofModel) (*proof.ReviewReturn, error),
) (*proof.ReviewReturn, error) {
	if m.Steps == nil {
		return nil, proof.ErrUnavailable
	}
	step := &commandStep{EvidenceSteps: m.Steps}
	m.Steps = step
	answer, err := review(m)
	if err == nil || step.id == "" || ctx.Err() != nil ||
		(!errors.Is(err, proof.ErrInvalid) && !errors.Is(err, proof.ErrUnavailable)) {
		return answer, err
	}
	reader, ok := m.Reader.(interface {
		Step(context.Context, string) (store.StepRow, error)
	})
	if !ok {
		return nil, err
	}
	row, readErr := reader.Step(ctx, step.id)
	if readErr != nil {
		return nil, fmt.Errorf("read command verifier %s: %w", step.id, readErr)
	}
	if !m.matchesCommandStep(row, step.id) {
		return nil, proof.ErrStale
	}
	if row.End == stepLoopEndChecksFailed {
		return nil, identificationFailure(row)
	}
	if row.End == stepLoopEndDone && errors.Is(err, proof.ErrInvalid) {
		return nil, &proof.CommandAssessmentError{
			Issue: fmt.Sprintf("verifier %s must supply a structured done response with a nonempty reason", row.ID),
		}
	}
	return nil, err
}

func (m ProofModel) matchesCommandStep(row store.StepRow, id string) bool {
	start := m.Start
	return row.ID == id && row.Epic == start.Epic && row.ReadOnly && row.Unjudged &&
		row.Workspace == start.Workspace && row.Agent == start.Agent && row.Role == start.Role &&
		m.witnessRevision(row.Revision)
}

// commandStage names the Task stages judged on the authorized command's own report.
func commandStage(stage string) bool { return stage == TaskWitness || stage == TaskCandidate }

// ownReport is a report the receiver's own attempt produced. Only that report carries the authorized command's exit
// and output. Any other application is judged first, and its review resolves the report again.
func ownReport(req *v1.ProofRecord_Request) bool {
	app := req.GetApplicability()
	return app != nil && proto.Equal(app.Source, req.Receiver) && app.SourceManifestId == app.ReceiverManifestId
}

// commandReview is the review filed with a joint answer. Its identity is the one a separate review of the same
// application would have, so a rejected return finds its correction either way.
func commandReview(req, expectation *proof.Record) *proof.Record {
	applied := req.Id + "/applied"
	return &proof.Record{
		Version: req.Version, Id: applied + "/review", RequestId: applied + "/review", Actor: req.Actor, Scope: req.Scope,
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: req.GetRequest().Receiver,
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
				ObservationIds:  []string{req.GetRequest().GetApplicability().GetObservationId()},
				ExpectationIds:  []string{expectation.GetId()},
				ApplicabilityId: applied,
				Assertion:       expectation.GetExpectation().GetAssertion(),
			}},
		}},
	}
}

var errUncovered = errors.New("observation does not cover the receiver")

// jointCommand asks the applicability question together with the command review. AssessCommand still checks the
// verdicts against the measured command, exactly as it checks a separate review.
type jointCommand struct {
	model       ProofModel
	judgment    proof.Judgment
	expectation *proof.Record
	decision    *proof.Record
}

func (c *jointCommand) Review(ctx context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	return c.model.reviewCommand(ctx, func(m ProofModel) (*proof.ReviewReturn, error) {
		j := c.judgment
		j.CommandExit = in.CommandExit
		offer, witnessFields := witnessOffer(in, reviewDoubtsField)
		question := revisionQuestion(j, fmt.Sprintf("%s%s\nAssigned expectation %s\nReview expectation %q",
			coverageInstruction, offer, judgeExpectation(in.Assertions[0].Expectation), c.expectation.Id))
		replay := singleAssessment(j, c.expectation)
		if issue, ok := ctx.Value(taskAssessmentKey{}).(*TaskAssessmentError); ok &&
			issue.matches(j.Stage.Stage, commandReview(j.Request, c.expectation)) {
			replay = answerReplay{}
		}
		answer, err := m.ask(
			ctx, j, question, applicabilityFields+" "+witnessFields+" "+reviewDoubtsField, in.Witness, replay)
		if err != nil {
			return nil, err
		}
		decision, pair, err := answer.assessment(j, c.expectation)
		if errors.Is(err, proof.ErrInvalid) {
			return nil, &proof.CommandAssessmentError{Issue: assessRule}
		}
		if err != nil {
			return nil, err
		}
		c.decision = decision
		if pair == nil {
			return nil, errUncovered
		}
		return answer.witnessReturn(in, pair)
	})
}

// assessCommand judges one side of a Task's solution in a single verifier step. The applicability request has no
// committed result yet, so the report is resolved from the cited observation instead of from an application.
func (m ProofModel) assessCommand(
	ctx context.Context, j proof.Judgment, expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if !m.bound(j.Request) || !ownReport(j.Request.GetRequest()) {
		return nil, nil, proof.ErrForbidden
	}
	var spec proof.ActivationSpec
	if json.Unmarshal([]byte(j.Stage.Activation.Identity()), &spec) != nil || spec.Actor != m.Access.Principal.ID ||
		spec.TaskStage != j.Stage.Stage || spec.Change != j.Request.Scope.GetChange() || spec.Claim == nil {
		return nil, nil, proof.ErrForbidden
	}
	run, err := m.commandRun(ctx, j, expectation, spec)
	if err != nil {
		return nil, nil, fmt.Errorf("read command report: %w", err)
	}
	if spec.Solution != "" {
		m.Start.Revision = spec.Solution
	}
	joint := &jointCommand{model: m, judgment: j, expectation: expectation}
	pair, err := run.AssessCommand(ctx, joint, commandReview(j.Request, expectation), spec)
	if errors.Is(err, errUncovered) {
		return joint.decision, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("assess command: %w", err)
	}
	return joint.decision, pair, nil
}

// commandRun binds the authorized command's exit and output to the cited observation, under the conditions
// store.StageReport applies to a committed application.
func (m ProofModel) commandRun(
	ctx context.Context, j proof.Judgment, expectation *proof.Record, spec proof.ActivationSpec,
) (*proof.WitnessRun, error) {
	cited := func(id string) *proof.Record {
		i := slices.IndexFunc(j.Citations, func(r *proof.Record) bool { return r.GetId() == id })
		if id == "" || i < 0 {
			return nil
		}
		return j.Citations[i]
	}
	app := j.Request.GetRequest().GetApplicability()
	run := &proof.WitnessRun{
		Expectation: expectation,
		RecordedObservation: proof.RecordedObservation{
			Observation:   cited(app.ObservationId),
			Applicability: &proof.Record{Id: j.Request.Id + "/applied"},
		},
	}
	obs := run.Observation.GetObservation()
	if obs == nil || obs.Truncated || len(obs.Members) != 1 || obs.Integrity != proofIntact || obs.ExitCode == nil ||
		*obs.ExitCode != 0 {
		return nil, proof.ErrIntegrity
	}
	run.Attempt, run.Manifest = cited(obs.AttemptId), cited(app.ReceiverManifestId)
	capture, err := m.authorizedCommand(ctx, spec)
	if err != nil {
		return nil, err
	}
	var command struct {
		Argv []string `json:"argv"`
		Exit *int32   `json:"exitCode"`
	}
	for _, out := range obs.Members[0].Outputs {
		switch {
		case strings.HasSuffix(out.Name, "-stdout"):
			if run.Output != nil {
				return nil, proof.ErrConflict
			}
			run.Output = out
			if run.Report, err = m.output(ctx, run.Observation, out); err != nil {
				return nil, err
			}
		case strings.HasSuffix(out.Name, "-command"):
			data, readErr := m.output(ctx, run.Observation, out)
			if readErr != nil {
				return nil, readErr
			}
			if command.Exit != nil || json.Unmarshal(data, &command) != nil || command.Exit == nil {
				return nil, proof.ErrIntegrity
			}
		}
	}
	if run.Output == nil || command.Exit == nil || !slices.Equal(command.Argv, capture) {
		return nil, proof.ErrIntegrity
	}
	run.CommandExit, run.Current, run.Complete = command.Exit, true, true
	return run, nil
}

// output reads through the proof catalog, which checks the observation link, scope, run, size and digest.
func (m ProofModel) output(ctx context.Context, rec *proof.Record, out *v1.ProofRecord_Output) ([]byte, error) {
	page, err := m.Reader.ReadProofs(ctx, m.Access, &v1.ProofsGetRequest{
		Version: proof.Version,
		Root:    &v1.ProofsGetRequest_Change{Change: rec.Scope.GetChange()},
		Selector: &v1.ProofsGetRequest_Artifact{
			Artifact: &v1.ProofsGetRequest_ArtifactSelector{ObservationId: rec.Id, Output: out},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("read %s of %s: %w", out.GetName(), rec.Id, err)
	}
	return page.GetArtifact(), nil
}

// authorizedCommand is the command of the Task evidence this activation froze.
func (m ProofModel) authorizedCommand(ctx context.Context, spec proof.ActivationSpec) ([]string, error) {
	reader, ok := m.Reader.(interface {
		Epic(context.Context, string) (store.ChangeRow, error)
	})
	if !ok {
		return nil, proof.ErrUnavailable
	}
	change, err := reader.Epic(ctx, spec.Change)
	if err != nil {
		return nil, fmt.Errorf("read authorized task: %w", err)
	}
	for _, task := range change.Tasks {
		if fmt.Sprintf("T%d", task.Seq) != spec.Task || task.Generation != spec.Generation {
			continue
		}
		item, itemErr := task.StageEvidence(spec.TaskStage, spec.TaskVersion, spec.Slot)
		if itemErr != nil {
			return nil, fmt.Errorf("authorized evidence: %w", itemErr)
		}
		data, encodeErr := json.Marshal(item)
		if encodeErr != nil {
			return nil, fmt.Errorf("encode authorized evidence: %w", encodeErr)
		}
		if spec.EvidenceDigest == fmt.Sprintf("%x", sha256.Sum256(data)) {
			return item.Capture, nil
		}
	}
	return nil, proof.ErrStale
}
