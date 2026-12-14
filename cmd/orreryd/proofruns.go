package main

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// StartProofRuns requires an explicit trusted recipe resolver and a ruled
// capture host. Ordinary evidence sessions never select it from project pins.
func (h *sessionHost) StartProofRuns(
	ctx context.Context,
	st *store.Store,
	recipe enginehost.ProofRecipe,
	resolver proof.InputResolver,
	model proof.Responder,
	auth proof.RunAuthority,
) error {
	if !enginehost.FleetRuled(h.pools) {
		return proof.ErrUnavailable
	}
	h.proofRuns = enginehost.NewProofCoordinator(st, h.captures, recipe, resolver, model)
	if err := h.proofRuns.Resume(ctx, auth); err != nil {
		return fmt.Errorf("resume proofs: %w", err)
	}
	return nil
}
