package enginehost

import "github.com/joshsymonds/orrery/internal/proof"

// ProofRunServices is an explicit construction seam, independent of Serve.
// A test can replace any single service without launching physical work.
type ProofRunServices struct {
	Coordinator proof.Coordinator
	Ownership   proof.OwnershipStore
	Executor    proof.PhysicalExecutor
	Resolver    proof.InputResolver
	Model       proof.Responder
	Application proof.ApplicationService
}

// StagedProofRuns installs no workers or routes.
func StagedProofRuns() ProofRunServices {
	off := proof.UnavailableRuns{}
	return ProofRunServices{
		Coordinator: off,
		Ownership:   off,
		Executor:    off,
		Resolver:    off,
		Model:       off,
		Application: off,
	}
}
