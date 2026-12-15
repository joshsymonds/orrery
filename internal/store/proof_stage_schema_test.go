package store

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestProofStageSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "upgrade.db")
	seedMigrated(t, path)
	prepareStageUpgrade(t, path)
	upgraded, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := upgraded.Close(); err != nil {
			t.Error(err)
		}
	}()
	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fresh.Close(); err != nil {
			t.Error(err)
		}
	}()
	const objects = `SELECT group_concat(sql,char(10)) FROM
 (SELECT sql FROM sqlite_schema WHERE tbl_name IN ('proof_activations','proof_stage_progress') ORDER BY name)`
	var want, got string
	db := upgraded.db.DB
	if err := fresh.db.DB.QueryRowContext(ctx, objects).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, objects).Scan(&got); err != nil || got != want {
		t.Fatalf("schema mismatch %v %s", err, got)
	}
	const preserved = `SELECT count(*) FROM evidence_runs e JOIN proof_pins p ON p.change_id=e.epic
 WHERE e.id='legacy' AND e.spec='{}' AND p.version=1 AND p.pin_json=X'0102'
 AND EXISTS(SELECT 1 FROM proof_activations WHERE retired_reason='replacement')
 AND EXISTS(SELECT 1 FROM proof_stage_progress WHERE disposition='outstanding')`
	var count int
	if err := db.QueryRowContext(ctx, preserved).Scan(&count); err != nil || count != 1 {
		t.Fatal("missing history after reopen", err, count)
	}
}

func prepareStageUpgrade(t *testing.T, path string) {
	t.Helper()
	ctx := t.Context()
	db := sql.OpenDB(newConnector(path + "?_foreign_keys=on"))
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	dir, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 248); err != nil {
		t.Fatal(err)
	}
	if version, err := provider.GetDBVersion(ctx); err != nil || version != 248 {
		t.Fatal(version, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO epics
 (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
 VALUES ('one','repo','change','','','','','','','running',1,2);
 INSERT INTO evidence_runs(id,epic,item,revision,phase,source,state,spec,created)
 VALUES ('legacy','one','T1','base','red','captured','ended','{}',1);
 INSERT INTO proof_pins VALUES ('one',1,'git','sha',X'0102');`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 250); err != nil {
		t.Fatal(err)
	}
	if version, err := provider.GetDBVersion(ctx); err != nil || version != 250 {
		t.Fatal(version, err)
	}
	const counts = "SELECT (SELECT count(*) FROM proof_activations)+(SELECT count(*) FROM proof_stage_progress)"
	var n int
	if err := db.QueryRowContext(ctx, counts).Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected backfill", err, n)
	}
	checkStageLedger(t, db)
}

func checkStageLedger(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	ledger := stageLedger{q: sqlcgen.New(db)}
	a, err := proof.FreezeActivation(proof.ActivationSpec{
		Actor:       "session",
		Authority:   "pin",
		Change:      "one",
		Candidate:   "composition",
		Node:        "integrate",
		Provisional: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.register(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := ledger.provisional(ctx, a, "one", "composition"); err != nil {
		t.Fatal(err)
	}
	if err := ledger.provisional(ctx, a, "one", "other"); !errors.Is(err, proof.ErrStale) {
		t.Fatal(err)
	}
	key := proof.StageKey{Activation: a, Stage: "integration"}
	row := sqlcgen.AppendStageProgressParams{StageKey: key.Key(), Stage: key.Stage, ActivationKey: a.Key(),
		Obligation: "checks", Revision: 1, Disposition: string(proof.Settled)}
	if _, err := ledger.q.AppendStageProgress(ctx, row); err == nil {
		t.Fatal("settled without records")
	}
	row.Disposition = string(proof.Outstanding)
	if n, err := ledger.q.AppendStageProgress(ctx, row); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if err := ledger.retire(ctx, a, "replacement"); err != nil {
		t.Fatal(err)
	}
	if err := ledger.provisional(ctx, a, "one", "composition"); !errors.Is(err, proof.ErrStale) {
		t.Fatal(err)
	}
	row.Revision++
	if n, err := ledger.q.AppendStageProgress(ctx, row); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if history, err := ledger.q.StageHistory(ctx, key.Key()); err != nil || len(history) != 1 {
		t.Fatal(history, err)
	}
}
