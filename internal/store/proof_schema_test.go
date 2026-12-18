package store

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestProofSchemaUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "proof.db")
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
	sources := provider.ListSources()
	var proofIndex, proofCount int
	for i, source := range sources {
		if strings.HasSuffix(source.Path, "_proof_records.sql") {
			proofIndex = i
			proofCount++
		}
	}
	if proofIndex == 0 {
		t.Fatal("expected a proof_records migration with a predecessor")
	}
	predecessor, proof := sources[proofIndex-1].Version, sources[proofIndex].Version
	t.Run("released_order", func(t *testing.T) {
		t.Logf("embedded predecessor=%d proof=%d proof migrations=%d", predecessor, proof, proofCount)
		if proofCount != 1 {
			t.Fatalf("want exactly one proof_records migration, got %d", proofCount)
		}
		if proof <= 244 || proof <= predecessor {
			t.Fatalf("proof version %d must follow released 244 and predecessor %d", proof, predecessor)
		}
	})
	tables := []string{"proof_records", "proof_writes", "proof_links", "proof_outputs", "proof_pins"}
	t.Run("fresh", func(t *testing.T) {
		names := freshTableNames(t, db)
		for _, table := range tables {
			if !slices.Contains(names, table) {
				t.Fatalf("missing %s", table)
			}
		}
		if seq, err := sqlcgen.New(db).ProofHighWater(t.Context()); err != nil || seq != 0 {
			t.Fatalf("fresh snapshot = %v, %v", seq, err)
		}
	})
	if _, err = provider.DownTo(ctx, predecessor); err != nil {
		t.Fatal(err)
	}
	down, err := provider.GetDBVersion(ctx)
	if err != nil || down != predecessor {
		t.Fatalf("Down version = %d, %v; want %d", down, err, predecessor)
	}
	names := freshTableNames(t, db)
	for _, table := range tables {
		if slices.Contains(names, table) {
			t.Fatalf("Down retained %s", table)
		}
	}
	if _, err = db.ExecContext(ctx, `
INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
VALUES ('one','repo','change','','','','','','','running',1,2);
INSERT INTO epic_tasks (epic,seq,turn,title,deliverable,status,stage,attempt,red_run,proof_pos,proof_runs,
                        evidence,additional_evidence)
VALUES ('one',1,1,'task','prove','open','green',3,'aa',1,'bb',
        '{"capture":["first"]}','[{"capture":["second"]}]');
INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created)
VALUES ('aa','one','T1','base','red','captured','ended','{"capture":["first"]}',1),
       ('bb','one','T1','base','red','captured','ended','{"capture":["second"]}',2);`); err != nil {
		t.Fatal(err)
	}
	if _, err = provider.UpTo(ctx, proof); err != nil {
		t.Fatal(err)
	}
	t.Run("legacy_down_up", func(t *testing.T) {
		up, err := provider.GetDBVersion(ctx)
		if err != nil || up != proof {
			t.Fatalf("Up version = %d, %v; want %d", up, err, proof)
		}
		t.Logf("observed Down to predecessor %d, Up to proof %d (%d -> %d)", down, up, down, up)
		if _, err = db.ExecContext(
			ctx,
			"ALTER TABLE evidence_runs ADD COLUMN source_ordinal INTEGER; UPDATE evidence_runs SET source_ordinal=rowid",
		); err != nil {
			t.Fatal(err)
		}
		queries := sqlcgen.New(db)
		row, err := queries.GetEpicTask(ctx, sqlcgen.GetEpicTaskParams{Epic: "one", Seq: 1})
		if err != nil {
			t.Fatal(err)
		}
		task, err := taskOf(ctx, queries, row, nil, nil, nil, nil, nil, nil, nil)
		if err != nil || task.Status != "open" || task.Build.Stage != "green" || task.Build.Attempt != 3 ||
			task.Red == nil || task.Red.ID != "aa" || task.Red.Revision != "base" || task.Build.ProofPos != 1 ||
			task.ProofRed() == nil || task.ProofRed().ID != "bb" {
			t.Fatalf("resumable task and its prior runs = %+v, %v", task, err)
		}
	})
	t.Run("no_backfill", func(t *testing.T) {
		for _, table := range append(tables, "delivery_proofs") {
			var count int
			if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("expected no %s: count=%d, err=%v", table, count, err)
			}
		}
	})
	t.Run("constraints", func(t *testing.T) { checkProofConstraints(t, db) })
}

