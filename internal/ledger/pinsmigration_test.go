package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// upSection returns the Up section of the embedded migration name, without its Down section.
func upSection(t *testing.T, name string) string {
	t.Helper()
	data, err := MigrationFS.ReadFile("migrations/" + name)
	if err != nil {
		t.Fatalf("read migration %s: %v", name, err)
	}
	up, _, found := strings.Cut(string(data), "-- +goose Down")
	if !found {
		t.Fatalf("migration %s has no Down section", name)
	}
	return up
}

// writeVersionTwoLedger writes a ledger file at path at migration version 2, as a binary before migration 00003 left
// it. It holds two requests, the first with a usage limit claim and a limit reading that the claim wrote.
func writeVersionTwoLedger(ctx context.Context, t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open version 2 ledger fixture: %v", err)
	}
	defer db.Close()
	for _, name := range []string{"00001_ledger.sql", "00002_kind_costs.sql"} {
		if _, err := db.ExecContext(ctx, upSection(t, name)); err != nil {
			t.Fatalf("apply migration %s to the version 2 fixture: %v", name, err)
		}
	}
	for _, stmt := range []string{
		`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL,
			is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`,
		`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (1, 1), (2, 1)`,
		`INSERT INTO requests (id, started_at, completed_at, account, seat, context, requested_model, claude_session,
			agent_id, agent_type, input_tokens, billed_cost_nano_usd, list_cost_nano_usd, list_input_nano_usd)
			VALUES (7, 1800000000, 1800000042, 'acct-pins-invented', 'seat-pins-a', 'ctx-pins-a', 'model-pins-a',
			'sess-pins-a', 'agent-pins-a', 'type-pins-a', 1200, 1000, 900, 900)`,
		`INSERT INTO requests (id, started_at, account, seat, context, requested_model, claude_session, agent_id,
			agent_type) VALUES (8, 1800000100, 'acct-pins-invented', 'seat-pins-b', 'ctx-pins-b', 'model-pins-b',
			'sess-pins-b', 'agent-pins-b', 'type-pins-b')`,
		`INSERT INTO request_claims (request_id, claim, utilization, reset_at, status)
			VALUES (7, 'five_hour', 0.42, 1800003600, 'allowed')`,
		`INSERT INTO limit_readings (account, claim, utilization, reset_at, status, observed_at, request_id, dropped)
			VALUES ('acct-pins-invented', 'five_hour', 0.42, 1800003600, 'allowed', 1800000042, 7, 0)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("write version 2 ledger fixture: %v", err)
		}
	}
}

// snapshotRows returns each row of query on db, its values formatted, in query order.
func snapshotRows(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("read columns of %q: %v", query, err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatalf("scan row of %q: %v", query, err)
		}
		out = append(out, fmt.Sprintf("%v", values))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %q: %v", query, err)
	}
	return out
}

// tableColumn is one column of a table as pragma_table_info reports it.
type tableColumn struct {
	NotNull bool
	Default string
}

// tableColumns returns each column of the table in db, keyed by name.
func tableColumns(ctx context.Context, t *testing.T, db *sql.DB, table string) map[string]tableColumn {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT name, "notnull", COALESCE(dflt_value, '') FROM pragma_table_info(?)`, table)
	if err != nil {
		t.Fatalf("read %s columns: %v", table, err)
	}
	defer rows.Close()
	columns := map[string]tableColumn{}
	for rows.Next() {
		var name string
		var notNull int
		var c tableColumn
		if err := rows.Scan(&name, &notNull, &c.Default); err != nil {
			t.Fatalf("scan %s column: %v", table, err)
		}
		c.NotNull = notNull == 1
		columns[name] = c
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s columns: %v", table, err)
	}
	return columns
}

// routingColumns returns the four routing columns migration 00003 adds to requests.
func routingColumns() []string {
	return []string{"directory", "pinned_by", "resolved_account", "reason"}
}

