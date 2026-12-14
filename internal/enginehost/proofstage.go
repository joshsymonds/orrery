package enginehost

import "github.com/joshsymonds/orrery/internal/proof"

// ProofStages keeps a missing lifecycle service explicitly unavailable.
type ProofStages struct{ proof.StageService }

// NewProofStages supplies the inactive default for either lifecycle runner.
func NewProofStages(service proof.StageService) ProofStages {
	if service == nil {
		service = proof.UnavailableStages{}
	}
	return ProofStages{StageService: service}
}
