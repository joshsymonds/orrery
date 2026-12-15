package main

import "github.com/joshsymonds/orrery/internal/enginehost"

// An installed operator uses the same launcher as the controller. Never
// combine private approval with a separately injected effect.
func (p ProofServicePorts) bindLoss(installation *enginehost.ProofInstallation) {
	switch {
	case p.Operator != nil && p.Transaction == nil && p.Effect == nil:
		installation.Loss = enginehost.NewProofIntervention(p.Operator)
	case p.Operator == nil && p.Transaction != nil && p.Effect != nil:
		installation.Loss = p.Transaction(p.Effect)
	default:
		installation.Loss = nil
	}
}
