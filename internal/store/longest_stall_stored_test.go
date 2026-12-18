package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// runPulseVersion is the version of 00224_run_pulse.sql, the migration that adds the grant, longest stall and held time
// of process_runs and the run_rulings table.
const runPulseVersion = 224

// dbBeforeRunPulse returns the path of a migrated store, a connection to it, and the goose provider over that connection,
// with the store stepped down through the Down of 00224_run_pulse.sql, so it stands at the version just before that
// migration. The test moves the store with the provider on its own connection, since a Store counts a row written outside
// its own writes.
func dbBeforeRunPulse(t *testing.T) (string, *sql.DB, *goose.Provider) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	sqliteSnapshot(t, path)
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the migration connection: %v", err)
		}
	})
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("sub migrations fs: %v", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatalf("goose provider: %v", err)
	}
	if _, err := provider.DownTo(t.Context(), runPulseVersion-1); err != nil {
		t.Fatalf("Down to %d: %v", runPulseVersion-1, err)
	}
	return path, db, provider
}

// TestLongestStallStoredMigrationKeepsRuns writes a process run before 00224_run_pulse.sql, then applies it. The run keeps
// every value it was written with, and reads back with no grant and no longest stall or held time, since the migration
// adds those columns empty.
func TestLongestStallStoredMigrationKeepsRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path, db, provider := dbBeforeRunPulse(t)
	res, err := db.ExecContext(ctx, `INSERT INTO process_runs
		(kind, repository, epic, task, argv, command_key, started, ended, run_usec, exit, killed, cpu_usec, peak_bytes, machine)
		VALUES ('capture', 'orrery', 'epic-a', 'task-1', '["go","test","./..."]', 'go test ./...', 1700000000123,
		1700000005456, 5432000, 0, 0, 2000000, 4096, 'vermissian')`)
	if err != nil {
		t.Fatalf("seed process run before 00224: %v", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("id of the seeded run: %v", err)
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00224: %v", err)
	}
	var grant string
	var stall, held sql.NullInt64
	if err = db.QueryRowContext(ctx, "SELECT grant,longest_stall_usec,held_usec FROM process_runs WHERE id=?", id).
		Scan(&grant, &stall, &held); err != nil || grant != "" || stall.Valid ||
		held.Valid {
		t.Fatalf("unexpected pulse after migration: %q %v %v %v", grant, stall, held, err)
	}
	seedMigrated(t, path)
	pgtest.Populate(t, path, `INSERT INTO process_runs
 (id,kind,repository,epic,task,argv,command_key,started,ended,run_usec,exit,killed,cpu_usec,peak_bytes,machine,"grant",longest_stall_usec,held_usec)
 VALUES ($1,'capture','orrery','epic-a','task-1','["go","test","./..."]','go test ./...',1700000000123,1700000005456,5432000,0,0,2000000,4096,'vermissian',$2,$3,$4)`, id, grant, stall, held)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open after Up: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	got, tests, err := s.ProcessRun(ctx, id)
	if err != nil {
		t.Fatalf("ProcessRun %d after Up: %v", id, err)
	}
	want := ProcessRun{
		ID: id, Kind: ProcessRunCapture, Repository: "orrery", Epic: "epic-a", Task: "task-1",
		Argv: []string{"go", "test", "./..."}, CommandKey: "go test ./...", Started: time.UnixMilli(1700000000123),
		Ended: time.UnixMilli(1700000005456), RunUsec: 5_432_000, Exit: ptrTo(0), Killed: ptrTo(false),
		Cost: &GateCost{CPUUsec: 2_000_000, PeakBytes: 4096}, Machine: "vermissian",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProcessRun %d after Up = %+v, want %+v", id, got, want)
	}
	if len(tests) != 0 {
		t.Errorf("ProcessRun %d tests = %+v, want none", id, tests)
	}
}
