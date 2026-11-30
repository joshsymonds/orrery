package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// This file checks migration 00156_put_off_host.sql, which keys each put-off mark by the host of its pane too.

// TestPutOffHostMigrationKeepsEachMarkUnhosted stores a pane mark and a headless mark at version 155, before the host
// column, then opens the store, which migrates it. Both marks are kept, each with the empty host, which
// NameUnhostedPaneRows later names for a pane.
func TestPutOffHostMigrationKeepsEachMarkUnhosted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 155)
	for _, mark := range [][]any{
		{PutOffPane, "%3", "q@1", int64(1700000100)},
		{PutOffHeadless, "e-1", "r-1", int64(1700000200)},
	} {
		if _, err := fixture.ExecContext(ctx,
			`INSERT INTO put_off_questions (kind, session_id, question, put_off_at) VALUES (?, ?, ?, ?)`,
			mark...); err != nil {
			fixture.Close()
			t.Fatalf("seed put-off mark %v: %v", mark, err)
		}
	}
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 155: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	assertPutOffMarks(t, path, []PutOffMark{
		{Kind: PutOffHeadless, Session: "e-1", Question: "r-1", At: time.Unix(1700000200, 0)},
		{Kind: PutOffPane, Session: "%3", Question: "q@1", At: time.Unix(1700000100, 0)},
	})
}

// TestPutOffHostMigrationDownKeepsTheNewestMarkOfEachQuestion puts off one pane question on two hosts at version 156
// and steps the migration down. The old key has no host, so the question is kept once, at the newer of its two times,
// and a headless mark is kept as it was.
func TestPutOffHostMigrationDownKeepsTheNewestMarkOfEachQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 156)
	for _, mark := range []struct {
		kind, host, session, question string
		at                            int64
	}{
		{PutOffPane, "vermissian", "%1", "q@1", 1700000100},
		{PutOffPane, "gnomon", "%1", "q@1", 1700000300},
		{PutOffHeadless, "", "e-1", "r-1", 1700000200},
	} {
		if err := s.PutOffQuestion(
			ctx,
			mark.kind,
			mark.host,
			mark.session,
			mark.question,
			time.Unix(mark.at, 0),
		); err != nil {
			t.Fatalf("PutOffQuestion %+v: %v", mark, err)
		}
	}

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down: %v", err)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, session_id, question, put_off_at FROM put_off_questions ORDER BY kind, session_id`)
	if err != nil {
		t.Fatalf("read put-off marks after the Down: %v", err)
	}
	defer rows.Close()
	var got [][]any
	for rows.Next() {
		var kind, session, question string
		var at int64
		if err = rows.Scan(&kind, &session, &question, &at); err != nil {
			t.Fatalf("scan put-off mark: %v", err)
		}
		got = append(got, []any{kind, session, question, at})
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read put-off marks after the Down: %v", err)
	}
	want := [][]any{
		{PutOffHeadless, "e-1", "r-1", int64(1700000200)},
		{PutOffPane, "%1", "q@1", int64(1700000300)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("put-off marks after the Down = %v, want %v", got, want)
	}
}
