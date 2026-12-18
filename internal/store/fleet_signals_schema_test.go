package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestFleetSignals_Schema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "signals.db")
	sqliteSnapshot(t, path)
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF&_foreign_keys=on"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	fresh := signalObjects(t, db)
	const tablesAndIndexes = 10
	if len(fresh) != tablesAndIndexes {
		t.Fatalf("fresh objects: %v", fresh)
	}
	seedSignalPredecessors(t, db)
	t.Run("fresh", func(t *testing.T) { checkSignalTables(t, db) })
	if _, err = provider.DownTo(ctx, 242); err != nil {
		t.Fatal(err)
	}
	if left := signalObjects(t, db); len(left) != 0 {
		t.Fatalf("Down left %v", left)
	}
	checkSignalPredecessors(t, db)
	t.Log(
		"Down removed only the signal tables and indexes; retained command grant, host health, R1 request, pin and lease",
	)
	if _, err = provider.UpTo(ctx, 243); err != nil {
		t.Fatal(err)
	}
	upgraded := signalObjects(t, db)
	if !slices.Equal(fresh, upgraded) {
		t.Fatalf("fresh %v differs from upgrade %v", fresh, upgraded)
	}
	checkSignalPredecessors(t, db)
	t.Log("Up retained legacy and R1 rows; upgraded tables and indexes identical to fresh")
	t.Run("upgraded", func(t *testing.T) { checkSignalTables(t, db) })
}

func signalObjects(t *testing.T, db *sql.DB) []schemaObject {
	t.Helper()
	return slices.DeleteFunc(schemaObjects(t, db), func(o schemaObject) bool {
		return !strings.HasPrefix(o.name, "signal_")
	})
}

