package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPathUsesXDGStateHome(t *testing.T) {
	t.Parallel()
	env := map[string]string{"XDG_STATE_HOME": "/xdg", "HOME": "/home/user"}
	got, err := Path(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want := filepath.Join("/xdg", "orrery", "orrery.db")
	if got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}

func TestPathFallsBackToHome(t *testing.T) {
	t.Parallel()
	env := map[string]string{"HOME": "/home/user"}
	got, err := Path(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	want := filepath.Join("/home/user", ".local", "state", "orrery", "orrery.db")
	if got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
}

func TestPathErrorsWhenNoHomeOrXDG(t *testing.T) {
	t.Parallel()
	if _, err := Path(func(string) string { return "" }); err == nil {
		t.Fatal("Path with neither XDG_STATE_HOME nor HOME: want error, got nil")
	}
}

func tableNames(t *testing.T, s *Store) map[string]bool {
	t.Helper()
	rows, err := s.db.Query(`SELECT tablename FROM pg_tables WHERE schemaname='public'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	return names
}

func TestOpenDoesNotCreateOrChangeSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	if _, err := Open(t.Context(), path); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing location: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected store file")
	}
	if err := os.WriteFile(path, []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), path); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("stale file: %v", err)
	}
	seedMigrated(t, path)
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "legacy" {
		t.Fatal("old database changed")
	}
}

func TestWriterWaitRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(t.Context(), path, WithBusyTimeout(0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	held, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback()
	if _, err = held.ExecContext(t.Context(), "SELECT pg_advisory_xact_lock(3)"); err != nil {
		t.Fatal(err)
	}
	_, _, err = s.StoreClientMessage(t.Context(), admissionMessage())
	if !Busy(err) {
		t.Fatalf("expected lock timeout, got %v", err)
	}
	if err = held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, duplicate, err := s.StoreClientMessage(t.Context(), admissionMessage()); err != nil || duplicate {
		t.Fatalf("retry duplicate=%v err=%v", duplicate, err)
	}
}

func TestOpenRefusesNegativeBusyTimeoutBeforeCreatingTheFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(context.Background(), filepath.Join(dir, "orrery.db"), WithBusyTimeout(-time.Millisecond))
	if err == nil {
		s.Close()
		t.Fatal("Open with a negative busy timeout: want error, got nil")
	}
	if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("store directory after refused Open: stat err %v, want not exist", statErr)
	}
}

func TestOpenRefusesUnknownSynchronousModeBeforeCreatingTheFile(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "orrery.db")
	s, err := Open(context.Background(), path, WithSynchronous("SOMETIMES"))
	if err == nil {
		s.Close()
		t.Fatal("Open with synchronous SOMETIMES: want error, got nil")
	}
	if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("store directory after refused Open: stat err %v, want not exist", statErr)
	}
}
