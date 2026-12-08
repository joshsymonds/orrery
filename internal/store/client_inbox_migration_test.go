package store

import (
	"context"
	"reflect"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestClientInboxSchemaMigration checks 00202_client_inbox.sql, which adds the client inbox's seven tables, the partial
// index on device_inbox, and the columns it adds to notice_history, pending_notices and pane_sends. The rows are seeded
// with SQL at version 201, before the migration. Its Up creates the tables empty and adds the columns, so each seeded
// row keeps its values and reads the defaults of the new columns. Its Down restores the schema of version 201, and the
// seeded rows read back as they were. Each subtest opens its own store at version 201, so the subtests run in parallel.
func TestClientInboxSchemaMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// seededTables are the tables whose seeded rows the test reads. host_inbox is not changed by the migration, so it
	// checks that the migration leaves a table it does not name as it was.
	seededTables := []string{"notice_history", "pending_notices", "pane_sends", "host_inbox"}
	// newTables are the tables the migration creates, each of which must hold no row after the Up.
	newTables := []string{"users", "devices", "device_inbox", "client_messages", "alert_acks", "alert_pushes",
		"conversation_acks"}
	// namedColumns are the columns of each table the migration names: every column of a new table, and the columns it
	// adds to an existing table.
	namedColumns := map[string][]string{
		"users":        {"login", "created"},
		"devices":      {"id", "user", "kind", "name", "created", "last_seen"},
		"device_inbox": {"id", "device", "kind", "item", "queued", "settled"},
		"client_messages": {"id", "device", "device_seq", "kind", "target", "body", "received", "state", "state_at",
			"code", "reason", "work"},
		"alert_acks":        {"alert", "device", "delivered", "seen"},
		"alert_pushes":      {"alert", "device", "endpoint", "published", "accepted"},
		"conversation_acks": {"device", "conversation", "transcript", "seq", "at"},
		"notice_history":    {"alert_id", "user", "quiet", "cleared", "cleared_reason"},
		"pending_notices":   {"alert_id"},
		"pane_sends":        {"message"},
	}
	// addedDefaults are the values the columns the migration adds to an existing table read on each row stored before
	// it, in the order the migration adds them.
	addedDefaults := map[string][]any{
		"notice_history":  {"", "", false, int64(0), ""},
		"pending_notices": {""},
		"pane_sends":      {""},
	}

	// openAt201 returns a store at version 201 holding the seeded rows, and the provider that moves it.
	openAt201 := func(t *testing.T) (*Store, *goose.Provider) {
		t.Helper()
		s, provider := storeAtVersion(t, 201)
		for _, seed := range []struct {
			stmt string
			args []any
		}{
			{`INSERT INTO notice_history
				(pane, session, state, title, body, block, block_ref, time)
				VALUES ('%3', 'session-a', 'waiting', 'Claude is waiting', 'the session has been idle', 'step-7',
					'orrery-0123456/epic-one', 1700000000)`, nil},
			{`INSERT INTO notice_history
				(alert, state, title, body, time, read)
				VALUES ('usage-warning', 'waiting', 'Usage is high', 'the limit is near', 1700000030, 1)`, nil},
			{`INSERT INTO pending_notices
				(id, pane, session, state, time, phase, due, delay_served, watch_logged, source_kind, source)
				VALUES (1, '%3', 'session-a', 'waiting', 1700000000, 'delayed', 1700000090000, 1, 0, 'session', ?)`,
				[]any{[]byte(`{"event":"stop"}`)}},
			{`INSERT INTO pane_sends (id, host, pane, text, client, at)
				VALUES (1, 'orrery-0123456', '%3', 'continue', 'web', 1700000000)`, nil},
			{`INSERT INTO host_inbox (host, kind, work, queued) VALUES ('orrery-0123456', 3, ?, 1700000000)`,
				[]any{[]byte(`{"screen":"%3"}`)}},
		} {
			if _, err := s.db.ExecContext(ctx, seed.stmt, seed.args...); err != nil {
				t.Fatalf("seed %s: %v", seed.stmt, err)
			}
		}
		return s, provider
	}
	// seeded reads the seeded tables, each as rowsOf reads it.
	seeded := func(t *testing.T, s *Store) map[string][][]any {
		t.Helper()
		out := map[string][][]any{}
		for _, table := range seededTables {
			out[table] = rowsOf(t, s.db.DB, table)
		}
		return out
	}
	// schemaRows reads the objects of sqlite_master, in the order sqlite_master holds them.
	schemaRows := func(t *testing.T, s *Store) [][]any {
		t.Helper()
		return rowsOfQuery(t, s.db.DB,
			"SELECT type, name, tbl_name, coalesce(sql, '') FROM sqlite_master ORDER BY rowid")
	}
	// upOne steps provider Up by one version, and returns the seeded tables as they read before and after it. Each
	// seeded table must hold the same number of rows after the Up.
	upOne := func(t *testing.T, s *Store, provider *goose.Provider) (before, after map[string][][]any) {
		t.Helper()
		before = seeded(t, s)
		if _, err := provider.UpByOne(ctx); err != nil {
			t.Fatalf("Up of 00202: %v", err)
		}
		after = seeded(t, s)
		for _, table := range seededTables {
			if len(after[table]) != len(before[table]) {
				t.Fatalf("%s after Up holds %d rows, want %d", table, len(after[table]), len(before[table]))
			}
		}
		return before, after
	}

	t.Run("Up keeps each seeded row's values", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		before, after := upOne(t, s, provider)
		for _, table := range seededTables {
			for i, row := range before[table] {
				got := after[table][i]
				if len(got) < len(row) || !reflect.DeepEqual(got[:len(row)], row) {
					t.Errorf("%s row %d after Up = %v, want its earlier values %v", table, i, got, row)
				}
			}
		}
	})

	t.Run("Up gives each seeded row the defaults of the new columns", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		before, after := upOne(t, s, provider)
		for table, want := range addedDefaults {
			for i, row := range before[table] {
				got := after[table][i]
				if len(got) != len(row)+len(want) || !reflect.DeepEqual(got[len(row):], want) {
					t.Errorf("%s row %d after Up = %v, want the new columns to read %v", table, i, got, want)
				}
			}
		}
	})

	t.Run("Up creates each new table", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		upOne(t, s, provider)
		names := tableNames(t, s)
		for _, table := range newTables {
			if !names[table] {
				t.Errorf("table %s after Up: absent, want present", table)
			}
		}
	})

	t.Run("Up adds each named column", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		upOne(t, s, provider)
		for table, columns := range namedColumns {
			have := map[string]bool{}
			for _, name := range columnsOf(t, s, table) {
				have[name] = true
			}
			for _, name := range columns {
				if !have[name] {
					t.Errorf("column %s.%s after Up: absent, want present", table, name)
				}
			}
		}
	})

	t.Run("Up adds the device_inbox_device_id index", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		upOne(t, s, provider)
		var table, sql string
		if err := s.db.QueryRow(
			`SELECT tbl_name, sql FROM sqlite_master WHERE type = 'index' AND name = 'device_inbox_device_id'`).
			Scan(&table, &sql); err != nil {
			t.Fatalf("index device_inbox_device_id after Up: %v", err)
		}
		if want := "device_inbox"; table != want {
			t.Errorf("index device_inbox_device_id on %s after Up, want %s", table, want)
		}
		if want := "CREATE INDEX device_inbox_device_id ON device_inbox (device, id) WHERE settled IS NULL"; sql != want {
			t.Errorf("index device_inbox_device_id after Up = %q, want %q", sql, want)
		}
	})

	t.Run("Up leaves each new table empty", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		upOne(t, s, provider)
		for _, table := range newTables {
			if got := rowsOf(t, s.db.DB, table); len(got) != 0 {
				t.Errorf("%s after Up = %v, want no rows", table, got)
			}
		}
	})

	t.Run("Down restores the version 201 schema", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		schemaBefore := schemaRows(t, s)
		upOne(t, s, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00202: %v", err)
		}
		if got := schemaRows(t, s); !reflect.DeepEqual(got, schemaBefore) {
			t.Errorf("sqlite_master after Down = %v, want the version 201 schema %v", got, schemaBefore)
		}
	})

	t.Run("Down keeps each seeded row's values", func(t *testing.T) {
		t.Parallel()
		s, provider := openAt201(t)
		before, _ := upOne(t, s, provider)
		if _, err := provider.Down(ctx); err != nil {
			t.Fatalf("Down of 00202: %v", err)
		}
		got := seeded(t, s)
		for _, table := range seededTables {
			if !reflect.DeepEqual(got[table], before[table]) {
				t.Errorf("%s after Down = %v, want %v", table, got[table], before[table])
			}
		}
	})
}
