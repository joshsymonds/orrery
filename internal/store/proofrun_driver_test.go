package store

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

func TestProofPlacementUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "placement.db")
	seedMigrated(t, path)
	db := sql.OpenDB(newConnector(path + "?_foreign_keys=on"))
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	dir, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 247); err != nil {
		t.Fatal(err)
	}
	const definition = "SELECT sql FROM sqlite_schema WHERE name='proof_placements'"
	var upgraded, baseline string
	if err := db.QueryRowContext(ctx, definition).Scan(&upgraded); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("placement survived downgrade", err)
	}
	if _, err := provider.UpTo(ctx, 248); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, definition).Scan(&upgraded); err != nil {
		t.Fatal(err)
	}
	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fresh.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := fresh.db.DB.QueryRowContext(ctx, definition).Scan(&baseline); err != nil || baseline != upgraded {
		t.Fatal(err, baseline, upgraded)
	}
}
