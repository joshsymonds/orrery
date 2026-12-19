// Package ledgertest creates disposable PostgreSQL controllers for delivery tests.
package ledgertest

import (
	"database/sql"
	_ "embed"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

//go:embed schema.sql
var schema string

// New creates a fresh private database. Its path can be used to reconnect.
func New(t *testing.T) (string, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "controller")
	if !pgtest.Seed(t, path) {
		t.Fatal("expected a new private controller")
	}
	db := pgtest.Admin(t, path)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), schema); err != nil {
		t.Fatalf("install experimental delivery ledger: %v", err)
	}
	return path, db
}
