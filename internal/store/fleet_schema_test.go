package store

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestFleetR1_RecordSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "fleet.db")
	sqliteSnapshot(t, path)
	// Keep fixture writes outside the Store's write observer.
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
	t.Run("fresh", func(t *testing.T) { checkFleetSchema(t, db) })
	if _, err = provider.DownTo(ctx, 238); err != nil {
		t.Fatal(err)
	}
	for _, name := range freshTableNames(t, db) {
		if name == "fleet_requests" || name == "fleet_work_pins" || name == "fleet_records" {
			t.Fatalf("Down left %s behind", name)
		}
	}
	t.Log("00239 Down removed all three new tables")
	if _, err = provider.UpTo(ctx, 239); err != nil {
		t.Fatal(err)
	}
	t.Run("migrated", func(t *testing.T) { checkFleetSchema(t, db) })
}

func checkFleetSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	for table, want := range map[string][]string{
		"fleet_requests":  {"request_id", "arrived_usec", "request_pb"},
		"fleet_work_pins": {"repository", "work_kind", "work_id", "request_id"},
		"fleet_records":   {"record_id", "request_id", "sequence", "body_tag", "supersedes", "record_pb"},
	} {
		got := freshTableColumns(t, db, table)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", table, got, want)
		}
		t.Logf("%s columns: %v", table, got)
	}
	ctx := t.Context()
	queries := sqlcgen.New(db)
	request := sqlcgen.InsertFleetRequestParams{RequestID: "q1", ArrivedUsec: 40, RequestPb: []byte("first")}
	if err := queries.InsertFleetRequest(ctx, request); err != nil {
		t.Fatal(err)
	}
	rejectFleetDuplicate(t, "request_id", queries.InsertFleetRequest(ctx, request))
	second := sqlcgen.InsertFleetRequestParams{RequestID: "q2", ArrivedUsec: 10, RequestPb: []byte("second")}
	if err := queries.InsertFleetRequest(ctx, second); err != nil {
		t.Fatal(err)
	}
	requests, err := queries.ListFleetRequestsForReclaim(ctx)
	if err != nil || len(requests) != 2 || requests[0].RequestID != "q2" || requests[1].RequestID != "q1" {
		t.Fatalf("reclaim order: %v, %v", requests, err)
	}
	t.Logf("reclaim by arrival: %s then %s", requests[0].RequestID, requests[1].RequestID)
	pin := sqlcgen.InsertFleetWorkPinParams{Repository: "paper", WorkKind: 1, WorkID: "run", RequestID: "q1"}
	if err = queries.InsertFleetWorkPin(ctx, pin); err != nil {
		t.Fatal(err)
	}
	pin.RequestID = "q2"
	rejectFleetDuplicate(t, "repository,work_kind,work_id", queries.InsertFleetWorkPin(ctx, pin))
	pin.WorkKind = 2
	if err = queries.InsertFleetWorkPin(ctx, pin); err != nil {
		t.Fatal(err)
	}
	got, err := queries.GetFleetPinnedRequest(ctx, sqlcgen.GetFleetPinnedRequestParams{
		Repository: pin.Repository, WorkKind: 1, WorkID: pin.WorkID,
	})
	if err != nil || got.RequestID != request.RequestID || !bytes.Equal(got.RequestPb, request.RequestPb) {
		t.Fatalf("pin lookup: %v, %v", got, err)
	}
	checkFleetRecordKeys(t, queries)
}

func checkFleetRecordKeys(t *testing.T, queries *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	row := sqlcgen.InsertFleetRecordParams{
		RecordID: "r1", RequestID: "q1", Sequence: 1, BodyTag: 11, RecordPb: []byte("ruling"),
	}
	if err := queries.InsertFleetRecord(ctx, row); err != nil {
		t.Fatal(err)
	}
	row.RequestID = "q2"
	rejectFleetDuplicate(t, "record_id across requests", queries.InsertFleetRecord(ctx, row))
	row.RequestID, row.RecordID = "q1", "r2"
	rejectFleetDuplicate(t, "request_id,sequence", queries.InsertFleetRecord(ctx, row))
	row.Sequence, row.Supersedes = 2, sql.NullString{String: "r1", Valid: true}
	if err := queries.InsertFleetRecord(ctx, row); err != nil {
		t.Fatal(err)
	}
	row.Sequence, row.RecordID = 3, "fork"
	rejectFleetDuplicate(t, "supersedes", queries.InsertFleetRecord(ctx, row))
	successor, err := queries.GetFleetSuccessor(ctx, row.Supersedes)
	if err != nil || successor.RecordID != "r2" {
		t.Fatalf("successor of r1: %v, %v", successor, err)
	}
	records, err := queries.ListFleetRecords(ctx, "q1")
	if err != nil || len(records) != 2 || records[0].RecordID != "r1" || records[1].RecordID != "r2" {
		t.Fatalf("ordered history: %v, %v", records, err)
	}
	t.Logf("q1 history: %s superseded by %s", records[0].RecordID, successor.RecordID)
}

func rejectFleetDuplicate(t *testing.T, key string, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return
	}
	var constraint sqlite3.Error
	if !errors.As(err, &constraint) ||
		(constraint.ExtendedCode != sqlite3.ErrConstraintPrimaryKey && constraint.ExtendedCode != sqlite3.ErrConstraintUnique) {
		t.Fatalf("want duplicate rejection for %s, got %v", key, err)
	}
	t.Logf("duplicate key (%s) rejected: %v", key, err)
}
