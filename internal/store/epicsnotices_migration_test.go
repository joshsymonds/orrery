package store

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

// epicsNoticesMigrateEpic is the id of the epic epicsNoticesMigrateFixture stores.
const epicsNoticesMigrateEpic = "orrery-0123456/epic-release"

// epicsNoticesMigrateFixture writes the store file at path at version 127, 00127_conversation_rows.sql, the schema before
// 00128_epics_notices_activity.sql. It stores one invented epic, one pending notice and one notice history row, checks
// the file has neither the release tag nor the design columns, and returns the rows of each table as they were stored.
// The file is closed before it returns, so Open may migrate it.
func epicsNoticesMigrateFixture(t *testing.T, path string) map[string][][]any {
	t.Helper()
	ctx := context.Background()
	fixture := openStoreAtVersion(t, path, 127)
	defer func() {
		if err := fixture.Close(); err != nil {
			t.Errorf("close fixture: %v", err)
		}
	}()

	var version int64
	if err := fixture.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1`).Scan(&version); err != nil {
		t.Fatalf("read fixture version: %v", err)
	}
	if version != 127 {
		t.Fatalf("fixture version = %d, want 127", version)
	}
	for _, probe := range []struct{ table, column string }{
		{"epics", "release_tag"},
		{"pending_notices", "design"},
		{"notice_history", "design"},
		{"notice_history", "message"},
	} {
		const columnQuery = `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`
		var n int
		if err := fixture.QueryRowContext(ctx, columnQuery, probe.table, probe.column).Scan(&n); err != nil {
			t.Fatalf("probe %s.%s: %v", probe.table, probe.column, err)
		}
		if n != 0 {
			t.Fatalf("%s.%s exists before Open, want the schema before the migration", probe.table, probe.column)
		}
	}

	seeds := []struct {
		stmt string
		args []any
	}{
		{`INSERT INTO epics
			(id, repository, title, approved, intent, care, approach, release_then, checks, phase, created, changed)
			VALUES (?, '/work/repo', 'Epic release', 'approved line', 'intent', 'serious', 'approach', 'then', 'checks',
			'accepted', 1700000000, 1700000000)`, []any{epicsNoticesMigrateEpic}},
		{`INSERT INTO pending_notices
			(id, pane, session, state, time, phase, due, delay_served, watch_logged, source_kind, source)
			VALUES (7, '%3', 'session-a', 'waiting', 1700000100, 'delayed', 1700000190000, 1, 0, 'session', ?)`,
			[]any{[]byte(`{"event":"stop"}`)}},
		{`INSERT INTO notice_history
			(pane, session, state, title, body, block, block_ref, time)
			VALUES ('%3', 'session-a', 'waiting', 'Claude is waiting', 'the session has been idle', 'step-7', ?,
			1700000000)`, []any{epicsNoticesMigrateEpic}},
	}
	for _, seed := range seeds {
		if _, err := fixture.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
			t.Fatalf("seed fixture: %v", err)
		}
	}

	before := map[string][][]any{}
	for _, table := range []string{"epics", "pending_notices", "notice_history"} {
		before[table] = rowsOf(t, fixture, table)
		if len(before[table]) != 1 {
			t.Fatalf("%s has %d fixture rows, want 1", table, len(before[table]))
		}
	}
	return before
}

// TestEpicsNoticesMigrateServesEpicsAndNotices opens a store stored at version 127 with Open, which migrates it, and
// checks the store serves its epic and notices with the new fields empty: the epic reads with an empty ReleaseTag
// through EpicListings, the read the Epics service's ListEpics uses; the notice history and the pending notices read
// with every design field empty, and the history row with message 0; and the rows stored before the migration keep
// their values over the columns they had. The records are invented, and the test reads no clock.
func TestEpicsNoticesMigrateServesEpicsAndNotices(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "orrery.db")
	before := epicsNoticesMigrateFixture(t, path)

	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 127: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()

	var version int64
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1`).Scan(&version); err != nil {
		t.Fatalf("read store version: %v", err)
	}
	if want := newestMigration(t); version != want {
		t.Fatalf("store version after Open = %d, want the newest migration %d", version, want)
	}

	epics, err := s.EpicListings(ctx)
	if err != nil {
		t.Fatalf("list epics: %v", err)
	}
	if len(epics) != 1 {
		t.Fatalf("epics after Open = %d, want 1", len(epics))
	}
	epic := epics[0]
	if epic.ID != epicsNoticesMigrateEpic || epic.Repository != "/work/repo" || epic.Title != "Epic release" ||
		epic.Phase != "accepted" {
		t.Errorf("epic after Open = %+v, want the fixture epic", epic)
	}
	if epic.ReleaseTag != "" {
		t.Errorf("ReleaseTag of epic after Open = %q, want empty", epic.ReleaseTag)
	}

	history, err := s.NoticeHistory(ctx, 0)
	if err != nil {
		t.Fatalf("read notice history: %v", err)
	}
	wantHistory := []NoticeHistoryRow{{
		ID:       1,
		Key:      NoticeHistoryKey{Pane: "%3", Session: "session-a"},
		State:    "waiting",
		Title:    "Claude is waiting",
		Body:     "the session has been idle",
		Block:    "step-7",
		BlockRef: epicsNoticesMigrateEpic,
		Time:     1700000000,
	}}
	if !reflect.DeepEqual(history, wantHistory) {
		t.Errorf("notice history after Open = %+v, want %+v", history, wantHistory)
	}

	notices, err := s.Notices(ctx)
	if err != nil {
		t.Fatalf("read notices: %v", err)
	}
	wantNotices := []NoticeRow{{
		ID:          7,
		Pane:        "%3",
		Session:     "session-a",
		State:       "waiting",
		Time:        1700000100,
		Phase:       "delayed",
		Due:         1700000190000,
		DelayServed: true,
		SourceKind:  "session",
		Source:      []byte(`{"event":"stop"}`),
	}}
	if !reflect.DeepEqual(notices, wantNotices) {
		t.Errorf("notices after Open = %+v, want %+v", notices, wantNotices)
	}

	for _, table := range []string{"epics", "pending_notices", "notice_history"} {
		if got := leadingColumns(rowsOf(t, s.db.DB, table), before[table]); !reflect.DeepEqual(got, before[table]) {
			t.Errorf("%s after Open = %v, want %v", table, got, before[table])
		}
	}
}