// TestLedgerPinsMigration migrates an invented ledger at version 2 to version 3. It checks that requests gains the four
// routing columns, that seat_keys and requests_seat_started_at exist, and that every row the version 2 ledger held is
// kept with its values.
func TestLedgerPinsMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ledger.db")
	writeVersionTwoLedger(ctx, t, path)

	const oldRows = `SELECT id, started_at, completed_at, account, seat, context, requested_model, claude_session,
		agent_id, agent_type, input_tokens, billed_cost_nano_usd, list_cost_nano_usd, list_input_nano_usd
		FROM requests ORDER BY id`
	const oldClaims = `SELECT request_id, claim, utilization, reset_at, status FROM request_claims ORDER BY request_id, claim`
	const oldReadings = `SELECT account, claim, utilization, reset_at, status, observed_at, request_id, dropped
		FROM limit_readings ORDER BY account, claim`
	fixture, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open version 2 ledger for reading: %v", err)
	}
	wantRequests := snapshotRows(t, fixture, oldRows)
	wantClaims := snapshotRows(t, fixture, oldClaims)
	wantReadings := snapshotRows(t, fixture, oldReadings)
	if err := fixture.Close(); err != nil {
		t.Fatalf("close version 2 ledger: %v", err)
	}

	l, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open of the version 2 ledger: %v", err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	t.Run("adds the four routing columns to requests, empty on the rows it keeps", func(t *testing.T) {
		columns := tableColumns(ctx, t, l.db, "requests")
		for _, name := range routingColumns() {
			c, ok := columns[name]
			if !ok {
				t.Errorf("requests column %s is missing after migration", name)
				continue
			}
			if !c.NotNull || c.Default != "''" {
				t.Errorf("requests column %s: not null %v, default %q; want NOT NULL DEFAULT ''",
					name, c.NotNull, c.Default)
			}
		}
		for _, id := range []int64{7, 8} {
			var directory, pinnedBy, resolvedAccount, reason string
			err := l.db.QueryRowContext(ctx, `SELECT directory, pinned_by, resolved_account, reason
				FROM requests WHERE id = ?`, id).Scan(&directory, &pinnedBy, &resolvedAccount, &reason)
			if err != nil {
				t.Fatalf("read routing columns of request %d: %v", id, err)
			}
			if directory != "" || pinnedBy != "" || resolvedAccount != "" || reason != "" {
				t.Errorf("request %d routing = %q, %q, %q, %q; want all empty",
					id, directory, pinnedBy, resolvedAccount, reason)
			}
		}
	})

	t.Run("creates seat_keys, a fingerprint table with no key column", func(t *testing.T) {
		if !tableNames(t, l.db)["seat_keys"] {
			t.Fatal("seat_keys is missing after migration")
		}
		names := make([]string, 0, 3)
		for name := range tableColumns(ctx, t, l.db, "seat_keys") {
			names = append(names, name)
		}
		slices.Sort(names)
		if want := []string{"fingerprint", "read_at", "seat"}; !slices.Equal(names, want) {
			t.Fatalf("seat_keys columns = %v, want %v", names, want)
		}
	})

	t.Run("creates requests_seat_started_at on requests (seat, started_at)", func(t *testing.T) {
		var table string
		err := l.db.QueryRowContext(ctx, `SELECT tbl_name FROM sqlite_master
			WHERE type = 'index' AND name = 'requests_seat_started_at'`).Scan(&table)
		if err != nil {
			t.Fatalf("read requests_seat_started_at: %v", err)
		}
		if table != "requests" {
			t.Fatalf("requests_seat_started_at is on %q, want requests", table)
		}
		rows, err := l.db.QueryContext(ctx,
			`SELECT name FROM pragma_index_info('requests_seat_started_at') ORDER BY seqno`)
		if err != nil {
			t.Fatalf("read index columns: %v", err)
		}
		defer rows.Close()
		var columns []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatalf("scan index column: %v", err)
			}
			columns = append(columns, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate index columns: %v", err)
		}
		if want := []string{"seat", "started_at"}; !slices.Equal(columns, want) {
			t.Fatalf("requests_seat_started_at columns = %v, want %v", columns, want)
		}
	})

	t.Run("keeps every row the version 2 ledger held", func(t *testing.T) {
		if got := snapshotRows(t, l.db, oldRows); !slices.Equal(got, wantRequests) {
			t.Fatalf("requests after migration = %v, want %v", got, wantRequests)
		}
		if got := snapshotRows(t, l.db, oldClaims); !slices.Equal(got, wantClaims) {
			t.Fatalf("request_claims after migration = %v, want %v", got, wantClaims)
		}
		if got := snapshotRows(t, l.db, oldReadings); !slices.Equal(got, wantReadings) {
			t.Fatalf("limit_readings after migration = %v, want %v", got, wantReadings)
		}
	})
}
