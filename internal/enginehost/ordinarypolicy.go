package enginehost

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// ValidateDeliveryPolicy checks the pinned declaration at commissioning. Loading an archive
// or resolving a writer upgrade alone cannot establish coverage of a new delivery.
func ValidateDeliveryPolicy(row store.ChangeRow) error {
	if row.ProofStages == nil || row.ProofPin == nil {
		return fmt.Errorf(
			"delivery requires %s and %s at the reviewed base: %w",
			proof.DeclarationPath,
			proof.StagePolicyPath,
			proof.ErrInvalid,
		)
	}
	policy, err := row.ProofStages.Policy(row.ProofPin)
	if err != nil {
		return fmt.Errorf("delivery policy: %w", err)
	}
	return validateCoverage(row, policy.Bindings)
}

func validateCoverage(row store.ChangeRow, bindings []proof.StageBinding) error {
	named := false
	for _, req := range row.Requirements {
		named = named || len(req.Item.Artifacts) > 0
		if !reviewedRequirement(req.Item) {
			return fmt.Errorf(
				"requirement %s needs a pre-release verifier command with test files for a test or named outputs for a capture. Separate judges and supplied files need independent evidence: %w",
				req.ID,
				proof.ErrInvalid,
			)
		}
	}
	baseline, witness, candidate := taskEvidenceBindings(bindings)
	if baseline != witness || witness != candidate {
		return fmt.Errorf(
			"task evidence requires baseline, isolated witness and candidate bindings together: %w",
			proof.ErrInvalid,
		)
	}
	release, fulfillment, ok := ordinaryBindings(bindings)
	if !ok || len(row.Requirements) == 0 || row.ProofPin == nil ||
		!ordinaryObligations(row.ProofPin.Effective, release, fulfillment, named) {
		return fmt.Errorf(
			"delivery must cover required claims and checks on the candidate and at fulfillment. Check the bindings in %s: %w",
			proof.StagePolicyPath,
			proof.ErrInvalid,
		)
	}
	return nil
}

func reviewedRequirement(item evidence.Item) bool {
	if item.Judge != "verifier" || item.AfterRelease || len(item.Supplied) != 0 || len(evidence.Check(item)) != 0 {
		return false
	}
	return item.Kind == evidence.KindTest || item.Kind == evidence.KindCapture && len(item.Artifacts) > 0
}

// taskEvidenceBindings distinguishes a policy that assesses captures at release from
// one that also requires an assessment of the baseline, isolated witness and candidate.
func taskEvidenceBindings(bindings []proof.StageBinding) (baseline, witness, candidate bool) {
	for _, b := range bindings {
		switch b.Stage {
		case TaskBaseline:
			baseline = true
		case TaskWitness:
			witness = true
		case TaskCandidate:
			candidate = true
		}
	}
	return baseline, witness, candidate
}

// HasTaskEvidence reports whether a missing task assessment must stop the work.
func HasTaskEvidence(bindings []proof.StageBinding) bool {
	baseline, witness, candidate := taskEvidenceBindings(bindings)
	return baseline || witness || candidate
}

const (
	integrateBinding = "integrate"
	taskBinding      = "task"
)

// ordinaryBindings returns the one required release binding due before publication and the one required
// fulfillment binding, each selecting both claims and checks. Task and composition bindings keep their own gates.
func ordinaryBindings(bindings []proof.StageBinding) (proof.StageBinding, proof.StageBinding, bool) {
	var release, fulfillment proof.StageBinding
	for _, b := range bindings {
		switch b.Stage {
		case TaskGate, TaskBaseline, TaskWitness, TaskCandidate, integrateBinding, "round", "take_main":
			continue
		case taskBinding, "green", "integration", "conflict":
			// An older name must match a live binding with the same required work.
			if !equivalentBinding(b, bindings) {
				return release, fulfillment, false
			}
			continue
		}
		if b.Gate != "" || len(b.Checks) != 0 || !b.Scope.Required ||
			!slices.Contains(b.Scope.Phases, "claim") {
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

func equivalentBinding(b proof.StageBinding, bindings []proof.StageBinding) bool {
	stage := map[string]string{taskBinding: TaskGate, "green": TaskGate, "integration": integrateBinding, "conflict": "round"}[b.Stage]
	return slices.ContainsFunc(bindings, func(live proof.StageBinding) bool {
		return live.Stage == stage && live.Gate == b.Gate && reflect.DeepEqual(live.Scope, b.Scope) &&
			reflect.DeepEqual(live.Checks, b.Checks)
	})
}

// ordinaryObligations requires that each boundary judge a required pre-release claim as a claim and a required
// pre-release check as a check. Every required obligation is judged at fulfillment, and before publication too
// unless it is due only after release.
func ordinaryObligations(declaration proof.Declaration, release, fulfillment proof.StageBinding, named bool) bool {
	type judged struct{ stage, phase string }
	seen := map[judged]bool{}
	for _, ob := range declaration.Obligations {
		if !ob.Scope.Required {
			continue
		}
		for _, b := range []proof.StageBinding{release, fulfillment} {
			phase, bound := judgedPhase(b, ob)
			switch {
			case bound && !ob.Scope.AfterRelease:
				if phase != "claim" {
					phase = checkPart
				} else if named && !discoversClaims(declaration.Recipes, ob.Recipe) {
					// A phase label alone does not send the Requirement to a reporter.
					continue
				}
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

func discoversClaims(recipes []proof.Recipe, id string) bool {
	return slices.ContainsFunc(recipes, func(r proof.Recipe) bool {
		return r.ID == id && len(r.Discovery) == 1 && r.Discovery[0].Kind == "claim"
	})
}
