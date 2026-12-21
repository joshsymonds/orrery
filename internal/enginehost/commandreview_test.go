package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

type commandReviewSteps struct {
	witnessSteps
	end string
}

func (s *commandReviewSteps) Start(ctx context.Context, start StepStart) (string, error) {
	id, err := s.witnessSteps.Start(ctx, start)
	if err != nil {
		return id, err
	}
	row := s.rows[id]
	row.End, row.Reason, row.Result = s.end, "no terminal results returned", ""
	s.rows[id] = row
	return id, nil
}

func TestCommandVerifierReturnFailure(t *testing.T) {
	t.Parallel()
	for _, end := range []string{stepLoopEndChecksFailed, stepLoopEndDone, stepStoppedEnd, stepRestartedEnd, "failed"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			f := newAssessFixture("")
			steps := &commandReviewSteps{end: end, witnessSteps: witnessSteps{rows: map[string]store.StepRow{}}}
			f.model.Steps, f.model.Reader = steps, steps
			req := f.judgment.Request
			req.GetRequest().Operation = &v1.ProofRecord_Request_Review{
				Review: &v1.ProofRecord_Review{ObservationIds: []string{"obs"}, ExpectationIds: []string{"exp"}},
			}
			f.model.Start.Revision = "tip"
			_, err := (CommandReviewer{ProofModel: f.model}).Review(
				t.Context(),
				proof.ReviewInput{Request: req, Witness: &proof.WitnessContext{}, CommandExit: new(int32),
					Assertions: []proof.Assertion{{Expectation: f.expectation.GetExpectation()}}},
			)
			if steps.starts != 1 || err == nil {
				t.Fatalf("starts %d, err %v", steps.starts, err)
			}
			switch end {
			case stepLoopEndChecksFailed, stepLoopEndDone:
				if rejectedAssessment(err) == "" ||
					(end == stepLoopEndChecksFailed && !strings.Contains(err.Error(), "no terminal results")) {
					t.Fatalf("lost the verifier's return failure: %v", err)
				}
			default:
				if rejectedAssessment(err) != "" || !errors.Is(err, proof.ErrUnavailable) {
					t.Fatalf("interruption became a review issue: %v", err)
				}
			}
		})
	}
}
