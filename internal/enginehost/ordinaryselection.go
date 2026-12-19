package enginehost

import (
	"slices"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/kinds"
)

// forcedExecutionBasis labels a selection the private controller made without a model. The record says who chose
// the run and why. It grants no credit and asserts nothing about sampling: the floor, the obligation and the binding
// still decide whether the run must be fresh or independent.
const forcedExecutionBasis = "controller forced execution"

// onlyExecution is called after phase exclusions and restored decisions. A
// required first measurement without alternatives can be commissioned by the
// controller. Credit still requires a scoped assessment of the actual result.
func (p *pendingSelection) onlyExecution(in StageInventory) *v1.ProofRecord_Disposition {
	m := p.member
	if p.needsJudgment() ||
		len(m.Prior) != 0 || len(m.Set.Inputs.Unknowns) != 0 || m.Set.Execution.GetGeneration() != 1 ||
		m.Set.Inputs.Actual.GetDigest() == "" || !m.Obligation.GetObligation().GetRequired() ||
		!in.Binding.Scope.Required || !slices.Contains(in.Binding.Scope.Phases, m.Set.Inputs.Receiver.GetPhase()) {
		return nil
	}
	for i := range in.Members {
		if i != p.index && in.shares(i, p.index) {
			return nil
		}
	}
	return &v1.ProofRecord_Disposition{
		ObligationId: m.Obligation.Id,
		State:        v1.ProofRecord_OUTCOME_PENDING,
		Action:       string(kinds.ActRun),
		Reason: "Controller forced execution: the binding requires this measurement and no eligible observation, " +
			"producer or shared execution is available. Credit still requires an assessment of the actual result.",
		Coverage: &v1.ProofRecord_Coverage{
			Kind:    "obligations",
			Basis:   forcedExecutionBasis,
			Members: []string{m.Obligation.Id},
		},
	}
}

func (p *pendingSelection) needsJudgment() bool {
	return p.saved || p.focused || p.excluded || p.member.Supersedes != "" || p.member.producer.Stage != ""
}
