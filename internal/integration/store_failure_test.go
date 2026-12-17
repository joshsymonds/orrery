package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// storeUnavailableLog is the message orreryd logs when it serves hooks and notifications without its store.
const storeUnavailableLog = "store unavailable"

// storeOpenLog is the log line orreryd writes once its store is open and migrated, before its first tidy.
const storeOpenLog = `msg="store open"`

// mirrorDroppedLog is the message orreryd logs when a store write is dropped.
const mirrorDroppedLog = "mirror sync dropped"

// corruptStoreBytes is invalid location JSON. A locator holding it must stay byte-identical.
const corruptStoreBytes = "this is not a PostgreSQL locator, it is plain text kept for the test\n"

// assertPaneReads requests a permission and fails unless the pane reads waiting. It then finishes the turn and fails
// unless the pane reads done. The hooks reach orreryd and set the pane's options through the node, with no notice.
func (f *storeFixture) assertPaneReads(t *testing.T, daemon *orreryProcess) {
	t.Helper()
	f.session.requestPermission(t)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateWaiting))
	f.session.finishTurn(t, exampleLastMessage)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateDone))
}

// assertHooksStillReach requests a permission and fails unless the pane reads waiting and its waiting notice arrives. It
// then finishes the turn and fails unless the pane reads done.
func (f *storeFixture) assertHooksStillReach(t *testing.T, daemon *orreryProcess) {
	t.Helper()
	f.session.requestPermission(t)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateWaiting))
	waiting := noticeOf(t, f.notices.receive(t))
	question := readOption(t, f.client, f.pane, protocol.OptionQuestion)
	want := notice{state: string(protocol.StateWaiting), title: exampleTitle, body: question}
	if question == "" || waiting != want {
		t.Fatalf("waiting notice %+v, want state waiting, title %q, body %q", waiting, exampleTitle, question)
	}

	f.session.finishTurn(t, exampleLastMessage)
	waitForOption(t, daemon, f.client, f.pane, protocol.OptionState, string(protocol.StateDone))
}

// paneRowDone checks for a single completed session for the given pane.
func paneRowDone(t *testing.T, path, pane string) bool {
	t.Helper()
	db := openStoreReadOnly(t, path)
	rows, readErr := sqlcgen.New(db).ListSessions(t.Context())
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if readErr != nil {
		t.Fatalf("list sessions: %v", readErr)
	}
	return len(rows) == 1 && rows[0].Pane == pane && rows[0].State == string(protocol.StateDone)
}

// prepareStore creates a migrated store at path and closes it.
func prepareStore(t *testing.T, path string) {
	t.Helper()
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("prepare store: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatalf("close prepared store: %v", err)
	}
}

// holdWriteLock takes the write lock of the store at path on a second connection and returns the function that
// releases it.
func holdWriteLock(t *testing.T, path string) func() {
	t.Helper()
	conn := lockConnection(t, path)
	if err := beginFixtureWrite(t.Context(), conn); err != nil {
		t.Fatalf("take write lock: %v", err)
	}
	return lockRelease(t, conn)
}

func lockConnection(t *testing.T, path string) *sql.Conn {
	t.Helper()
	conn, err := openStoreForInspection(t, path).Conn(t.Context())
	if err != nil {
		t.Fatalf("open lock connection: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			t.Errorf("close lock connection: %v", err)
		}
	})
	return conn
}

func beginFixtureWrite(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, "SELECT orrery_internal.begin_write()")
	return err
}

func lockRelease(t *testing.T, conn *sql.Conn) func() {
	t.Helper()
	ctx := context.WithoutCancel(t.Context()) // Cleanup runs after the test context is canceled.
	release := sync.OnceFunc(func() {
		if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
			t.Errorf("release write lock: %v", err)
		}
		if err := conn.Close(); err != nil {
			t.Errorf("close lock connection: %v", err)
		}
	})
	t.Cleanup(release)
	return release
}

func requireBusyWriter(t *testing.T, conn *sql.Conn) {
	t.Helper()
	var got bool
	if err := conn.QueryRowContext(t.Context(), "SELECT pg_try_advisory_xact_lock(1)").Scan(&got); err != nil || got {
		t.Fatalf("competing writer acquired=%t, err=%v", got, err)
	}
}

func TestWriteLockContendedHandoff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "store.db")
	prepareStore(t, path)
	first := lockConnection(t, path)
	fixture := lockConnection(t, path)
	if err := beginFixtureWrite(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	requireBusyWriter(t, fixture)
	var pid int
	if err := fixture.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	acquired := make(chan error, 1)
	go func() { acquired <- beginFixtureWrite(t.Context(), fixture) }()
	// Release only once PostgreSQL confirms the fixture is blocked by this connection.
	waitUntil(t, func() bool {
		select {
		case err := <-acquired:
			t.Fatalf("fixture returned before first writer released: %v", err)
		default:
		}
		var blocked bool
		if err := first.QueryRowContext(t.Context(), "SELECT pg_backend_pid() = ANY(pg_blocking_pids($1))", pid).
			Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		return blocked
	})
	if _, err := first.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatalf("release first writer: %v", err)
	}
	if err := <-acquired; err != nil {
		t.Fatalf("fixture handoff: %v", err)
	}
	release := lockRelease(t, fixture)
	requireBusyWriter(t, first)
	release()
	if err := beginFixtureWrite(t.Context(), first); err != nil {
		t.Fatalf("reacquire after fixture rollback: %v", err)
	}
	lockRelease(t, first)()
	t.Log("competing writer reacquired write lock after fixture rollback")
}

