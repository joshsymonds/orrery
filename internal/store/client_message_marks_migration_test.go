package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestClientMessageMarksMigration checks 00205_client_message_marks.sql, which adds the marks queued, begun and told to
// client_messages. The rows are seeded with SQL at version 202, before the migration. Its Up keeps each seeded row and
// gives it the defaults of the new columns: queued 0, begun NULL and told 1. Its Down restores the schema of version 202,
// and the seeded rows read back as they were. Each subtest opens its own store at version 202, so the subtests run in
// parallel.
func TestClientMessageMarksMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// table is the table the migration changes, whose seeded rows the test reads.
	const table = "client_messages"
	// addedColumns are the columns the migration adds, in the order it adds them.
	addedColumns := []string{"queued", "begun", "told"}
	// addedDefaults are the values the added columns read on each row stored before the migration.
	addedDefaults := []any{int64(0), nil, int64(1)}

	// openAt202 returns a store at version 202 holding the seeded rows, and the provider that moves it.
	openAt202 := func(t *testing.T) (*Store, *goose.Provider) {
		t.Helper()
		s, provider := storeAtVersion(t, 202)
		for _, seed := range []struct {
			stmt string
			args []any
		}{
			{`INSERT INTO client_messages
				(id, device, device_seq, kind, target, body, received, state, state_at, code, reason, work)
				VALUES ('message-a', 'device-a', 1, 'say', 'session:session-a', ?, 1700000000, 'sent', 1700000000,
					'', '', NULL)`, []any{[]byte(`{"say":{"text":"continue"}}`)}},
			{`INSERT INTO client_messages
				(id, device, device_seq, kind, target, body, received, state, state_at, code, reason, work)
				VALUES ('message-b', 'device-a', 2, 'send_text', 'pane:orrery-0123456/%3', ?, 1700000010, 'failed',
					1700000020, 'Unavailable', 'the host is not connected', 7)`, []any{[]byte(`{"send_text":{}}`)}},
		} {
			if _, err := s.db.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
				t.Fatalf("seed %s: %v", seed.stmt, err)
			}
		}
		return s, provider
	}
	// upOne steps provider Up by one version, and returns the seeded table as it reads before and after it. The table
	// must hold the same rows after the Up.
	upOne := func(t *testing.T, s *Store, provider *goose.Provider) (before, after [][]any) {
		t.Helper()
		before = rowsOf(t, s.db.DB, table)
		if _, err := provider.UpByOne(ctx); err != nil {
			t.Fatalf("Up of 00205: %v", err)
		}
		after = rowsOf(t, s.db.DB, table)
		if len(after) != len(before) {
			t.Fatalf("%s after Up holds %d rows, want %d", table, len(after), len(before))
		}
		return before, after
	}

	t.Run("Up keeps each seeded row's values", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt202(t)
		before, after := upOne(t, s, provider)
		for i, row := range before {
			got := after[i]
			if len(got) < len(row) || !reflect.DeepEqual(got[:len(row)], row) {
				t.Errorf("%s row %d after Up = %v, want its earlier values %v", table, i, got, row)
			}
		}
	})

	t.Run("Up gives each seeded row the defaults of the new columns", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt202(t)
		before, after := upOne(t, s, provider)
		for i, row := range before {
			got := after[i]
			if len(got) != len(row)+len(addedDefaults) || !reflect.DeepEqual(got[len(row):], addedDefaults) {
				t.Errorf("%s row %d after Up = %v, want the new columns to read %v", table, i, got, addedDefaults)
			}
		}
	})

	t.Run("Up adds each new column", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt202(t)
		upOne(t, s, provider)
		have := map[string]bool{}
		for _, name := range columnsOf(t, s, table) {
			have[name] = true
		}
		for _, name := range addedColumns {
			if !have[name] {
				t.Errorf("column %s.%s after Up: absent, want present", table, name)
			}
		}
	})

	t.Run("Down restores the version 202 schema", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt202(t)
		schemaBefore := rowsOfQuery(t, s.db.DB,
			"SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY rowid")
		upOne(t, s, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00205: %v", err)
		}
		got := rowsOfQuery(t, s.db.DB,
			"SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY rowid")
		if !reflect.DeepEqual(got, schemaBefore) {
			t.Errorf("sqlite_master after Down = %v, want the version 202 schema %v", got, schemaBefore)
		}
	})

	t.Run("Down keeps each seeded row's values", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt202(t)
		before, _ := upOne(t, s, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00205: %v", err)
		}
		if got := rowsOf(t, s.db.DB, table); !reflect.DeepEqual(got, before) {
			t.Errorf("%s after Down = %v, want %v", table, got, before)
		}
	})
}
