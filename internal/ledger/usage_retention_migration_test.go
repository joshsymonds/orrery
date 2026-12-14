package ledger

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

func TestUsageRetentionMigration(t *testing.T) {
	files, err := fs.Glob(MigrationFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	v5 := fstest.MapFS{}
	var six, seven string
	for _, name := range files {
		switch {
		case strings.HasPrefix(name, "migrations/00006_"):
			six = name
		case strings.HasPrefix(name, "migrations/00007_"):
			seven = name
		case name < "migrations/00006_":
			v5[name] = retentionMigration(t, name)
		}
	}
	v6 := maps.Clone(v5)
	v6[six] = retentionMigration(t, six)
	v7 := maps.Clone(v5)
	fixture := seven == ""
	if fixture {
		seven = "migrations/00007_test_only_independent.sql"
		v7[seven] = &fstest.MapFile{Data: []byte(`-- +goose Up
CREATE TABLE successor (value TEXT NOT NULL);
INSERT INTO successor VALUES ('sentinel');
-- +goose Down
DROP TABLE successor;
`)}
	} else {
		v7[seven] = retentionMigration(t, seven)
	}
	both := maps.Clone(v7)
	both[six] = v6[six]
	t.Logf("migration fixtures: %s and %s", six, seven)

	open := func(t *testing.T, path string, migrations fs.FS, versions string) *Ledger {
		t.Helper()
		l, err := openWithMigrations(t.Context(), path, migrations)
		if err != nil {
			t.Fatal(err)
		}
		retentionRows(t, l.db, `SELECT group_concat(version_id, ',') FROM
			(SELECT version_id FROM goose_db_version WHERE is_applied ORDER BY version_id)`, "["+versions+"]")
		return l
	}
	closeLedger := func(t *testing.T, l *Ledger) {
		t.Helper()
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	const throughSix = "0,1,2,3,4,5,6"
	const throughBoth = throughSix + ",7"
	const clocks = `SELECT observed_at, updated_at, COALESCE(updated_at, observed_at) FROM limit_readings ORDER BY account`
	t.Run("fresh and reversible", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "ledger.db")
		l := open(t, path, v6, throughSix)
		// Use the legacy insert shape even once both writers know about updated_at.
		if _, err := l.db.ExecContext(
			t.Context(),
			`INSERT INTO limit_readings(account, claim, status, observed_at, request_id)
			VALUES ('legacy', 'window', 'ok', 100, 0)`,
		); err != nil {
			t.Fatal(err)
		}
		retentionRows(t, l.db, clocks, "[100 <nil> 100]")
		root, err := fs.Sub(v6, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		provider, err := goose.NewProvider(goose.DialectSQLite3, l.db, root)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := provider.Down(t.Context()); err != nil {
			t.Fatal(err)
		}
		retentionRows(t, l.db, `SELECT * FROM limit_readings`, "[legacy window <nil> <nil> ok 100 0 0]")
		closeLedger(t, l)
		l = open(t, path, v6, throughSix)
		retentionRows(t, l.db, clocks, "[100 <nil> 100]")
		closeLedger(t, l)
	})

	for _, first := range []string{"6", "7"} {
		t.Run("5 then "+first+" then both", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "ledger.db")
			l := open(t, path, v5, "0,1,2,3,4,5")
			if _, err := l.db.ExecContext(t.Context(), `
				INSERT INTO requests(id, started_at, completed_at, account, seat, context, requested_model, claude_session, agent_id, agent_type)
				VALUES (11, 80, 100, 'gateway', 'seat', 'ctx', 'model', 'session', 'agent', 'type'),
				       (12, 90, 110, 'codex-native:host', '', '', 'native', '', '', '');
				INSERT INTO codex_usage VALUES (12, 'thread', 'turn', 30, 20, 10, 5);
				INSERT INTO request_claims VALUES (11, 'window', 0.5, 300, 'ok');
				INSERT INTO limit_claim_models VALUES ('gateway', 'window', 'model');
				INSERT INTO limit_readings VALUES ('gateway', 'window', 0.5, 300, 'ok', 100, 11, 1),
				                                 ('codex-native:host', 'window', NULL, NULL, 'rejected', 110, 0, 0);`); err != nil {
				t.Fatal(err)
			}
			original := make(map[string][]string)
			for _, query := range []string{
				`SELECT account, claim, utilization, reset_at, status, observed_at, request_id, dropped FROM limit_readings ORDER BY account`,
				`SELECT id, started_at, completed_at, account, seat, context, requested_model, claude_session, agent_id, agent_type FROM requests ORDER BY id`,
				`SELECT * FROM codex_usage`, `SELECT * FROM request_claims`, `SELECT * FROM limit_claim_models`,
			} {
				original[query] = snapshotRows(t, l.db, query)
			}
			rememberSuccessor := func(db *sql.DB) {
				// Include any attribution columns added by the real 00007.
				const requests = `SELECT * FROM requests ORDER BY id`
				original[requests] = snapshotRows(t, db, requests)
				if fixture {
					original[`SELECT value FROM successor`] = []string{"[sentinel]"}
				}
			}
			checkOriginal := func(db *sql.DB) {
				for query, want := range original {
					retentionRows(t, db, query, want...)
				}
			}
			closeLedger(t, l)
			if first == "6" {
				l = open(t, path, v6, throughSix)
				retentionRows(t, l.db, clocks, "[110 <nil> 110]", "[100 <nil> 100]")
			} else {
				l = open(t, path, v7, "0,1,2,3,4,5,7")
				rememberSuccessor(l.db)
				retentionRows(t, l.db, `PRAGMA journal_mode = DELETE`, "[delete]")
			}
			checkOriginal(l.db)
			closeLedger(t, l)
			if first == "7" {
				refuseNewerLedger(t, path, v6)
			}
			l = open(t, path, both, throughBoth)
			if first == "6" {
				rememberSuccessor(l.db)
			}
			checkOriginal(l.db)
			retentionRows(t, l.db, clocks, "[110 <nil> 110]", "[100 <nil> 100]")
			if _, err := l.db.ExecContext(
				t.Context(),
				`UPDATE limit_readings SET updated_at = 150 WHERE account = 'gateway'`,
			); err != nil {
				t.Fatal(err)
			}
			closeLedger(t, l)
			l = open(t, path, both, throughBoth)
			checkOriginal(l.db)
			retentionRows(t, l.db, clocks, "[110 <nil> 110]", "[100 150 150]")
			closeLedger(t, l)
		})
	}
}

func retentionMigration(t *testing.T, name string) *fstest.MapFile {
	t.Helper()
	data, err := MigrationFS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return &fstest.MapFile{Data: data}
}

func retentionRows(t *testing.T, db *sql.DB, query string, want ...string) {
	t.Helper()
	got := snapshotRows(t, db, query)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: got %v, want %v", query, got, want)
	}
	t.Logf("%s: %v", query, got)
}

func refuseNewerLedger(t *testing.T, path string, older fs.FS) {
	t.Helper()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openWithMigrations(t.Context(), path, older); !errors.Is(err, ErrTooNew) {
		t.Fatalf("older binary: got %v, want ErrTooNew", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("refusal changed the newer ledger")
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	retentionRows(t, db, `PRAGMA journal_mode`, "[delete]")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
