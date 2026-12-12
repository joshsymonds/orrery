package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// afterReleaseItem returns an evidence item marked read after release: a capture, which the mark may name, with conclusion.
func afterReleaseItem(conclusion string) evidence.Item {
	item := evidenceItem(conclusion)
	item.Kind = evidence.KindCapture
	item.AfterRelease = true
	return item
}

// TestAfterReleaseMarkLeftOutOfUnbuilt decides the proof that an epic is built for Requirements where one is marked read
// after release. A marked Requirement is left out of what must be green before release: Unbuilt names neither a marked
// Requirement that is not green at the stored base nor one that names no item, and Recapture does not list it, while an
// unmarked Requirement beside it is still named and recaptured.
func TestAfterReleaseMarkLeftOutOfUnbuilt(t *testing.T) {
	t.Parallel()
	plain := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	marked := store.ChangeRequirement{ID: "R2", Text: "the release lands", Item: afterReleaseItem("the release lands")}
	cases := []struct {
		name          string
		requirements  []store.ChangeRequirement
		storedBase    string
		wantUnbuilt   []string
		wantRecapture []string
	}{
		{
			name:         "marked Requirement alone is neither unbuilt nor recaptured",
			requirements: []store.ChangeRequirement{marked},
			storedBase:   "base-2",
		},
		{
			name:          "unmarked Requirement beside a marked one is still named and recaptured",
			requirements:  []store.ChangeRequirement{plain, marked},
			storedBase:    "base-2",
			wantUnbuilt:   []string{"R1 is not green at the stored base base-2"},
			wantRecapture: []string{"R1"},
		},
		{
			name:         "marked Requirement at the epic's base is not unbuilt",
			requirements: []store.ChangeRequirement{marked},
			storedBase:   "base-1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := Rows{Epic: store.ChangeRow{
				Base: "base-1", StoredBase: tc.storedBase, Requirements: tc.requirements,
			}}
			if got := Unbuilt(rows); !reflect.DeepEqual(got, tc.wantUnbuilt) {
				t.Errorf("Unbuilt() = %v, want %v", got, tc.wantUnbuilt)
			}
			if got := Recapture(rows); !reflect.DeepEqual(got, tc.wantRecapture) {
				t.Errorf("Recapture() = %v, want %v", got, tc.wantRecapture)
			}
		})
	}
}
