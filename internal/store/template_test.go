package store

import (
	"database/sql"
	"embed"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// SQLite schema assets remain test inputs for legacy import coverage.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

//go:embed schema.sql
var freshSchema string

func noSync() Option                         { return WithSynchronous(SynchronousOff) }
func seedMigrated(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }

// sqliteSnapshot materializes the frozen source schema for migration tests.
// It never opens or creates a controller database.
func sqliteSnapshot(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), freshSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

// fixturePath recovers the location used by openEpicStore to reopen its database.
func fixturePath(s *Store) string {
	return filepath.Join(filepath.Dir(filepath.Dir(s.proofReads.blobs)), "orrery.db")
}