func checkProofConstraints(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	q := sqlcgen.New(db)
	reject := func(err error, want sqlite3.ErrNoExtended) {
		t.Helper()
		var failure sqlite3.Error
		if !errors.As(err, &failure) || failure.ExtendedCode != want {
			t.Fatalf("wanted constraint %v, got %v", want, err)
		}
	}
	pin := sqlcgen.InsertProofPinParams{
		ChangeID:  "other",
		Version:   1,
		GitObject: "git",
		Sha256:    "hash",
		PinJson:   []byte("{}"),
	}
	reject(q.InsertProofPin(ctx, pin), sqlite3.ErrConstraintForeignKey)
	pin.ChangeID = "one"
	if err := q.InsertProofPin(ctx, pin); err != nil {
		t.Fatal(err)
	}
	reject(q.InsertProofPin(ctx, pin), sqlite3.ErrConstraintTrigger)
	write := sqlcgen.InsertProofWriteParams{ChangeID: "one", WriteID: "a", Digest: "digest"}
	seq, err := insertSnapshotWrite(t, db, write)
	if err != nil || seq != 1 {
		t.Fatalf("first append = %d, %v", seq, err)
	}
	write.WriteID = "b"
	_, err = insertSnapshotWrite(t, db, write)
	reject(err, sqlite3.ErrConstraintTrigger)
	write.Previous = seq
	if next, err := insertSnapshotWrite(t, db, write); err != nil || next != 2 {
		t.Fatalf("successor = %d, %v", next, err)
	}
	record := sqlcgen.InsertProofRecordParams{ID: "x", Version: 1, Kind: "observation", RecordPb: []byte("payload")}
	reject(q.InsertProofRecord(ctx, record), sqlite3.ErrConstraintForeignKey)
	record.WriteSeq = seq
	for _, id := range []string{"x", "y", "consumer1", "consumer2", "a", "b", "c", "d"} {
		record.ID = id
		if err := q.InsertProofRecord(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	reject(q.InsertProofRecord(ctx, record), sqlite3.ErrConstraintTrigger)
	link := sqlcgen.InsertProofLinkParams{ID: "a", FromID: "consumer1", ToID: "missing", Relation: "cites"}
	reject(q.InsertProofLink(ctx, link), sqlite3.ErrConstraintForeignKey)
	link.ToID = "x"
	if err := q.InsertProofLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	link.ID = "b"
	reject(q.InsertProofLink(ctx, link), sqlite3.ErrConstraintTrigger)
	link.ToID = "y"
	if err := q.InsertProofLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	link.ID, link.FromID, link.ToID = "c", "consumer2", "x"
	if err := q.InsertProofLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	in, err := q.IncomingProofLinks(ctx, sqlcgen.IncomingProofLinksParams{ToID: "x", Snapshot: seq, PageSize: 3})
	if err != nil || len(in) != 2 || in[0].FromID == in[1].FromID {
		t.Fatalf("shared observation: %v, %v", in, err)
	}
	out, err := q.OutgoingProofLinks(
		ctx,
		sqlcgen.OutgoingProofLinksParams{FromID: "consumer1", Snapshot: seq, PageSize: 3},
	)
	if err != nil || len(out) != 2 || out[0].ToID == out[1].ToID {
		t.Fatalf("multiple observations: %v, %v", out, err)
	}
	output := sqlcgen.InsertProofOutputParams{ObservationID: "x", Run: "absent", Kind: "log"}
	reject(q.InsertProofOutput(ctx, output), sqlite3.ErrConstraintForeignKey)
	output.Run = "aa"
	if err := q.InsertProofOutput(ctx, output); err != nil {
		t.Fatal(err)
	}
	for table, column := range map[string]string{
		"proof_pins": "pin_json", "proof_records": "record_pb", "proof_links": "relation",
		"proof_outputs": "name", "proof_writes": "digest",
	} {
		for _, statement := range []string{
			"UPDATE " + table + " SET " + column + "='mutated'",
			"DELETE FROM " + table,
			"INSERT OR REPLACE INTO " + table + " SELECT * FROM " + table,
		} {
			_, err := db.ExecContext(ctx, statement)
			reject(err, sqlite3.ErrConstraintTrigger)
		}
	}
}

// The SQLite proof trigger requires the caller to allocate the next sequence.
func insertSnapshotWrite(t *testing.T, db *sql.DB, w sqlcgen.InsertProofWriteParams) (int64, error) {
	t.Helper()
	var seq int64
	err := db.QueryRowContext(t.Context(), `INSERT INTO proof_writes (seq, change_id, write_id, digest, previous, delivery_snapshot)
 VALUES ((SELECT COALESCE(MAX(seq), 0) + 1 FROM proof_writes), ?, ?, ?, ?, ?) RETURNING seq`,
		w.ChangeID, w.WriteID, w.Digest, w.Previous, w.DeliverySnapshot).
		Scan(&seq)
	return seq, err
}
