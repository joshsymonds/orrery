package enginehost

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// The experiment moves independent decisions to the combined candidate.
// Refuse an unsupported agreement before commissioning any work. In
// particular it cannot replace a separately named evidence judge.
//
// The private integrate replays only pre-release test items on the base, and
// the reviewer's witness carries only their command output. An item read
// after release, or one that collects artifacts or names supplied files,
// would reach the reviewer without its evidence. The private controller
// drives only the ungated release and fulfillment boundaries, so required
// proof bound anywhere else would never be judged.
func ordinaryCovered(row store.ChangeRow, bindings []proof.StageBinding) bool {
	if len(row.Requirements) == 0 || row.ProofPin == nil {
		return false
	}
	for _, req := range row.Requirements {
		if !ordinaryTestItem(req.Item) {
			return false
		}
	}
	release, fulfillment, ok := ordinaryBindings(bindings)
	return ok && ordinaryObligations(row.ProofPin.Effective.Obligations, release, fulfillment)
}

func ordinaryTestItem(item evidence.Item) bool {
	return item.Judge == "verifier" && item.Kind == evidence.KindTest && !item.AfterRelease &&
		len(item.Capture) != 0 && len(item.Tests) != 0 && len(item.Artifacts) == 0 && len(item.Supplied) == 0
}

// ordinaryBindings returns the one required release binding due before publication and the one required
// fulfillment binding, each selecting both claims and checks. Any other binding refuses the policy.
func ordinaryBindings(bindings []proof.StageBinding) (proof.StageBinding, proof.StageBinding, bool) {
	var release, fulfillment proof.StageBinding
	for _, b := range bindings {
		if b.Gate != "" || len(b.Checks) != 0 || !b.Scope.Required ||
			!slices.Contains(b.Scope.Phases, "claim") || !slices.Contains(b.Scope.Phases, checkPart) {
			return release, fulfillment, false
		}
		switch {
		case b.Stage == "release" && release.Stage == "" && !b.Scope.AfterRelease:
			release = b
		case b.Stage == fulfillmentStage && fulfillment.Stage == "":
			fulfillment = b
		default:
			return release, fulfillment, false
		}
	}
	return release, fulfillment, release.Stage != "" && fulfillment.Stage != ""
}

// ordinaryObligations requires that each boundary judge a required pre-release claim as a claim and a required
// pre-release check as a check. Every required obligation is judged at fulfillment, and before publication too
// unless it is due only after release.
func ordinaryObligations(obligations []proof.Obligation, release, fulfillment proof.StageBinding) bool {
	type judged struct{ stage, phase string }
	seen := map[judged]bool{}
	for _, ob := range obligations {
		if !ob.Scope.Required {
			continue
		}
		for _, b := range []proof.StageBinding{release, fulfillment} {
			phase, bound := judgedPhase(b, ob)
			switch {
			case bound && !ob.Scope.AfterRelease:
				seen[judged{b.Stage, phase}] = true
			case !bound && (b.Stage == fulfillmentStage || !ob.Scope.AfterRelease):
				return false
			}
		}
	}
	for _, b := range []proof.StageBinding{release, fulfillment} {
		if !seen[judged{b.Stage, "claim"}] || !seen[judged{b.Stage, checkPart}] {
			return false
		}
	}
	return true
}

// judgedPhase is the phase a binding's inventory gives the obligation: its first phase the binding selects.
func judgedPhase(b proof.StageBinding, ob proof.Obligation) (string, bool) {
	i := slices.IndexFunc(ob.Scope.Phases, func(phase string) bool { return slices.Contains(b.Scope.Phases, phase) })
	if i < 0 {
		return "", false
	}
	return ob.Scope.Phases[i], true
}
