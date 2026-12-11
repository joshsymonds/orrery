package store

import (
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// The capture pending-work tests use invented captures: a step that asks for each, and fixed times in unix
// seconds.
const (
	pendingCaptureStep  = "step-capture-asks"
	pendingCaptureOther = "step-capture-other"
)

// pendingCaptureAt returns the fixed time at offset seconds after the test's epoch.
func pendingCaptureAt(offset int64) time.Time {
	return time.Unix(1700005000+offset, 0)
}

// storeAtVersion returns a store over a copy of the migrated store file stepped down to version, and the goose provider
// of the embedded migrations on the store's database, for a test of the migration after version. Open would run every
// migration after version, so the store is made here with no migration run, and the test moves it with the provider.
// Its database is closed at the end of the test.
func storeAtVersion(t *testing.T, version int64) (*Store, *goose.Provider) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("sub migrations fs: %v", err)
	}
	stepped := sql.OpenDB(newConnector(path + "?_synchronous=OFF"))
	stepped.SetMaxOpenConns(1)
	steppedProvider, err := goose.NewProvider(goose.DialectSQLite3, stepped, migrations)
	if err != nil {
		t.Fatalf("goose provider: %v", err)
	}
	if _, err := steppedProvider.DownTo(t.Context(), version); err != nil {
		t.Fatalf("Down to %d: %v", version, err)
	}
	if err := stepped.Close(); err != nil {
		t.Fatalf("close the stepping connection: %v", err)
	}

	connector := &trackedConnector{inner: newConnector(path + "?_synchronous=OFF")}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store at version %d: %v", version, err)
		}
	})
	// The read pool opens the file as Open's does, so a read of the store at version sees each committed write.
	readConnector := &trackedConnector{
		inner:    newConnector(readOnlyDSNBusy(path, BusyTimeout.Milliseconds())),
		readPool: true,
	}
	readDB := sql.OpenDB(readConnector)
	readDB.SetMaxOpenConns(readConns)
	readDB.SetMaxIdleConns(readConns)
	t.Cleanup(func() {
		if err := readDB.Close(); err != nil {
			t.Errorf("close read pool at version %d: %v", version, err)
		}
	})
	slow := &slowCalls{now: time.Now, logger: slog.New(slog.DiscardHandler)}
	s := &Store{
		db:            &pool{DB: db, slow: slow},
		connector:     connector,
		read:          &pool{DB: readDB, slow: slow},
		readConnector: readConnector,
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatalf("goose provider: %v", err)
	}
	return s, provider
}

// TestPendingWorkRecordCaptureAddWritesRow checks that AddCapture begins the capture's pending work in its write: a
// row under the asking step, of kind capture, named for the capture, with the capture's event, started at its
// creation and not yet ended.
func TestPendingWorkRecordCaptureAddWritesRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openPendingStore(t)
	created := pendingCaptureAt(100)
	if err := s.AddCapture(ctx, Capture{
		ID: "cap-begun", Epic: "orrery-pending/begun", Repository: "/repo-pending", Step: pendingCaptureStep,
		Role: "step", Runner: "local", Commit: "abc1234", Argv: []string{"true"}, Limit: 60, Created: created,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}

	open, err := s.OpenWork(ctx, pendingCaptureStep)
	if err != nil {
		t.Fatalf("OpenWork: %v", err)
	}
	want := []PendingWork{{
		Session: pendingCaptureStep, Kind: "capture", Work: "cap-begun", Event: "capture:cap-begun", Started: created,
	}}
	if !reflect.DeepEqual(open, want) {
		t.Errorf("OpenWork(%s) after AddCapture = %+v, want %+v", pendingCaptureStep, open, want)
	}
}

