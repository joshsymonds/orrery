package kinds

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only a project gate in the same reviewed base can be implemented by a
// composition binding. An explicit contract command always stays literal.
func compositionChecks(epic store.ChangeRow, stage string) []string {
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