func seedSignalPredecessors(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO command_runs
        (id,caller,host,dir,repository,argv,run,limit_seconds,state,grant_id)
        VALUES (1,'writer','host','dir','paper','[]','[]',7,'running','active');
        INSERT INTO host_health(id,host,host_time,received,health) VALUES (1,'host',1,2,x'0801');
        INSERT INTO fleet_requests VALUES ('r1',1,x'0a027231');
        INSERT INTO fleet_work_pins VALUES ('paper',1,'work','r1');
        INSERT INTO fleet_records VALUES ('lease','r1',1,13,NULL,x'6a00');`)
	if err != nil {
		t.Fatal(err)
	}
}

func checkSignalPredecessors(t *testing.T, db *sql.DB) {
	t.Helper()
	var retained bool
	err := db.QueryRowContext(t.Context(), `SELECT
        (SELECT count(*) FROM command_runs WHERE id=1 AND state='running' AND grant_id='active')=1
        AND (SELECT health FROM host_health WHERE id=1)=x'0801'
        AND (SELECT count(*) FROM fleet_records)=1
        AND (SELECT count(*) FROM fleet_requests)=1
        AND EXISTS (SELECT 1 FROM fleet_work_pins p JOIN fleet_requests r USING(request_id)
          JOIN fleet_records f USING(request_id) WHERE repository='paper' AND work_kind=1 AND work_id='work'
          AND request_id='r1' AND request_pb=x'0a027231' AND record_id='lease' AND record_pb=x'6a00')`).Scan(&retained)
	if err != nil || !retained {
		t.Fatalf("changed predecessor data: %v, %v", retained, err)
	}
}

func checkSignalTables(t *testing.T, db *sql.DB) {
	t.Helper()
	for name, columns := range map[string]string{
		"signal_requester":       "project, requester, arrived_usec, request_id",
		"signal_comparable":      "project, workload, environment, arrived_usec, request_id",
		"signal_keys_by_request": "request_id",
		"signal_by_grant":        "grant_id, attempt_id",
		"signal_sample_window":   "machine_id, incarnation, received_usec, sample_id",
		"signal_sample_boot":     "machine_id, incarnation, boot_id, source, observed_usec, sample_id",
	} {
		var definition string
		err := db.QueryRowContext(t.Context(), "SELECT sql FROM sqlite_master WHERE type='index' AND name=?", name).
			Scan(&definition)
		if err != nil || !strings.HasSuffix(definition, "("+columns+")") {
			t.Fatalf("index %s: %q, %v", name, definition, err)
		}
		t.Log(definition)
	}
	q := sqlcgen.New(sqliteMigrationFixture{db})
	checkSignalRequests(t, q)
	checkSignalAttempts(t, q)
	checkSignalSamples(t, q)
	checkSignalPredecessors(t, db)
}

func checkSignalRequests(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	request := sqlcgen.InsertSignalRequestParams{
		RequestID:   "legacy",
		Project:     "paper",
		Requester:   "writer",
		Workload:    "test",
		Environment: "linux",
		ArrivedUsec: 10,
		RequestPb:   []byte("submitted"),
	}
	if err := q.InsertSignalRequest(ctx, request); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "legacy request", q.InsertSignalRequest(ctx, request))
	key := sqlcgen.InsertSignalWorkKeyParams{Repository: "paper", WorkKind: 5, WorkID: "1", RequestID: "legacy"}
	if err := q.InsertSignalWorkKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "legacy work", q.InsertSignalWorkKey(ctx, key))
	row, err := q.GetSignalWorkRequest(
		ctx,
		sqlcgen.GetSignalWorkRequestParams{Repository: "paper", WorkKind: 5, WorkID: "1"},
	)
	if err != nil || row.RequestID != request.RequestID || string(row.RequestPb) != "submitted" {
		t.Fatalf("work: %v, %v", row, err)
	}
	rows, err := q.ListSignalComparable(
		ctx,
		sqlcgen.ListSignalComparableParams{
			Project:     "paper",
			Workload:    "test",
			Environment: "linux",
			BeforeUsec:  10,
			BeforeID:    "z",
			PageSize:    1,
		},
	)
	if err != nil || len(rows) != 1 || rows[0].RequestID != "legacy" {
		t.Fatalf("comparable: %v, %v", rows, err)
	}
	mine, err := q.ListSignalRequester(
		ctx,
		sqlcgen.ListSignalRequesterParams{
			Project:    "paper",
			Requester:  "writer",
			BeforeUsec: 10,
			BeforeID:   "legacy",
			PageSize:   1,
		},
	)
	if err != nil || len(mine) != 0 {
		t.Fatalf("cursor repeated row: %v, %v", mine, err)
	}
}

func checkSignalAttempts(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	attempt := sqlcgen.InsertSignalAttemptParams{
		RequestID: "legacy",
		AttemptID: "a",
		AttemptNo: 1,
		GrantID:   sql.NullString{String: "active", Valid: true},
	}
	if err := q.InsertSignalAttempt(ctx, attempt); err != nil {
		t.Fatal(err)
	}
	attempt.AttemptNo = 2
	rejectFleetDuplicate(t, "attempt identity", q.InsertSignalAttempt(ctx, attempt))
	attempt.AttemptID, attempt.AttemptNo = "b", 1
	rejectFleetDuplicate(t, "attempt ordinal", q.InsertSignalAttempt(ctx, attempt))
	end := sqlcgen.CompleteSignalAttemptParams{
		RequestID:     "legacy",
		AttemptID:     "a",
		CompletedUsec: sql.NullInt64{Int64: 15, Valid: true},
		FeedbackPb:    []byte("first"),
	}
	if changed, err := q.CompleteSignalAttempt(ctx, end); err != nil || changed != 1 {
		t.Fatalf("completion: %d, %v", changed, err)
	}
	end.FeedbackPb = []byte("replay")
	if changed, err := q.CompleteSignalAttempt(ctx, end); err != nil || changed != 0 {
		t.Fatalf("replayed completion: %d, %v", changed, err)
	}
	got, err := q.ListSignalGrant(ctx, attempt.GrantID)
	if err != nil || len(got) != 1 || string(got[0].FeedbackPb) != "first" {
		t.Fatalf("grant: %v, %v", got, err)
	}
	t.Log("attempt key and ordinal fenced; replay did not overwrite completed feedback")
}

func checkSignalSamples(t *testing.T, q *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	sample := sqlcgen.InsertSignalSampleParams{
		SampleID:     "node",
		MachineID:    "m",
		Incarnation:  "i",
		Source:       "node",
		ReceivedUsec: 5,
		HealthID:     sql.NullInt64{Int64: 1, Valid: true},
	}
	if err := q.InsertSignalSample(ctx, sample); err != nil {
		t.Fatal(err)
	}
	sample.HealthID = sql.NullInt64{}
	sample.SamplePb = []byte("raw")
	rejectFleetDuplicate(t, "sample", q.InsertSignalSample(ctx, sample))
	sample.SampleID, sample.Source, sample.ReceivedUsec = "remote", "ssh", 6
	if err := q.InsertSignalSample(ctx, sample); err != nil {
		t.Fatal(err)
	}
	window, err := q.ListSignalWindow(
		ctx,
		sqlcgen.ListSignalWindowParams{MachineID: "m", Incarnation: "i", ReceivedUsec: 5, ReceivedUsec_2: 6},
	)
	if err != nil || len(window) != 2 || string(window[0].Health) != "\x08\x01" || string(window[1].SamplePb) != "raw" {
		t.Fatalf("sample index: %v, %v", window, err)
	}
	t.Log("sample window resolved node health and independent SSH payload")
}
