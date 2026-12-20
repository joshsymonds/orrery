package enginehost

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

// A pre-start placement may have been saved before the old request
// failed its ownership check. Reuse the capture and grant. Only the exact
// superseded list can be narrowed, and never after Start.
func replacementPlacement(w proof.RunWork, saved ProofPlacement) (ProofPlacement, error) {
	equal := func(a, b *v1.ProofRecord_Consumer) bool { return proto.Equal(a, b) }
	want := w.Source.Execution.Consumers
	for _, attempt := range []*v1.ProofRecord_Attempt{saved.Initial, saved.Current} {
		if attempt == nil || attempt.Generation != w.Generation ||
			attempt.ManifestId != w.Source.Execution.ManifestId ||
			attempt.AttemptId != saved.Current.GetAttemptId() ||
			attempt.Run != saved.Current.GetRun() ||
			!slices.EqualFunc(attempt.Consumers, saved.Current.Consumers, equal) {
			return saved, proof.ErrStale
		}
	}
	if slices.EqualFunc(saved.Initial.Consumers, want, equal) {
		return saved, nil
	}
	if !slices.EqualFunc(saved.Initial.Consumers, w.OriginalConsumers, equal) {
		return saved, proof.ErrStale
	}
	saved.Initial = proto.CloneOf(saved.Initial)
	saved.Current = proto.CloneOf(saved.Current)
	saved.Initial.Consumers, saved.Current.Consumers = want, want
	return saved, nil
}

func (p *proofChecks) narrowPlacement(
	ctx context.Context, w proof.RunWork, saved ProofPlacement,
) (ProofPlacement, error) {
	next, err := replacementPlacement(w, saved)
	if err != nil || next.Initial == saved.Initial {
		return saved, err
	}
	before, err := placementBytes(saved)
	if err != nil {
		return saved, err
	}
	after, err := placementBytes(next)
	if err != nil {
		return saved, err
	}
	if err = p.Ledger.NarrowProofPlacement(
		ctx,
		w.Fence,
		saved.Current.Run,
		saved.Current.Capture,
		before,
		after,
	); err != nil {
		return saved, fmt.Errorf("narrow replacement checkpoint: %w", err)
	}
	return next, nil
}
