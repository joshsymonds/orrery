package suite

import (
	"encoding/json"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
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
	approval := func(id, attempt string) journeys.Event {
		e := wakeReview(attempt, wakeMerge, attempt)
		var got ordinaryReviewed
		if err := json.Unmarshal(e.Data, &got); err != nil {
			t.Fatal(err)
		}
		got.Change, got.Caller = id, "step-"+attempt
		e.Data = routeJSON(t, got)
		return e
	}
	reviews := []journeys.Event{
		approval(director.ChangeID, "review-a"), greeting,
		approval(director.JointChangeID, "review-b"), farewell,
	}
	if !groupReviews(reviews, wakeMerge) {
		t.Fatal("rejected separate approvals")
	}
	step := &v1.EpicStep{Id: "step-review-a", Agent: "verifier", End: "done", ReadOnly: true}
	if !groupReviewer(reviews, director.ChangeID, []*v1.EpicStep{step}) ||
		groupReviewer(reviews, director.JointChangeID, []*v1.EpicStep{step}) {
		t.Fatal("approval is not bound to the Change's recorded step")
	}
	step.End = "stopped"
	if groupReviewer(reviews, director.ChangeID, []*v1.EpicStep{step}) {
		t.Fatal("credited an interrupted reviewer")
	}
	reviews[1].Attempt, reviews[3].Attempt = "review-b", "review-a"
	if groupReviews(reviews, wakeMerge) {
		t.Fatal("exchanged the reviewers of two Changes")
	}
	reviews[1].Attempt = "review-a"
	if groupReviews(reviews, wakeMerge) {
		t.Fatal("credited one verifier attempt with both Changes")
	}
}

func TestGroupHoldPublicationControls(t *testing.T) {
	t.Parallel()
	cases, err := selectCases("delivery-publication", true)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(cases))
	for _, c := range cases {
		got = append(got, c.Name)
	}
	want := []string{
		"commission-grouped", "commission-overlap", commissionCLI, "delivery-group-hold",
		groupfailName, publishCutCase, publishLostCase,
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("publication cases %v, want %v", got, want)
	}
}
