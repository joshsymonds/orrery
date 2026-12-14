package ledger

import (
	"io/fs"
	"slices"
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
	// Seed through the current writer before removing the source table and reading-order column it uses.
	start := inventedStart()
	start.Source = Attribution{Kind: SourceGateway, Seat: start.Seat}
	id, err := l.Start(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Finish(ctx, id, inventedFinish()); err != nil {
		t.Fatal(err)
	}
	if _, err = provider.DownTo(ctx, 4); err != nil {
		t.Fatal(err)
	}
	if tableNames(t, db)["codex_usage"] {
		t.Fatal("version 4 still has the Codex usage table")
	}
	before := readRequest(t, db, id)
	claims := readClaims(t, db, id)
	if before.CompletedAt != nullInt(inventedFinish().CompletedAt) || len(claims) != len(inventedFinish().Claims) {
		t.Fatalf("version 4 gateway fixture: %+v, claims %+v", before, claims)
	}
	if _, err = provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if got := readClaims(t, db, id); !slices.Equal(got, claims) {
		t.Errorf("gateway claims changed from %+v to %+v", claims, got)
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
	if err = l.RecordCodex(ctx, NativeStart("A", start, usage), usage); err == nil {
		t.Fatal("Codex cursor write failure was ignored")
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM request_sources`); got != 0 {
		t.Fatalf("%d attributions after cursor write failure, want none", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM requests`); got != 1 {
		t.Fatalf("%d requests after cursor write failure, want only the gateway request", got)
	}
}
