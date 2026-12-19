package director_test

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestProposeDefaultRoster(t *testing.T) {
	t.Parallel()
	w := newWorld(t, proposedRecord())
	if err := director.ProposeDefaultRoster(
		t.Context(),
		w.call,
		filepath.Join(t.TempDir(), "greeting"),
		journeyHost,
		requestAt(),
	); err != nil {
		t.Fatal(err)
	}
	agreement := only(t, w.contracts.proposes, "contract_propose").GetContract()
	change := only(t, only(t, w.delivery.decisions, "plan_decide").GetProposed().GetChanges(), "plan")
	spec, err := store.DeliverySpecification(change)
	if err != nil {
		t.Fatal(err)
	}
	if len(agreement.GetReviewers()) != 0 || len(spec.GetReviewers()) != 0 {
		t.Errorf("unexpected overrides in agreement %v or Change %v", agreement.GetReviewers(), spec.GetReviewers())
	}
}
