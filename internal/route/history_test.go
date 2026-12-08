package route_test

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// markedRead is row after it was read.
func markedRead(row store.NoticeHistoryRow) store.NoticeHistoryRow {
	row.Read = true
	return row
}

// withoutIDs returns rows with their ids cleared, so they compare with the rows a test wants.
func withoutIDs(rows []store.NoticeHistoryRow) []store.NoticeHistoryRow {
	out := slices.Clone(rows)
	for i := range out {
		out[i].ID = 0
	}
	return out
}

// checkHistory asserts the rows s holds, newest first, ids aside.
func checkHistory(t *testing.T, s *store.Store, want ...store.NoticeHistoryRow) {
	t.Helper()
	got, err := s.NoticeHistory(t.Context(), 0)
	if err != nil {
		t.Fatalf("list notice history: %v", err)
	}
	if !slices.Equal(withoutIDs(got), want) {
		t.Errorf("notice history = %+v, want %+v", withoutIDs(got), want)
	}
}
