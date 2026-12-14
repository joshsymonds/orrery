package main

import "github.com/joshsymonds/orrery/internal/enginehost"

// BindFleetProof supplies the optional private factory before OpenFleetRuntime.
// Resolve state just as the session listener does. A missing or mismatched
// installation disables only exercise, never the ordinary pool.
func BindFleetProof(cfg *enginehost.FleetCutoverConfig, private enginehost.ProofInstallation) {
	cfg.Factories.Proof = nil
	if cfg.Getenv == nil {
		return
	}
	dir, err := stateDirOf(cfg.Getenv)
	if err == nil && dir == cfg.StateDir {
		private.Bind(&cfg.Factories)
	}
}
