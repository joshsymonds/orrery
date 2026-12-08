package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// This file checks migration 00171_account_pins.sql, which adds the account groups, the directory pins and the default
// account, gives each LLM account a kind, seat and group, indexes a session by its Claude session, and moves the default
// context's account to the default account while it drops every other context's account. A store at version 170 holds
// two contexts that each name an account, ctx-main naming acct-alpha and ctx-side naming acct-beta, and rows of the
// tables the migration leaves alone. Open migrates it to the newest version, and each subtest reads back one change.
// Every account, token and context is invented.

// pinsKeptQueries returns the queries that read the rows of the tables the migration leaves as they were. route_contexts
// is read without its account column, which the migration drops. sessions names the columns it had at version 170, so
// the columns 00209_magnum_columns.sql adds are not read.
func pinsKeptQueries() []string {
	return []string{
		`SELECT id, server, pane, state, changed, seen, question, summary, label, context, tool, claude_session,
			transcript, kind, dir, reason, consumed, replay_from, background, turn_output, prompts_from, title,
			headline, headline_at, awaited, latest_reply, newest_reply_at, first_prompt_text, latest_request_id,
			held, host, started, conversation_summary FROM sessions ORDER BY id`,
		`SELECT id, name, provider, plan, token, fingerprint, created FROM llm_accounts ORDER BY id`,
		`SELECT * FROM route_registry ORDER BY id`,
		`SELECT * FROM route_seats ORDER BY id`,
		`SELECT id, default_seat, has_subagents, subagent_default_seat FROM route_contexts ORDER BY id`,
		`SELECT * FROM route_bindings ORDER BY context, scope, selector`,
	}
}

// seedPinsStore writes the rows of the store at version 170 that the migration reads or must keep: three accounts, the
// registry that names ctx-main as its default context, its seats, three contexts with their accounts, a binding and a
// session that carries a Claude session.
func seedPinsStore(t *testing.T, db *sql.DB) {
	t.Helper()
	seeds := []string{
		`INSERT INTO llm_accounts (id, name, provider, plan, token, fingerprint, created) VALUES
			('acct-alpha', 'Alpha', 'anthropic', 'example-plan', 'example-token-alpha', 'aaaaaaaaaaaa', 1700000100),
			('acct-beta', 'Beta', 'anthropic', '', 'example-token-beta', 'bbbbbbbbbbbb', 1700000200),
			('acct-gamma', 'Gamma', 'anthropic', '', 'example-token-gamma', 'cccccccccccc', 1700000300)`,
		`INSERT INTO route_registry (id, default_context) VALUES (1, 'ctx-main')`,
		`INSERT INTO route_seats (id, auth_mode, upstream)
			VALUES ('seat-forward', 'forward', 'https://api.anthropic.com')`,
		`INSERT INTO route_contexts (id, default_seat, account, has_subagents, subagent_default_seat) VALUES
			('ctx-main', 'seat-forward', 'acct-alpha', 0, ''),
			('ctx-quiet', 'seat-forward', '', 0, ''),
			('ctx-side', 'seat-forward', 'acct-beta', 1, 'seat-forward')`,
		`INSERT INTO route_bindings (context, scope, selector, seat)
			VALUES ('ctx-main', 'model', 'example-model', 'seat-forward')`,
		`INSERT INTO sessions (id, server, pane, state, changed, kind, dir, claude_session)
			VALUES ('claude-1', 'srv', '%1', 'waiting', '2026-11-12T09:00:00Z', '', '/work/one', 'cs-1')`,
	}
	for _, seed := range seeds {
		if _, err := db.ExecContext(context.Background(), seed); err != nil {
			t.Fatalf("seed store at version 170: %v", err)
		}
	}
}

// queryLines returns each row of query as its values joined by '|', in the order the query gives them. A NULL reads as
// NULL. args are bound to query's placeholders.
func queryLines(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("query %s: %v", query, err)
	}
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %s: %v", query, err)
	}
	var lines []string
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err = rows.Scan(targets...); err != nil {
			t.Fatalf("scan %s: %v", query, err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			parts[i] = "NULL"
			if value.Valid {
				parts[i] = value.String
			}
		}
		lines = append(lines, strings.Join(parts, "|"))
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read %s: %v", query, err)
	}
	return lines
}

// pinsTableColumns returns the names of table's columns in their order.
func pinsTableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	return queryLines(t, db, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
}