func TestOrrerydServesHooksWithMissingStore(t *testing.T) {
	t.Parallel()
	f := newStoreFixture(t)
	locator := f.dbPath + ".postgres"
	if err := os.Remove(locator); err != nil {
		t.Fatal(err)
	}
	daemon := f.startOrreryd(t)
	f.assertPaneReads(t, daemon)
	out := daemon.stop(t)
	wantExit(t, out, 0)
	if !strings.Contains(out.stderr, storeUnavailableLog) {
		t.Fatalf("missing unavailable log: %s", out.stderr)
	}
	for _, path := range []string{f.dbPath, locator} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created unprovisioned store %s: %v", path, err)
		}
	}
}

func TestOrrerydServesHooksWithCorruptStore(t *testing.T) {
	t.Parallel()
	f := newStoreFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.dbPath), 0o700); err != nil {
		t.Fatalf("make store directory: %v", err)
	}
	if err := os.WriteFile(f.dbPath+".postgres", []byte(corruptStoreBytes), 0o600); err != nil {
		t.Fatalf("write corrupt store: %v", err)
	}
	daemon := f.startOrreryd(t)

	f.assertPaneReads(t, daemon)

	out := daemon.stop(t)
	wantExit(t, out, 0)
	if !strings.Contains(out.stderr, storeUnavailableLog) {
		t.Fatalf("stderr %q, want a log that the store is unavailable", out.stderr)
	}
	got, err := os.ReadFile(f.dbPath + ".postgres")
	if err != nil {
		t.Fatalf("read corrupt store: %v", err)
	}
	if !bytes.Equal(got, []byte(corruptStoreBytes)) {
		t.Fatalf("corrupt store was modified: got %q", got)
	}
}

func TestOrrerydServesHooksWithTooNewStore(t *testing.T) {
	t.Parallel()
	f := newStoreFixture(t)
	prepareStore(t, f.dbPath)
	db := pgtest.Admin(t, f.dbPath)
	defer db.Close()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(t.Context(), "UPDATE orrery_internal.controller_schema SET version=999"); err != nil {
		t.Fatal(err)
	}
	daemon := f.startOrreryd(t)

	f.assertPaneReads(t, daemon)

	out := daemon.stop(t)
	wantExit(t, out, 0)
	if !strings.Contains(out.stderr, storeUnavailableLog) {
		t.Fatalf("stderr %q, want a log that the store is unavailable", out.stderr)
	}
	var version, rows int
	if err := conn.QueryRowContext(t.Context(), "SELECT version, (SELECT count(*) FROM sessions) FROM orrery_internal.controller_schema").
		Scan(&version, &rows); err != nil ||
		version != 999 ||
		rows != 0 {
		t.Fatalf("newer store version=%d sessions=%d: %v", version, rows, err)
	}
}

func TestOrrerydServesHooksWithWriteLockedStore(t *testing.T) {
	t.Parallel()
	f := newStoreFixture(t)
	prepareStore(t, f.dbPath)
	// A busy timeout of 0 fails each locked write at once, so the test waits out no timeout.
	daemon := f.startOrreryd(t, "--store-busy-timeout", "0s")
	// The lock is taken once orreryd has opened the store. Taken during the open, it would make the open fail.
	daemon.waitForStoreOpen(t)
	release := holdWriteLock(t, f.dbPath)

	// The waiting notice still arrives: the transition reaches orreryd whether or not its row is stored.
	f.assertHooksStillReach(t, daemon)

	// The next heartbeat of the node rewrites the pane's row once the lock is freed, so orreryd stops after the row reads
	// done, and the store it stops on holds that row.
	release()
	waitUntil(t, func() bool { return paneRowDone(t, f.dbPath, f.pane) })
	out := daemon.stop(t)
	wantExit(t, out, 0)
	if strings.Contains(out.stderr, storeUnavailableLog) {
		t.Fatalf("stderr %q: the migrated store should open", out.stderr)
	}
	rows, err := sqlcgen.New(openStoreForInspection(t, f.dbPath)).ListSessions(t.Context())
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(rows) != 1 || rows[0].Pane != f.pane || rows[0].State != string(protocol.StateDone) {
		t.Fatalf("session rows after the lock freed = %+v, want pane %s stored done", rows, f.pane)
	}
}
