package store

import (
	"testing"
)

func TestBuildBlockMigration(t *testing.T) {
	t.Parallel()
	s, p := storeAtVersion(t, 250)
	if _, err := p.UpByOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM build_blockages").
		Scan(&n); err != nil ||
		n != 0 {
		t.Fatalf("migration invented history: %d %v", n, err)
	}
	if _, err := p.Down(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.db.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sqlite_master WHERE name='build_blockages'").
		Scan(&n); err != nil ||
		n != 0 {
		t.Fatalf("rollback: %d %v", n, err)
	}
}