// TestPendingWorkRecordCaptureFailedAddLeavesNeither checks that when AddCapture fails at the pending work's insert,
// the capture is not stored and no pending work of the capture is added. The failure is a pending_work row already
// under the capture's kind and work, which the insert cannot repeat.
func TestPendingWorkRecordCaptureFailedAddLeavesNeither(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openPendingStore(t)
	const clash = "cap-clash"
	if _, err := s.fixtureExec(ctx, `INSERT INTO pending_work (session, kind, work, event, started, ended)
		VALUES (?, 'capture', ?, 'capture:cap-clash', ?, 0)`,
		pendingCaptureOther, clash, pendingCaptureAt(10).Unix(),
	); err != nil {
		t.Fatalf("seed pending work %s: %v", clash, err)
	}

	err := s.AddCapture(ctx, Capture{
		ID: clash, Epic: "orrery-pending/clash", Repository: "/repo-pending", Step: pendingCaptureStep,
		Role: "step", Runner: "local", Commit: "abc1234", Argv: []string{"true"}, Limit: 60,
		Created: pendingCaptureAt(200),
	})
	if err == nil {
		t.Fatalf("AddCapture of %s over a pending row of its kind and work: no error, want one", clash)
	}

	if _, err := s.Capture(ctx, clash); !errors.Is(err, ErrNoCapture) {
		t.Errorf("Capture %s after the failed AddCapture: err = %v, want ErrNoCapture", clash, err)
	}
	var captures int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM evidence_captures WHERE id = ?`, clash).
		Scan(&captures); err != nil {
		t.Fatalf("count captures %s: %v", clash, err)
	}
	if captures != 0 {
		t.Errorf("evidence_captures rows for %s = %d after the failed AddCapture, want 0", clash, captures)
	}
	var session string
	if err := s.db.QueryRowContext(ctx,
		`SELECT session FROM pending_work WHERE kind = 'capture' AND work = ?`, clash,
	).Scan(&session); err != nil {
		t.Fatalf("read pending work %s: %v", clash, err)
	}
	if session != pendingCaptureOther {
		t.Errorf("pending work %s is under %q after the failed AddCapture, want the seeded %q", clash, session,
			pendingCaptureOther)
	}
	if open, err := s.OpenWork(ctx, pendingCaptureStep); err != nil || len(open) != 0 {
		t.Errorf("OpenWork(%s) after the failed AddCapture = %+v, %v, want none", pendingCaptureStep, open, err)
	}
}

// TestPendingWorkRecordCaptureMigrationRecordsUndelivered migrates a store at version 222 holding four invented
// captures: one running, one ended and settled, one ended and unsettled, and one delivered. Up through 00223 records
// the three undelivered ones as pending work of their step, begun at their creation, and ends only the settled one, at
// its end. The delivered capture has no pending work.
func TestPendingWorkRecordCaptureMigrationRecordsUndelivered(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 222)
	type seedCapture struct {
		id        string
		created   int64
		ended     int64
		delivered int
		settled   int
	}
	seeds := []seedCapture{
		{id: "cap-running", created: pendingCaptureAt(100).Unix()},
		{id: "cap-settled", created: pendingCaptureAt(110).Unix(), ended: pendingCaptureAt(120).Unix(), settled: 1},
		{id: "cap-unsettled", created: pendingCaptureAt(130).Unix(), ended: pendingCaptureAt(140).Unix()},
		{
			id: "cap-delivered", created: pendingCaptureAt(150).Unix(), ended: pendingCaptureAt(160).Unix(),
			settled: 1, delivered: 1,
		},
	}
	for _, c := range seeds {
		state := "ended"
		if c.ended == 0 {
			state = "running"
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO evidence_captures (id, epic, repository, step, role, runner,
			commit_sha, argv, files, limit_seconds, state, created, ended, delivered, settled)
			VALUES (?, 'orrery-pending/migrate', '/repo-pending', ?, 'step', 'local', 'abc1234', '[]', '[]', 60,
			?, ?, ?, ?, ?)`,
			c.id, pendingCaptureStep, state, c.created, c.ended, c.delivered, c.settled,
		); err != nil {
			t.Fatalf("seed capture %s: %v", c.id, err)
		}
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00223: %v", err)
	}

	open, err := s.OpenWork(ctx, pendingCaptureStep)
	if err != nil {
		t.Fatalf("OpenWork after Up: %v", err)
	}
	want := []PendingWork{
		{Session: pendingCaptureStep, Kind: "capture", Work: "cap-running", Event: "capture:cap-running",
			Started: pendingCaptureAt(100)},
		{Session: pendingCaptureStep, Kind: "capture", Work: "cap-settled", Event: "capture:cap-settled",
			Started: pendingCaptureAt(110), Ended: pendingCaptureAt(120)},
		{Session: pendingCaptureStep, Kind: "capture", Work: "cap-unsettled", Event: "capture:cap-unsettled",
			Started: pendingCaptureAt(130)},
	}
	if !reflect.DeepEqual(open, want) {
		t.Errorf("pending work after Up = %+v, want %+v", open, want)
	}
}