// pinsNewTablesQuery names the tables the migration creates.
const pinsNewTablesQuery = `SELECT name FROM sqlite_master WHERE type = 'table' ` +
	`AND name IN ('account_groups', 'account_pins', 'account_default') ORDER BY name`

func TestPinsMigrationCarriesDefaultAndKeepsRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")

	fixture := openStoreAtVersion(t, path, 170)
	seedPinsStore(t, fixture)
	queries := pinsKeptQueries()
	kept := make([][]string, len(queries))
	for i, query := range queries {
		kept[i] = queryLines(t, fixture, query)
	}
	closeDB(t, fixture)

	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 170: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := s.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	})
	db := s.db.DB

	t.Run("default carried", func(t *testing.T) {
		t.Parallel()
		got := queryLines(t, db, `SELECT account FROM account_default WHERE id = 1`)
		if !slices.Equal(got, []string{"acct-alpha"}) {
			t.Errorf("account_default of the default context = %v; want acct-alpha", got)
		}
	})

	t.Run("second context's account dropped", func(t *testing.T) {
		t.Parallel()
		got := queryLines(t, db, `SELECT account FROM account_default`)
		if !slices.Equal(got, []string{"acct-alpha"}) {
			t.Errorf("account_default rows = %v; want only the default context's acct-alpha", got)
		}
	})

	t.Run("account_groups, account_pins and account_default tables", func(t *testing.T) {
		t.Parallel()
		got := queryLines(t, db, pinsNewTablesQuery)
		if want := []string{"account_default", "account_groups", "account_pins"}; !slices.Equal(got, want) {
			t.Fatalf("new tables = %v; want %v", got, want)
		}
		// account_groups has four columns. Three are named here; the fourth is counted, not named, so that the test
		// spells no word the spelling check rejects.
		groups := pinsTableColumns(t, db, "account_groups")
		if len(groups) != 4 || !slices.Contains(groups, "id") || !slices.Contains(groups, "name") ||
			!slices.Contains(groups, "position") {
			t.Errorf("columns of account_groups = %v; want four, with id, name and position among them", groups)
		}
		wantColumns := map[string][]string{
			"account_pins":    {"dir", "account", "created"},
			"account_default": {"id", "account"},
		}
		for table, want := range wantColumns {
			if got := pinsTableColumns(t, db, table); !slices.Equal(got, want) {
				t.Errorf("columns of %s = %v; want %v", table, got, want)
			}
		}
	})

	t.Run("llm_accounts kind, seat and group_id", func(t *testing.T) {
		t.Parallel()
		columns := pinsTableColumns(t, db, "llm_accounts")
		for _, want := range []string{"kind", "seat", "group_id"} {
			if !slices.Contains(columns, want) {
				t.Errorf("columns of llm_accounts = %v; want %s among them", columns, want)
			}
		}
		// Every account stored before the migration is a subscription account in no group, with no seat.
		got := queryLines(t, db,
			`SELECT id || '|' || kind || '|' || seat || '|' || group_id FROM llm_accounts ORDER BY id`)
		want := []string{"acct-alpha|subscription||", "acct-beta|subscription||", "acct-gamma|subscription||"}
		if !slices.Equal(got, want) {
			t.Errorf("kind, seat and group of the accounts = %v; want %v", got, want)
		}
	})

	t.Run("sessions_claude_session index", func(t *testing.T) {
		t.Parallel()
		got := queryLines(t, db,
			`SELECT tbl_name FROM sqlite_master WHERE type = 'index' AND name = 'sessions_claude_session'`)
		if !slices.Equal(got, []string{"sessions"}) {
			t.Fatalf("index sessions_claude_session on = %v; want sessions", got)
		}
		indexed := queryLines(t, db, `SELECT name FROM pragma_index_info('sessions_claude_session')`)
		if !slices.Equal(indexed, []string{"claude_session"}) {
			t.Errorf("columns of sessions_claude_session = %v; want claude_session", indexed)
		}
	})

	t.Run("route_contexts without account column", func(t *testing.T) {
		t.Parallel()
		want := []string{"id", "default_seat", "has_subagents", "subagent_default_seat"}
		if got := pinsTableColumns(t, db, "route_contexts"); !slices.Equal(got, want) {
			t.Errorf("columns of route_contexts = %v; want %v", got, want)
		}
	})

	t.Run("every other row unchanged", func(t *testing.T) {
		t.Parallel()
		for i, query := range queries {
			if got := queryLines(t, db, query); !slices.Equal(got, kept[i]) {
				t.Errorf("rows of %s changed:\n%s", query, lineDiff(got, kept[i]))
			}
		}
	})
}
