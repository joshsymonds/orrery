package main

import (
	"context"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only the proofreplay build installs this private entry.
var proofReplayEntry func(string) error

// startProofRuns requires an explicit trusted recipe resolver and a ruled
// capture host. Ordinary evidence sessions never select it from project pins.
func (h *sessionHost) startProofRuns(ctx context.Context, st *store.Store, recipe enginehost.ProofRecipe, resolver proof.InputResolver, model proof.Responder, auth proof.RunAuthority) error {
	if !enginehost.FleetRuled(h.pools) {
		return proof.ErrUnavailable
	}
	h.proofRuns = enginehost.NewProofCoordinator(st, h.captures, recipe, resolver, model)
	return h.proofRuns.Resume(ctx, auth)
}
