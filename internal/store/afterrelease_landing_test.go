package store

import (
	"context"
	"testing"
	"time"
)

// TestAfterReleaseLandingClosedShipped: a close as shipped takes its time as the landing of an epic with none, keeps the
// landing of an epic that landed already, and a close of another kind lands nothing. Each landing reads back through
// the epic's row and through EpicMagnumOf.
func TestAfterReleaseLandingClosedShipped(t *testing.T) {
	t.Parallel()
	earlier := time.Unix(1700000500, 0)
	cases := []struct {
		name   string
		kind   string
		landed time.Time
		want   time.Time
	}{
		{name: "unlanded epic takes the close", kind: "shipped", want: closeAt()},
		{name: "landed epic keeps its landing", kind: "shipped", landed: earlier, want: earlier},
		{name: "abandoned close lands nothing", kind: "abandoned", want: time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createEpic(t, s, fullEpic(claimEpic))
			if !tc.landed.IsZero() {
				if err := s.SetEpicLanding(ctx, claimEpic, tc.landed); err != nil {
					t.Fatalf("SetEpicLanding: %v", err)
				}
			}
			if _, err := s.CloseEpic(
				ctx, claimEpic, tc.kind, "", CloserOwner, Maker{By: MakerOwner}, closeAt(),
			); err != nil {
				t.Fatalf("CloseEpic as %s: %v", tc.kind, err)
			}

			if got := closeRow(t, s, claimEpic).Landing; !got.Equal(tc.want) {
				t.Errorf("landing in the epic row = %v, want %v", got, tc.want)
			}
			magnum, err := s.EpicMagnumOf(ctx, claimEpic)
			if err != nil {
				t.Fatalf("EpicMagnumOf: %v", err)
			}
			if !magnum.Landing.Equal(tc.want) {
				t.Errorf("landing in EpicMagnumOf = %v, want %v", magnum.Landing, tc.want)
			}
		})
	}
}
