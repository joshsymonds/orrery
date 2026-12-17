package store

import "testing"

// CountHostHealth returns how many health messages host has stored, counted on the store's read connection, so the
// store_test package can see the rows SaveHostHealth wrote and pruned.
func CountHostHealth(t *testing.T, s *Store, host string) int {
	t.Helper()
	var n int
	err := s.read.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM host_health WHERE host = $1", host).Scan(&n)
	if err != nil {
		t.Fatalf("count health messages of %s: %v", host, err)
	}
	return n
}
