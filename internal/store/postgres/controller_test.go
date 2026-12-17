package postgres

import (
	"database/sql"
	"errors"
	"testing"
)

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
