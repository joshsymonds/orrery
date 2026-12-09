package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

// This file checks the limit answers a store keeps for each account and reset: an answer is stored, read back, replaced
// and deleted, and an answer of another reset of the same account is kept apart. Every account and reset is invented.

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
