package store

import (
	"context"
	"database/sql"
	"embed"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// SQLite schema assets remain test inputs for legacy import coverage.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

//go:embed schema.sql
var freshSchema string

func noSync() Option                         { return WithSynchronous(SynchronousOff) }
func seedMigrated(t *testing.T, path string) { t.Helper(); pgtest.Seed(t, path) }

// sqliteSnapshot materializes the frozen source schema for migration tests.
// It never opens or creates a controller database.
func sqliteSnapshot(t *testing.T, path string) *sql.DB {
	t.Helper()
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.ExecContext(t.Context(), freshSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

// fixturePath recovers the location used by openEpicStore to reopen its database.
func fixturePath(s *Store) string {
	return filepath.Join(filepath.Dir(filepath.Dir(s.proofReads.blobs)), "orrery.db")
}

// sqliteMigrationFixture runs migration assertions on both sides of
// a SQLite upgrade. These statements use numbered binds, typed parameters,
// and the stable ordinal that replaced SQLite's implicit rowid on import.
type sqliteMigrationFixture struct{ *sql.DB }

func sqliteMigrationSQL(query string) string {
	return strings.NewReplacer("::text", "", "::bigint", "", "source_ordinal", "rowid", "$", "?").Replace(query)
}

func (f sqliteMigrationFixture) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return f.DB.ExecContext(ctx, sqliteMigrationSQL(query), args...)
}

func (f sqliteMigrationFixture) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return f.DB.QueryContext(ctx, sqliteMigrationSQL(query), args...)
}

func (f sqliteMigrationFixture) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return f.DB.QueryRowContext(ctx, sqliteMigrationSQL(query), args...)
}

// Historical data predates PostgreSQL write capture. Seed it on the actual
// migration connection, without trying to call the live controller writer.
func historicalExec(t *testing.T, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.db.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func historicalDesign(t *testing.T, s *Store, design Design) {
	t.Helper()
	historicalExec(t, s, `INSERT INTO designs (id,title,conversation,created) VALUES (?,?,?,?)`,
		design.ID, design.Title, design.Conversation, design.Created.Unix())
}

func historicalProposal(t *testing.T, s *Store, design, id string, proposal ContractVersion) {
	t.Helper()
	q := sqlcgen.New(sqliteMigrationFixture{s.db.DB})
	if err := proposeContract(t.Context(), q, design, id, proposal); err != nil {
		t.Fatal(err)
	}
	if design != "" {
		historicalExec(t, s, `INSERT INTO design_contracts(contract,design,position,added)
			VALUES (?,?,(SELECT COUNT(*)+1 FROM design_contracts WHERE design=?),?)`, id, design, design, proposal.At)
	}
}

func historicalAcceptance(t *testing.T, s *Store, id string, change ContractChange) {
	t.Helper()
	q := sqlcgen.New(sqliteMigrationFixture{s.db.DB})
	if err := appendContractState(t.Context(), q, id, ContractAccepted, 1, change); err != nil {
		t.Fatal(err)
	}
}

// migratedAgreementStore copies the historical fixture by column name so
// the upgraded state is exercised through the current PostgreSQL reader and
// writer. Copy the design membership before installing its single-agreement rule.
func migratedAgreementStore(t *testing.T, old *Store, extra ...string) *Store {
	t.Helper()
	s := openEpicStore(t)
	tables := []string{"designs", "contracts", "contract_versions", "contract_states", "design_contracts"}
	for _, table := range append(tables, extra...) {
		cols := historicalColumns(t, old, table)
		args := make([]string, len(cols))
		for i, col := range cols {
			cols[i] = pgx.Identifier{col}.Sanitize()
			args[i] = "$" + strconv.Itoa(i+1)
		}
		target := pgx.Identifier{table}.Sanitize() + " (" + strings.Join(cols, ",") + ")"
		stmt := "INSERT INTO " + target + " VALUES (" + strings.Join(args, ",") + ")"
		for _, row := range orderedRows(t, old.db.DB, table, "rowid") {
			if _, err := s.fixtureExec(t.Context(), stmt, row...); err != nil {
				t.Fatalf("copy %s: %v", table, err)
			}
		}
	}
	return s
}

func historicalColumns(t *testing.T, old *Store, table string) []string {
	t.Helper()
	rows, err := old.db.QueryContext(t.Context(), "SELECT * FROM "+pgx.Identifier{table}.Sanitize()+" LIMIT 0")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return cols
}
