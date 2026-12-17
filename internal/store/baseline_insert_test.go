package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

type rejectConnectionChanges struct{}

func (rejectConnectionChanges) Read(Call) {}

func (rejectConnectionChanges) Commit(context.Context, Call) error { return nil }

func (rejectConnectionChanges) Statement(_ context.Context, name string) error {
	if name == "SELECT changes()" {
		return errors.New("connection-local changes unavailable on PostgreSQL")
	}
	return nil
}

func TestBaselineFollowsInsertedCheckOnly(t *testing.T) {
	s := openSyncStore(t)
	s.observer = rejectConnectionChanges{}
	check := NodeCheck{ID: "test", Epic: "epic", Path: "gate", Revision: "r1", SampleNote: "initial"}
	for _, note := range []string{"initial", "duplicate"} {
		check.SampleNote = note
		if err := s.AddNodeCheck(t.Context(), check, time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	row, err := s.NodeCheck(t.Context(), check.ID)
	if err != nil || row.SampleNote != "initial" {
		t.Fatalf("expected original sample after a duplicate insert, got %+v, %v", row, err)
	}
}
