package store

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The integrated review takes each item's Requirement from its place on the
// assignment (kinds.AssignmentSubjects). Acceptance must store each accepted
// item there exactly, before the supporting evidence.
func TestAcceptedItemsKeepTheirRequirementsPlace(t *testing.T) {
	t.Parallel()
	s := graphStore(t)
	request := graphProposal()
	assignChange(t, request.Proposed.Changes[0], func(spec *enginev1.EpicContract) {
		spec.Requirements[1].Item.Conclusion = "The server half answers."
		spec.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{{
			Kind: "capture", Capture: []string{"scripts/bench"}, Limit: 60, Judge: "reviewer",
			Conclusion: "The interface stays fast.",
		}}
	})
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())

	row := executionHead(t, s, graphFirstID, phaseAccepted)
	task := row.Tasks[0]
	items := slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence)
	if len(row.Requirements) != 2 || len(task.Requirements) != 2 || len(items) != 3 {
		t.Fatalf("requirements %+v, links %v, items %+v", row.Requirements, task.Requirements, items)
	}
	for i, requirement := range row.Requirements {
		if task.Requirements[i] != requirement.ID || !evidence.Current(requirement.Item, items[i]) {
			t.Errorf("place %d holds %s %+v, want %s %+v", i, task.Requirements[i], items[i], requirement.ID,
				requirement.Item)
		}
	}
}
