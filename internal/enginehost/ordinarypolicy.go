package enginehost

import (
	"slices"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// The experiment moves independent decisions to the combined candidate.
// Refuse an unsupported agreement before commissioning any work. In
// particular it cannot replace a separately named evidence judge.
func ordinaryCovered(row store.ChangeRow, bindings []proof.StageBinding) bool {
	if len(row.Requirements) == 0 {
		return false
	}
	for _, req := range row.Requirements {
		if req.Item.Judge != "verifier" || len(req.Item.Capture) == 0 {
			return false
		}
	}
	var review, fulfillment bool
	for _, b := range bindings {
		if !b.Scope.Required || !slices.Contains(b.Scope.Phases, "claim") || !slices.Contains(b.Scope.Phases, "check") {
			continue
		}
		switch b.Stage {
		case "release":
			review = review || !b.Scope.AfterRelease
		case fulfillmentStage:
			fulfillment = true
		}
	}
	return review && fulfillment
}
