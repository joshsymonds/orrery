package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// This file checks migration 00172_limit_questions.sql, which adds the account column of notice_history, the pushed
// account notices and the limit answers. A store at version 171 holds a pushed epic notice, a pushed alert notice, a
// pushed pane notice and two notice history rows; Up keeps every one of them, gives each history row an empty account,
// and creates the two tables empty. The limit answers are checked by their store calls: an answer is stored, read back,
// replaced and deleted, and an answer of another reset of the same account is kept apart. Every account and reset is
// invented.

func TestNoticeAccountLimitAnswerStoredReadAndDeleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	const (
		reset      = 1900000000
		laterReset = 1900000600
	)
	first := LimitAnswer{
		Account: "acct-alpha", Reset: reset, Claim: "seven_day", Choice: "acct-beta", Answered: 1900000100,
	}
	later := LimitAnswer{
		Account: "acct-alpha", Reset: laterReset, Claim: "seven_day", Choice: "wait", Answered: 1900000700,
	}
	if err = s.PutLimitAnswer(ctx, first); err != nil {
		t.Fatalf("PutLimitAnswer: %v", err)
	}
	if err = s.PutLimitAnswer(ctx, later); err != nil {
		t.Fatalf("PutLimitAnswer of the later reset: %v", err)
	}

	got, ok, err := s.GetLimitAnswer(ctx, "acct-alpha", reset)
	if err != nil || !ok {
		t.Fatalf("GetLimitAnswer = %v, %v, want the stored answer", ok, err)
	}
	if !reflect.DeepEqual(got, first) {
		t.Fatalf("GetLimitAnswer = %+v, want %+v", got, first)
	}

	// Answering the same question again replaces the choice and the answered time, and keeps one row.
	replaced := first
	replaced.Choice = "wait"
	replaced.Answered = 1900000200
	if err = s.PutLimitAnswer(ctx, replaced); err != nil {
		t.Fatalf("PutLimitAnswer replacing: %v", err)
	}
	got, ok, err = s.GetLimitAnswer(ctx, "acct-alpha", reset)
	if err != nil || !ok || !reflect.DeepEqual(got, replaced) {
		t.Fatalf("GetLimitAnswer after replacing = %+v, %v, %v, want %+v", got, ok, err, replaced)
	}

	// An account with no answer at that reset reads as none.
	if _, ok, err = s.GetLimitAnswer(ctx, "acct-beta", reset); err != nil || ok {
		t.Fatalf("GetLimitAnswer of another account = %v, %v, want none", ok, err)
	}

	if err = s.DeleteLimitAnswer(ctx, "acct-alpha", reset); err != nil {
		t.Fatalf("DeleteLimitAnswer: %v", err)
	}
	if _, ok, err = s.GetLimitAnswer(ctx, "acct-alpha", reset); err != nil || ok {
		t.Fatalf("GetLimitAnswer after delete = %v, %v, want none", ok, err)
	}
	got, ok, err = s.GetLimitAnswer(ctx, "acct-alpha", laterReset)
	if err != nil || !ok || !reflect.DeepEqual(got, later) {
		t.Fatalf("GetLimitAnswer of the later reset after delete = %+v, %v, %v, want %+v", got, ok, err, later)
	}
	if err = s.DeleteLimitAnswer(ctx, "acct-alpha", reset); err != nil {
		t.Fatalf("DeleteLimitAnswer of a deleted answer: %v", err)
	}
}

// rowsOfQuery returns the rows query reads, each as the values of its columns in order.
func rowsOfQuery(t *testing.T, db *sql.DB, query string) [][]any {
	t.Helper()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out [][]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan rows: %v", err)
		}
		out = append(out, vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rows: %v", err)
	}
	return out
}

func TestNoticeAccountMigration00172KeepsRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 171)
	for _, seed := range []string{
		`INSERT INTO pushed_notices (host, pane, session, time) VALUES ('host-a', '%3', 'session-a', 1700000000)`,
		`INSERT INTO pushed_epic_notices (epic, time) VALUES ('orrery-0123456/epic-one', 1700000010)`,
		`INSERT INTO pushed_alert_notices (alert, time) VALUES ('usage-warning', 1700000020)`,
		`INSERT INTO notice_history (host, pane, session, state, title, body, block, block_ref, time)
			VALUES ('host-a', '%3', 'session-a', 'waiting', 'Claude is waiting', 'the session has been idle', 'step-7',
				'orrery-0123456/epic-one', 1700000030)`,
		`INSERT INTO notice_history (host, alert, state, title, body, time, read)
			VALUES ('', 'usage-warning', 'firing', 'Usage warning', 'the seven day limit is nearly spent', 1700000040, 1)`,
	} {
		if _, err := s.db.DB.ExecContext(ctx, seed); err != nil {
			t.Fatalf("seed %s: %v", seed, err)
		}
	}
	// historyRows reads the history's columns that exist at version 171, in id order.
	const historyColumns = `SELECT host, pane, session, epic, alert, design, design_epic, design_contract,
		design_question, design_step, state, title, body, block, block_ref, time, read, message
		FROM notice_history ORDER BY id`
	before := map[string][][]any{
		"notice_history":       rowsOfQuery(t, s.db.DB, historyColumns),
		"pushed_notices":       rowsOf(t, s.db.DB, "pushed_notices"),
		"pushed_epic_notices":  rowsOf(t, s.db.DB, "pushed_epic_notices"),
		"pushed_alert_notices": rowsOf(t, s.db.DB, "pushed_alert_notices"),
	}
	if len(before["notice_history"]) != 2 {
		t.Fatalf("seeded notice history = %d rows, want 2", len(before["notice_history"]))
	}

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00172: %v", err)
	}

	after := map[string][][]any{
		"notice_history":       rowsOfQuery(t, s.db.DB, historyColumns),
		"pushed_notices":       rowsOf(t, s.db.DB, "pushed_notices"),
		"pushed_epic_notices":  rowsOf(t, s.db.DB, "pushed_epic_notices"),
		"pushed_alert_notices": rowsOf(t, s.db.DB, "pushed_alert_notices"),
	}
	if !reflect.DeepEqual(after, before) {
		t.Errorf("rows after Up = %v, want %v", after, before)
	}
	tables := tableNames(t, s)
	for _, table := range []string{"pushed_account_notices", "account_limit_answers"} {
		if !tables[table] {
			t.Errorf("table %s after Up: absent, want present", table)
		}
		if got := rowsOf(t, s.db.DB, table); len(got) != 0 {
			t.Errorf("table %s after Up = %v, want none", table, got)
		}
	}
	const emptyAccounts = `SELECT COUNT(*) FROM notice_history WHERE account = ''`
	var kept int
	if err := s.db.QueryRowContext(ctx, emptyAccounts).Scan(&kept); err != nil {
		t.Fatalf("count history rows without an account: %v", err)
	}
	if kept != 2 {
		t.Errorf("history rows without an account = %d, want 2", kept)
	}
	// The store's reads name the columns of the newest schema, which later migrations add to notice_history, so the store
	// is moved to the newest version before its history is read.
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up to the newest version after 00172: %v", err)
	}
	history, err := s.NoticeHistory(ctx, 0)
	if err != nil {
		t.Fatalf("NoticeHistory after Up: %v", err)
	}
	if len(history) != 2 {
		t.Errorf("NoticeHistory after Up = %d rows, want 2", len(history))
	}
}
