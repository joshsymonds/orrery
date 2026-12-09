package server

import (
	"reflect"
	"testing"
	"time"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestAfterReleaseMarkServedOnEpicRead stores an epic whose first Requirement's item is marked read after release, whose
// second Requirement's item is not, and whose third names no item. Epics.Get serves each Requirement's mark in contract
// order: true for the marked item alone, and false for the others, the unmarked one and the one with no item.
func TestAfterReleaseMarkServedOnEpicRead(t *testing.T) {
	t.Parallel()
	store := &epicStoreFake{stored: []*enginev1.StoredEpic{
		storedEpicOf("repoa/marked", "accepted", epicsAgo(2*time.Hour),
			&enginev1.EpicRequirement{
				Id: "R1", Text: "the release lands", Kind: "check",
				Item: &enginev1.EvidenceItem{
					Kind: "capture", Capture: []string{"scripts/release"}, Conclusion: "synthetic conclusion one",
					AfterRelease: true,
				},
			},
			&enginev1.EpicRequirement{
				Id: "R2", Text: "the suite passes", Kind: "check",
				Item: &enginev1.EvidenceItem{
					Kind: "test", Capture: []string{"scripts/check"}, Tests: []string{"internal/synthetic/x_test.go"},
					Conclusion: "synthetic conclusion two",
				},
			},
			&enginev1.EpicRequirement{Id: "R3", Text: "the docs read well", Kind: "review"},
		),
	}}
	client := epicStoreServe(t, &epicsFake{}, store)

	got := epicsGet(t, client, "repoa/marked")
	marks := make([]bool, 0, len(got.GetRequirements()))
	for _, requirement := range got.GetRequirements() {
		marks = append(marks, requirement.GetAfterRelease())
	}
	if want := []bool{true, false, false}; !reflect.DeepEqual(marks, want) {
		t.Fatalf("served after_release marks = %v, want %v", marks, want)
	}
}
