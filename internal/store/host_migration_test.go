package store

import (
	"path/filepath"
	"reflect"
	"testing"
)

// sessionHostsOf returns the host of every sessions row of s, by row id.
func sessionHostsOf(t *testing.T, s *Store) map[string]string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT id, host FROM sessions`)
	if err != nil {
		t.Fatalf("read session hosts: %v", err)
	}
	defer rows.Close()
	hosts := map[string]string{}
	for rows.Next() {
		var id, host string
		if err := rows.Scan(&id, &host); err != nil {
			t.Fatalf("scan session host: %v", err)
		}
		hosts[id] = host
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate session hosts: %v", err)
	}
	return hosts
}

// TestHostMigrationRefusesEmptyName checks that NameUnhostedSessions refuses an empty name with an error and writes
// nothing: the rows that have the empty host still do.
func TestHostMigrationRefusesEmptyName(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	if _, err := s.fixtureExec(ctx, `INSERT INTO sessions (id, server, pane) VALUES ('pane-1', '', '%1')`); err != nil {
		t.Fatalf("insert pane row: %v", err)
	}

	named, err := s.NameUnhostedSessions(ctx, "")
	if err == nil {
		t.Fatalf("NameUnhostedSessions with an empty name = %d rows named and no error, want an error", named)
	}
	if named != 0 {
		t.Fatalf("NameUnhostedSessions with an empty name named %d rows, want none", named)
	}
	if got, want := sessionHostsOf(t, s), map[string]string{"pane-1": ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts after the refused name = %v, want %v", got, want)
	}
}
