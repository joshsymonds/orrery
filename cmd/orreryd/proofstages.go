package main

import (
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/proof"
)

// NewProofStages belongs to the private daemon host. No RPC or pin installs it.
func (*sessionHost) NewProofStages(service proof.StageService) enginehost.ProofStages {
	return enginehost.NewProofStages(service)
}
