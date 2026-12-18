package store

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestFleetR8_CapacitySchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capacity.db")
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
	ctx := t.Context()
	version := func(stage string, want int64) {
		t.Helper()
		got, err := provider.GetDBVersion(ctx)
		if err != nil || got != want {
			t.Fatalf("%s version = %d, %v; want %d", stage, got, err, want)
		}
		t.Logf("%s version %05d", stage, got)
	}
	var newest int64
	for _, source := range provider.ListSources() {
		newest = max(newest, source.Version)
	}
	version("fresh", newest)
	queries := sqlcgen.New(db)
	seedCapacityNeighbors(t, queries)
	t.Run("fresh", func(t *testing.T) { checkCapacitySchema(t, db) })
	if _, err = provider.DownTo(ctx, 239); err != nil {
		t.Fatal(err)
	}
	version("Down", 239)
	tables := freshTableNames(t, db)
	for _, name := range []string{"fleet_capacity_entries", "fleet_capacity_accounts"} {
		if slices.Contains(tables, name) {
			t.Fatalf("Down left %s", name)
		}
	}
	checkCapacityNeighbors(t, queries)
	if _, err = provider.UpTo(ctx, 240); err != nil {
		t.Fatal(err)
	}
	version("Up", 240)
	t.Run("migrated", func(t *testing.T) { checkCapacitySchema(t, db) })
}

