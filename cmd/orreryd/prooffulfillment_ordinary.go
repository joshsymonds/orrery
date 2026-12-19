package main

import (
	"context"
	"fmt"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// ordinaryFulfillment asks the Design's working Director, in its own conversation, the joint fulfillment assessment a
// fresh verifier step would answer: the same prompt, schema and checks, with read tokens bound to the Director. The
// decision and verdicts return to the joint write exactly as a verifier's do. Only the private ordinary controller has
// a desk; without one this refuses rather than start a verifier.
func (p *stageVerifier) ordinaryFulfillment(
	ctx context.Context,
	j proof.Judgment,
	expectation *proof.Record,
) (*proof.Record, *v1.ProofRecord_Verdicts, error) {
	if p.assessments == nil {
		return nil, nil, fmt.Errorf("%w: no Director desk for fulfillment assessments", proof.ErrUnavailable)
	}
	m, err := p.model(j.Request.GetScope(), j.Request.GetActor())
	if err != nil {
		return nil, nil, err
	}
	defer p.driver.Runs.LogProofTime(j.Request.Scope.Change, "judgment", j.Request.Id, time.Now())
	decision, verdicts, err := p.assessments.ask(ctx, m, j, expectation)
	if err != nil {
		return nil, nil, fmt.Errorf("assessment by the Director: %w", err)
	}
	return decision, verdicts, nil
}
