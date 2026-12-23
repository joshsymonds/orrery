package postgres

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// socketDir returns a test directory whose path is short enough to hold a
// server's Unix socket, even when TMPDIR is a long worktree path.
func socketDir(t *testing.T) string {
	t.Helper()
	if len(os.Getenv("TMPDIR"))+len(t.Name())+len("/XXXXXXXXXX/001/.s.PGSQL.5432") >= 104 {
		t.Setenv("TMPDIR", "/tmp")
	}
	return t.TempDir()
}

// Start a private local server, regardless of any service configured in the
// environment.
func cluster(t *testing.T, settings string) string {
	t.Helper()
	root := socketDir(t)
	data := filepath.Join(root, "data")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "PG") })
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s failed: %v, %s", name, err, out)
		}
	}
	run("initdb", "-D", data, "-U", "fixture", "--no-locale", "-E", "UTF8", "--auth-local=trust", "--auth-host=reject")
	config := "listen_addresses=''\nunix_socket_directories='" + strings.ReplaceAll(root, "'", "''") + "'\n"
	if err := os.WriteFile(filepath.Join(data, "postgresql.auto.conf"), []byte(config+settings), 0o600); err != nil {
		t.Fatal(err)
	}
	run("pg_ctl", "-D", data, "-w", "-l", filepath.Join(root, "log"), "start")
	t.Cleanup(func() { run("pg_ctl", "-D", data, "-w", "-m", "fast", "stop") })
	return root
}

func TestRejectUnsafeDurability(t *testing.T) {
	cfg := Config{Socket: cluster(t, "fsync=off\n"), Database: "postgres", Role: "fixture", Connections: 1}
	pool, err := cfg.OpenPool(t.Context())
	if pool != nil {
		if closeErr := pool.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("expected refusal of non-durable database, got %v", err)
	}
}

func TestWriteVisibility(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Socket: cluster(t, ""), Database: "postgres", Role: "fixture", Connections: 1}
	pool, err := cfg.OpenPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, file := range []string{"baseline.sql", "changes.sql"} {
		ddl, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.ExecContext(ctx, string(ddl)); err != nil {
			t.Fatal(err)
		}
	}
	writer := Writer{Pool: pool, Receipts: &Receipts{}}
	stop := errors.New("refuse this write")
	record := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO events(session_id,kind,at,payload) VALUES ($1,'prompt',1,'{}')", "s")
		return err
	}
	changes, err := writer.Write(ctx, nil, func(tx *sql.Tx) error {
		if err := record(tx); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) || changes.Seq != 0 || len(changes.Sessions) != 0 {
		t.Fatalf("refused write returned %+v, %v", changes, err)
	}
	changes, err = writer.Write(ctx, []string{"events", "prompt_states"}, record)
	if err != nil || changes.Seq != 1 || !slices.Equal(changes.Sessions, []string{"s"}) {
		t.Fatalf("committed write returned %+v, %v", changes, err)
	}
	if pool.Stats().InUse != 0 {
		t.Error("connection still held after write")
	}
	var count int
	if err := pool.QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil || count != 1 {
		t.Fatalf("persisted %d events, %v", count, err)
	}
	// Resolve a lost reply by unique commit token, including the single-slot case.
	for _, commit := range []bool{false, true} {
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var token string
		if err := tx.QueryRowContext(ctx, "INSERT INTO orrery_internal.commit_tokens DEFAULT VALUES RETURNING token::text").
			Scan(&token); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		lost := errors.New("socket lost")
		err = writer.resolve(ctx, token, lost)
		if commit && err != nil || !commit && !errors.Is(err, lost) {
			t.Errorf("resolve committed=%t returned %v", commit, err)
		}
	}
	if err := writer.resolve(ctx, "invalid", stop); !errors.Is(err, ErrCommitUnknown) || errors.Is(err, stop) {
		t.Errorf("unresolved outcome should not expose a retryable error, got %v", err)
	}
	t.Run("independent receipt", func(t *testing.T) {
		independentReceipt(t, cfg, pool)
	})
	t.Run("failed commit", func(t *testing.T) {
		failedCommit(t, writer)
	})
	t.Run("canceled before commit", func(t *testing.T) {
		writeCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		delta, writeErr := writer.Write(writeCtx, nil, func(tx *sql.Tx) error {
			if insertErr := record(tx); insertErr != nil {
				return insertErr
			}
			cancel()
			return nil
		})
		if !errors.Is(writeErr, context.Canceled) || delta.Seq != 0 || pool.Stats().InUse != 0 {
			t.Fatalf("canceled transaction returned %+v, %v", delta, writeErr)
		}
	})
	if err = pool.QueryRowContext(ctx, "SELECT count(*) FROM events").Scan(&count); err != nil || count != 1 {
		t.Fatalf("lost or leaked a write after failed commits, got %d events, %v", count, err)
	}
}

