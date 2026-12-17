package postgres

import (
	"database/sql"
	"errors"
	"os/exec"
	"testing"
)

func TestImportedController(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Socket: cluster(t, ""), Database: "postgres", Role: "fixture", Connections: 1}
	admin, err := cfg.OpenPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closePool(t, admin) })
	if _, err = admin.ExecContext(ctx, "CREATE DATABASE imported"); err != nil {
		t.Fatal(err)
	}
	cfg.Database = "imported"
	// The Go code reads the schema version and digest written by the
	// standalone importer. Neither side copies constants from the test.
	const setup = `
import os, sqlite3, sys
from pathlib import Path
import psycopg
from migrate import import_snapshot
for key in list(os.environ):
    if key.startswith("PG"):
        del os.environ[key]
path = Path(sys.argv[1]) / "snapshot.db"
db = sqlite3.connect(path)
db.executescript(Path("../schema.sql").read_text())
db.execute("INSERT INTO sessions(id,server,pane) VALUES ('imported','test','pane')")
db.commit()
db.close()
with psycopg.connect(host=sys.argv[1], user="fixture", dbname="imported", autocommit=True) as pg:
    import_snapshot(path, pg)
`
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", setup, cfg.Socket)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Fatalf("import fixture: %v: %s", runErr, out)
	}
	reader, err := cfg.OpenController(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closePool(t, reader) })
	var id string
	if err = reader.QueryRowContext(ctx, "SELECT id FROM sessions").Scan(&id); err != nil || id != "imported" {
		t.Fatalf("imported session = %q, %v", id, err)
	}
}

func TestControllerBoundary(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Socket: cluster(t, ""), Database: "postgres", Role: "fixture", Connections: 1}
	admin, err := cfg.OpenPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closePool(t, admin) })
	checkRefused := func() {
		t.Helper()
		pool, openErr := cfg.OpenController(ctx, false)
		if pool != nil {
			closePool(t, pool)
		}
		if !errors.Is(openErr, ErrSchema) {
			t.Fatalf("expected incompatible store, got %v", openErr)
		}
	}
	checkRefused()
	if err = Initialize(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if err = Initialize(ctx, admin); !errors.Is(err, ErrSchema) {
		t.Fatalf("initialized an existing controller, got %v", err)
	}
	reader, err := cfg.OpenController(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closePool(t, reader) })
	writer, err := cfg.OpenController(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closePool(t, writer) })
	tx, err := reader.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			t.Error(rollbackErr)
		}
	}()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil || count != 0 {
		t.Fatalf("initial read returned %d, %v", count, err)
	}
	_, err = (Writer{Pool: writer}).Write(ctx, nil, func(w *sql.Tx) error {
		const insert = "INSERT INTO events(session_id,kind,at,payload) VALUES ('s','prompt',1,'{}')"
		_, insertErr := w.ExecContext(ctx, insert)
		return insertErr
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil || count != 0 {
		t.Fatalf("reader lost its snapshot, got %d, %v", count, err)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE orrery_internal.controller_schema SET version=7"); err == nil {
		t.Fatal("read connection allowed a write")
	}
	if _, err = admin.ExecContext(ctx, "UPDATE orrery_internal.controller_schema SET version=version+1"); err != nil {
		t.Fatal(err)
	}
	checkRefused()
}

func closePool(t *testing.T, pool *sql.DB) {
	t.Helper()
	if err := pool.Close(); err != nil {
		t.Error(err)
	}
}
