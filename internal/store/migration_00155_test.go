package store

import (
	"context"
	"testing"
)

// storedEpicRow returns the epic claimEpic as the store reads it back.
func storedEpicRow(t *testing.T, s *Store) ChangeRow {
	t.Helper()
	row, err := s.Epic(context.Background(), claimEpic)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	return row
}
