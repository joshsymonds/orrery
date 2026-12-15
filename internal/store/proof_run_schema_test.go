package store

import (
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

func TestProofRunSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "runs.db")
	seedMigrated(t, path)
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
	exec := func(t *testing.T, stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	count := func(t *testing.T, stmt string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, stmt).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d, %v, want %d", stmt, got, err, want)
		}
	}
	const tables = "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name GLOB 'proof_run*'"
	t.Run("fresh", func(t *testing.T) {
		count(t, tables, 5)
		fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := fresh.Close(); err != nil {
				t.Error(err)
			}
		}()
		const objects = `SELECT group_concat(sql, char(10)) FROM
 (SELECT sql FROM sqlite_schema WHERE tbl_name GLOB 'proof_run*' ORDER BY name)`
		var want, got string
		if err = db.QueryRowContext(ctx, objects).Scan(&want); err != nil {
			t.Fatal(err)
		}
		if err = fresh.db.DB.QueryRowContext(ctx, objects).Scan(&got); err != nil || got != want {
			t.Fatalf("fresh proof schema differs: %v\n%s", err, got)
		}
	})
	t.Run("predecessor_upgrade", func(t *testing.T) {
		if _, err := provider.DownTo(ctx, 246); err != nil {
			t.Fatal(err)
		}
		if version, err := provider.GetDBVersion(ctx); err != nil || version != 246 {
			t.Fatalf("down: %d %v", version, err)
		}
		count(t, tables, 0)
		exec(
			t,
			`INSERT INTO epics (id,repository,title,approved,intent,care,approach,release_then,checks,phase,created,changed)
VALUES ('one','repo','change','','','','','','','running',1,2);
INSERT INTO evidence_runs (id,epic,item,revision,phase,source,state,spec,created)
VALUES ('legacy','one','T1','base','red','captured','ended','{}',1);
INSERT INTO proof_writes VALUES(1,'one','original','hash',0,'snapshot');
INSERT INTO proof_records VALUES
 ('source',1,1,'request','req','contract',1,1,'R1',X'0102'),
 ('manifest',1,1,'manifest','req','contract',1,1,'R1',X'0103'),
 ('obs',1,1,'observation','req','contract',1,1,'R1',X'0104');`,
		)
		if _, err := provider.UpTo(ctx, 247); err != nil {
			t.Fatal(err)
		}
		if version, err := provider.GetDBVersion(ctx); err != nil || version != 247 {
			t.Fatalf("up: %d %v", version, err)
		}
		count(t, tables, 5)
	})
	t.Run("legacy_preserved", func(t *testing.T) {
		count(t, `SELECT count(*) FROM evidence_runs WHERE id='legacy' AND epic='one' AND item='T1'
 AND revision='base' AND phase='red' AND source='captured' AND state='ended' AND spec='{}' AND created=1`, 1)
		count(t, `SELECT count(*) FROM proof_records r JOIN proof_writes w ON w.seq=r.write_seq
 WHERE w.write_id='original' AND w.digest='hash' AND r.id='obs' AND r.kind='observation' AND r.record_pb=X'0104'`, 1)
		count(t, "SELECT count(*) FROM proof_runs", 0)
		count(t, "SELECT count(*) FROM proof_run_consumers", 0)
	})
	reject := func(t *testing.T, stmt string, want sqlite3.ErrNoExtended) {
		t.Helper()
		_, err := db.ExecContext(ctx, stmt)
		var failure sqlite3.Error
		if !errors.As(err, &failure) || failure.ExtendedCode != want {
			t.Fatalf("%s: got %v, want %v", stmt, err, want)
		}
	}
	const reserve = `INSERT INTO proof_runs(work_id,generation,isolation,reservation,source_id,manifest_id,state) VALUES `
	t.Run("live_uniqueness", func(t *testing.T) {
		exec(t, reserve+"('a',1,'repo','key','source','manifest','reserved')")
		reject(t, reserve+"('b',1,'repo','key','source','manifest','running')", sqlite3.ErrConstraintUnique)
		exec(t, reserve+"('b',1,'other','key','source','manifest','reserved')")
		exec(t, "INSERT INTO proof_run_events VALUES('event','a',1,1)")
		reject(t, "INSERT INTO proof_run_events VALUES('event','b',1,1)", sqlite3.ErrConstraintPrimaryKey)
	})
	t.Run("foreign_identities", func(t *testing.T) {
		reject(t, reserve+"('c',1,'repo','other','source','absent','reserved')", sqlite3.ErrConstraintForeignKey)
		reject(t, "UPDATE proof_runs SET run='unknown' WHERE work_id='a'", sqlite3.ErrConstraintForeignKey)
		exec(t, "INSERT INTO proof_run_members VALUES('a',1,'unit')")
		reject(
			t,
			"INSERT INTO proof_run_consumers VALUES('b',1,'unit',X'01','source',0)",
			sqlite3.ErrConstraintForeignKey,
		)
		reject(t, "INSERT INTO proof_run_results VALUES('a',1,'unit','absent')", sqlite3.ErrConstraintForeignKey)
		exec(t, "INSERT INTO proof_run_results VALUES('a',1,'unit','obs')")
	})
	t.Run("generation_constraints", func(t *testing.T) {
		reject(t, reserve+"('c',0,'repo','zero','source','manifest','reserved')", sqlite3.ErrConstraintTrigger)
		reject(t, "UPDATE proof_runs SET generation=2 WHERE work_id='a'", sqlite3.ErrConstraintTrigger)
		reject(t, reserve+"('a',2,'repo','different','source','manifest','reserved')", sqlite3.ErrConstraintUnique)
		exec(t, "UPDATE proof_runs SET state='retired' WHERE work_id='a'")
		reject(t, reserve+"('a',3,'repo','key','source','manifest','reserved')", sqlite3.ErrConstraintTrigger)
		exec(t, reserve+"('a',2,'repo','key','source','manifest','reserved')")
		reject(
			t,
			"UPDATE proof_runs SET state='running' WHERE work_id='a' AND generation=1",
			sqlite3.ErrConstraintTrigger,
		)
		q := sqlcgen.New(db)
		live, err := q.RecoverableProofRuns(ctx, "repo")
		if err != nil || len(live) != 1 || live[0].Generation != 2 {
			t.Fatalf("live: %v %v", live, err)
		}
		results, err := q.ProofRunResults(ctx, sqlcgen.ProofRunResultsParams{WorkID: "a", Generation: 1})
		if err != nil || len(results) != 1 || results[0].ObservationID != "obs" {
			t.Fatalf("retained: %v %v", results, err)
		}
	})
}
