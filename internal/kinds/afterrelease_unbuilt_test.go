package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// afterReleaseItem returns an evidence item marked read after release: a capture, which the mark may name, with conclusion.
func afterReleaseItem() evidence.Item {
	const conclusion = "the release lands"
	item := evidenceItem(conclusion)
	item.Kind = evidence.KindCapture
	item.AfterRelease = true
	return item
}

func TestAfterReleaseMarkLeftOutOfUnbuilt(t *testing.T) {
	t.Parallel()
	plain := store.ChangeRequirement{ID: "R1", Text: "the suite passes", Item: evidenceItem("the suite passes")}
	marked := store.ChangeRequirement{ID: "R2", Text: "the release lands", Item: afterReleaseItem()}
	cases := []struct {
		name         string
		requirements []store.ChangeRequirement
		storedBase   string
		wantUnbuilt  []string
	}{
		{
			name:         "marked Requirement alone is not unbuilt",
			requirements: []store.ChangeRequirement{marked},
			storedBase:   "base-2",
		},
		{
			name:         "unmarked Requirement beside a marked one is still named",
			requirements: []store.ChangeRequirement{plain, marked},
			storedBase:   "base-2",
			wantUnbuilt:  []string{"R1 is claimed by no task a passed batch integrated"},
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
			if got := IntegratedUnbuilt(rows); !reflect.DeepEqual(got, tc.wantUnbuilt) {
				t.Errorf("Unbuilt() = %v, want %v", got, tc.wantUnbuilt)
			}
		})
	}
}
