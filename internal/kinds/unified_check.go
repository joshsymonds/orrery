package kinds

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only a project gate in the same reviewed base can be implemented by a
// composition binding. An explicit contract command always stays literal.
func compositionChecks(epic store.ChangeRow, stage string) []string {
	if needsLiteralOutput(epic) {
		return nil
	}
	return composedNames(epic, stage)
}

func needsLiteralOutput(epic store.ChangeRow) bool {
	// Composition settles the obligations but does not retain a Done gate's
	// stdout or stderr. Keep a literal check when a reviewer needs that sample.
	for _, reviewer := range epic.Reviewers {
		if reviewer.Enabled && reviewer.GateOutput &&
			(slices.Contains(reviewer.Stage, reviewers.StageEpic) || slices.Contains(reviewer.Stage, reviewers.StageRelease)) {
			return true
		}
	}
	return false
}

func composedNames(epic store.ChangeRow, stage string) []string {
	pin := epic.ProofStages
	if stage == "" || pin == nil || epic.ProofPin == nil || epic.Base != pin.Base ||
		epic.Repository != pin.Repository ||
		epic.Host != pin.Host ||
		pin.Declaration != epic.ProofPin.SHA256 ||
		epic.ProofPin.Overrides != nil {
		return nil
	}
	policy, err := proof.ParseStagePolicy(pin.Original)
	if err != nil {
		return nil
	}
	var names []string
	for _, b := range policy.Bindings {
		if b.Stage != stage {
			continue
		}
		for _, check := range b.Checks {
			if !slices.ContainsFunc(epic.Gates, func(g store.EpicGate) bool { return g.Name == check.Name }) {
				names = append(names, check.Name)
			}
		}
	}
	return names
}

// The decision and the review follow the same check chain once it starts,
// including a check waiting for triage or a rerun after a restart.
func byComposition(bound []string, gate string, index int, run store.NodeRun, checks []store.NodeCheck) bool {
	if !slices.Contains(bound, gate) {
		return false
	}
	_, started := checkByID(checks, store.NodeWorkID(run.ID, run.Attempt, donePart(index)))
	return !started
}