func seedCapacityNeighbors(t *testing.T, queries *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	if err := queries.UpsertFleetHost(ctx, sqlcgen.UpsertFleetHostParams{
		Name: "prior", Class: "spot", State: "launching",
	}); err != nil {
		t.Fatal(err)
	}
	if err := queries.InsertFleetRequest(ctx, sqlcgen.InsertFleetRequestParams{
		RequestID: "q", ArrivedUsec: 17, RequestPb: []byte("request"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := queries.InsertFleetWorkPin(ctx, sqlcgen.InsertFleetWorkPinParams{
		Repository: "paper", WorkKind: 1, WorkID: "run", RequestID: "q",
	}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"attempt", "result", "wake", "other-result", "other-wake"} {
		if err := queries.InsertFleetRecord(ctx, sqlcgen.InsertFleetRecordParams{
			RequestID: "q", Sequence: int64(i + 1), RecordID: id,
			BodyTag: []int64{14, 20, 15, 20, 15}[i], RecordPb: []byte(id),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func checkCapacityNeighbors(t *testing.T, queries *sqlcgen.Queries) {
	t.Helper()
	ctx := t.Context()
	hosts, err := queries.ListFleetHosts(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].Name != "prior" || hosts[0].Class != "spot" ||
		hosts[0].State != "launching" {
		t.Fatalf("legacy launch: %v, %v", hosts, err)
	}
	request, err := queries.GetFleetPinnedRequest(ctx, sqlcgen.GetFleetPinnedRequestParams{
		Repository: "paper", WorkKind: 1, WorkID: "run",
	})
	if err != nil || request.RequestID != "q" || request.ArrivedUsec != 17 ||
		!bytes.Equal(request.RequestPb, []byte("request")) {
		t.Fatalf("R1 pinned request: %v, %v", request, err)
	}
	rows, err := queries.ListFleetRecords(ctx, "q")
	if err != nil || len(rows) != 5 || rows[0].RecordID != "attempt" || !bytes.Equal(rows[2].RecordPb, []byte("wake")) {
		t.Fatalf("R1 history: %v, %v", rows, err)
	}
	t.Log("legacy launching host and R1 request, pin and history preserved")
}

func checkCapacitySchema(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	queries := sqlcgen.New(db)
	checkCapacityNeighbors(t, queries)
	key := func(id string) sql.NullString { return sql.NullString{String: id, Valid: true} }
	due := func(at int64) sql.NullInt64 { return sql.NullInt64{Int64: at, Valid: true} }
	intent := sqlcgen.InsertFleetCapacityEntryParams{
		Slot: "protected", EntryID: "first", EntryBlob: []byte("pending"), DueUsec: due(10),
		RulingID: key("ruling"), IntentRuling: key("ruling"), IntentID: key("operation"),
	}
	if err := queries.InsertFleetCapacityEntry(ctx, intent); err != nil {
		t.Fatal(err)
	}
	conflict := sqlcgen.InsertFleetCapacityEntryParams{Slot: intent.Slot, EntryID: "fork", EntryBlob: []byte("fork")}
	for _, expected := range []int64{0, 2} {
		conflict.ExpectedRevision = expected
		rejectCapacityConstraint(
			t,
			"stale or skipped head",
			sqlite3.ErrConstraintTrigger,
			queries.InsertFleetCapacityEntry(ctx, conflict),
		)
	}
	conflict.Slot, conflict.ExpectedRevision = "other", 0
	conflict.RulingID = intent.RulingID
	rejectFleetDuplicate(t, "ruling_id across slots", queries.InsertFleetCapacityEntry(ctx, conflict))
	conflict.RulingID, conflict.IntentRuling, conflict.IntentID = key("another"), key("another"), intent.IntentID
	rejectFleetDuplicate(t, "intent_id across slots", queries.InsertFleetCapacityEntry(ctx, conflict))
	conflict.Slot, conflict.ExpectedRevision = intent.Slot, 1
	conflict.IntentID, conflict.IntentRuling = key("repeat"), intent.RulingID
	rejectFleetDuplicate(t, "intent_ruling", queries.InsertFleetCapacityEntry(ctx, conflict))

	receipt := sqlcgen.InsertFleetCapacityEntryParams{
		Slot: intent.Slot, ExpectedRevision: 1, EntryID: "second", EntryBlob: []byte("uncertain"),
		ReceiptID: key("receipt"), ReceiptFor: intent.IntentID, DueUsec: due(30),
	}
	wrong := receipt
	wrong.Slot, wrong.ExpectedRevision = "other", 0
	rejectCapacityConstraint(
		t,
		"cross-slot receipt",
		sqlite3.ErrConstraintForeignKey,
		queries.InsertFleetCapacityEntry(ctx, wrong),
	)
	if err := queries.InsertFleetCapacityEntry(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	wrong = receipt
	wrong.ExpectedRevision, wrong.EntryID, wrong.ReceiptID = 2, "repeat", key("new-receipt")
	rejectFleetDuplicate(t, "receipt_for", queries.InsertFleetCapacityEntry(ctx, wrong))
	other := sqlcgen.InsertFleetCapacityEntryParams{
		Slot: "other", EntryID: "third", EntryBlob: []byte("another reservation"),
		RulingID: key("second-ruling"), IntentRuling: key("second-ruling"), IntentID: key("different"),
	}
	if err := queries.InsertFleetCapacityEntry(ctx, other); err != nil {
		t.Fatal(err)
	}
	wrong.Slot, wrong.ExpectedRevision = other.Slot, 1
	wrong.ReceiptID, wrong.ReceiptFor = receipt.ReceiptID, other.IntentID
	rejectFleetDuplicate(t, "receipt_id across slots", queries.InsertFleetCapacityEntry(ctx, wrong))
	heads, err := queries.ListFleetCapacityHeads(ctx)
	if err != nil || len(heads) != 2 || heads[0].EntryID != other.EntryID || heads[1].EntryID != receipt.EntryID {
		t.Fatalf("reclaim heads in slot order: %v, %v", heads, err)
	}

	history, err := queries.ListFleetCapacityHistory(ctx, intent.Slot)
	if err != nil || len(history) != 2 || history[0].Revision != 1 || history[0].IntentID != intent.IntentID ||
		history[1].Revision != 2 || history[1].ReceiptID != receipt.ReceiptID || !bytes.Equal(history[1].EntryBlob, receipt.EntryBlob) {
		t.Fatalf("ordered history: %v, %v", history, err)
	}
	if rows, err := queries.ListFleetCapacityDue(ctx, due(29)); err != nil || len(rows) != 0 {
		t.Fatalf("superseded or premature look: %v, %v", rows, err)
	}
	if rows, err := queries.ListFleetCapacityDue(
		ctx,
		due(30),
	); err != nil || len(rows) != 1 ||
		rows[0].EntryID != receipt.EntryID {
		t.Fatalf("current look: %v, %v", rows, err)
	}
	t.Log("ordered revisions 1, 2; only current due look 30 returned")
	account := sqlcgen.InsertFleetCapacityAccountParams{
		AttemptID: "attempt", RequestID: "q", ResultID: "result", WakeID: "wake", EntryID: receipt.EntryID,
	}
	if err := queries.InsertFleetCapacityAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	account.ResultID, account.WakeID = "other-result", "other-wake"
	rejectFleetDuplicate(t, "attempt_id", queries.InsertFleetCapacityAccount(ctx, account))
	for _, statement := range []string{
		"UPDATE fleet_capacity_entries SET due_usec = NULL", "DELETE FROM fleet_capacity_entries",
		"UPDATE fleet_capacity_accounts SET result_id = 'other-result'", "DELETE FROM fleet_capacity_accounts",
	} {
		_, err := db.ExecContext(ctx, statement)
		rejectCapacityConstraint(t, statement, sqlite3.ErrConstraintTrigger, err)
	}
}

func rejectCapacityConstraint(t *testing.T, operation string, want sqlite3.ErrNoExtended, err error) {
	t.Helper()
	var constraint sqlite3.Error
	if !errors.As(err, &constraint) || constraint.ExtendedCode != want {
		t.Fatalf("%s: want constraint %d, got %v", operation, want, err)
	}
	t.Logf("%s rejected: %v", operation, err)
}