func failedCommit(t *testing.T, writer Writer) {
	t.Helper()
	ctx := t.Context()
	delta, err := writer.Write(ctx, nil, func(tx *sql.Tx) error {
		_, insertErr := tx.ExecContext(ctx, `
			CREATE TEMP TABLE conflict(id integer UNIQUE DEFERRABLE INITIALLY DEFERRED);
			INSERT INTO events(session_id,kind,at,payload) VALUES ('s','prompt',2,'{}');
			INSERT INTO conflict VALUES (1),(1)`)
		return insertErr
	})
	var failure *pgconn.PgError
	if !errors.As(err, &failure) || failure.Code != "23505" || delta.Seq != 0 || len(delta.Sessions) != 0 {
		t.Fatalf("deferred constraint failure returned %+v, %v", delta, err)
	}
}

func independentReceipt(t *testing.T, cfg Config, background *sql.DB) {
	t.Helper()
	ctx := t.Context()
	client, err := cfg.OpenPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := client.ExecContext(ctx, "SET lock_timeout = '250ms'"); err != nil {
		t.Fatal(err)
	}
	prompt := Writer{Pool: background, Scope: Prompt}
	receipt := Writer{Pool: client, Scope: Receipt}
	_, err = prompt.Write(ctx, nil, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT orrery_internal.next_cursor('prompt_states')"); err != nil {
			return err
		}
		_, err := receipt.Write(ctx, nil, func(admission *sql.Tx) error {
			_, err := admission.ExecContext(ctx, `INSERT INTO client_messages
				(id,device,device_seq,kind,target,body,received,state,state_at)
				VALUES ('msg','web',1,'say','session:s','',1,'sent',1)`)
			return err
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConnectionBoundary(t *testing.T) {
	for _, host := range []string{"", "localhost", "relative", "/tmp,otherhost"} {
		cfg := Config{Socket: host, Database: "postgres", Role: "fixture", Connections: 1}
		if _, err := cfg.OpenPool(t.Context()); !errors.Is(err, ErrConfig) {
			t.Errorf("accepted socket %q or attempted a connection, got %v", host, err)
		}
	}
}

// The crash boundary matters even with synchronous commit. An uncommitted
// transaction and one whose reply was lost must produce opposite results.
func TestCommitReceiptsAcrossCrash(t *testing.T) {
	ctx := t.Context()
	root := cluster(t, "")
	cfg := Config{Socket: root, Database: "postgres", Role: "fixture", Connections: 1}
	pool, err := cfg.OpenPool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = Initialize(ctx, pool); err != nil {
		t.Fatal(err)
	}
	writer := Writer{Pool: pool, Receipts: &Receipts{}}
	var kept, aborted string
	for range 3 {
		if _, err = writer.Write(ctx, nil, func(*sql.Tx) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err = pool.QueryRowContext(ctx, "SELECT count(*), min(token) FROM orrery_internal.commit_tokens").
		Scan(&n, &kept); err != nil ||
		n != 1 {
		t.Fatalf("expected one latest receipt, got %d: %v", n, err)
	}
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = tx.QueryRowContext(ctx, "INSERT INTO orrery_internal.commit_tokens DEFAULT VALUES RETURNING token").
		Scan(&aborted); err != nil {
		t.Fatal(err)
	}
	restart := exec.CommandContext(
		ctx,
		"pg_ctl",
		"-D",
		filepath.Join(root, "data"),
		"-w",
		"-m",
		"immediate",
		"-l",
		filepath.Join(root, "log"),
		"restart",
	)
	restart.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "PG") })
	if out, restartErr := restart.CombinedOutput(); restartErr != nil {
		t.Fatalf("restart: %v %s", restartErr, out)
	}
	_ = tx.Rollback()
	lost := errors.New("lost commit reply")
	if err = writer.resolve(ctx, kept, lost); err != nil {
		t.Fatalf("committed receipt: %v", err)
	}
	if err = writer.resolve(ctx, aborted, lost); !errors.Is(err, lost) {
		t.Fatalf("uncommitted receipt: %v", err)
	}
}
