package ledger

import (
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

func TestCodexUsageMigration(t *testing.T) {
	ctx := t.Context()
	l, db := openWriteLedger(t)
	migrations, err := fs.Sub(MigrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, l.db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = provider.DownTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if tableNames(t, db)["codex_usage"] {
		t.Fatal("version 4 still has the Codex usage table")
	}
	start := inventedStart()
	id, err := l.Start(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(ctx, id, inventedFinish()); err != nil {
		t.Fatal(err)
	}
	before := readRequest(t, db, id)
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := readRequest(t, db, id); got != before {
		t.Errorf("gateway request changed from %+v to %+v", before, got)
	}
	if !tableNames(t, db)["codex_usage"] {
		t.Fatal("missing Codex accounting table after upgrade")
	}
	if _, err = db.ExecContext(ctx, `CREATE TRIGGER reject_usage BEFORE INSERT ON codex_usage
		BEGIN SELECT RAISE(ABORT, 'refused test write'); END`); err != nil {
		t.Fatal(err)
	}
	usage := session.Usage{ThreadID: "example-thread", InputTokens: 30}
	if err = l.RecordCodex(ctx, start, usage); err == nil {
		t.Fatal("Codex cursor write failure was ignored")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM requests`); got != 1 {
		t.Fatalf("%d requests after cursor write failure, want only the gateway request", got)
	}
}
