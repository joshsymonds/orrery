package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// CommandReviewer retains the distinction between an interrupted verifier
// and a rejected return. Command steps have fresh IDs, so ProofModel's
// stable witness identification replay does not supply their terminal cause.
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

// Review distinguishes a rejected verifier response from a failure to run the verifier.
func (c CommandReviewer) Review(ctx context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	model := c.ProofModel
	if model.Steps == nil {
		return nil, proof.ErrUnavailable
	}
	step := &commandStep{EvidenceSteps: model.Steps}
	model.Steps = step
	answer, err := model.Review(ctx, in)
	if err == nil || step.id == "" || ctx.Err() != nil ||
		(!errors.Is(err, proof.ErrInvalid) && !errors.Is(err, proof.ErrUnavailable)) {
		return answer, err
	}
	reader, ok := model.Reader.(interface {
		Step(context.Context, string) (store.StepRow, error)
	})
	if !ok {
		return nil, err
	}
	row, readErr := reader.Step(ctx, step.id)
	if readErr != nil {
		return nil, fmt.Errorf("read command verifier %s: %w", step.id, readErr)
	}
	if !model.matchesCommandStep(row, step.id) {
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
