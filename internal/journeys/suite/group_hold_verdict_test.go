package suite

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys"
)

func TestGroupHoldSelection(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("case-delivery-group-hold", true)
	if err != nil || len(cases) != 1 {
		t.Fatalf("delivery-group-hold: %v", err)
	}
	for _, name := range []string{"held-peer", "solo-authority", "publication", "delivery-work", "verification-work", "go-test-invocations"} {
		if !slices.Contains(cases[0].Required, name) {
			t.Errorf("missing %s", name)
		}
	}
}

// The same head and two distinct sets of observations still need separate
// approvals by the verifier attempts assigned to the two Changes.
func TestCommissionGroupReviewOwner(t *testing.T) {
	t.Parallel()
	greeting, farewell := wakeFact("greeting-reviewed", wakeMerge), wakeFact("farewell-reviewed", wakeMerge)
	greeting.Attempt, farewell.Attempt = "review-a", "review-b"
	reviews := []journeys.Event{
		wakeReview("review-a", wakeMerge, "a"), greeting,
		wakeReview("review-b", wakeMerge, "b"), farewell,
	}
	if !groupReviews(reviews, wakeMerge) {
		t.Fatal("rejected separate approvals")
	}
	reviews[3].Attempt = "review-a"
	if groupReviews(reviews, wakeMerge) {
		t.Fatal("credited one verifier attempt with both Changes")
	}
}
