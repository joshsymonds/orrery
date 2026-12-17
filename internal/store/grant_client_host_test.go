package store

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"github.com/pressly/goose/v3"
)

// grantsByID reads the live grants of s, each keyed by its id, and fails the test on error.
func grantsByID(t *testing.T, s *Store) map[string]GrantRow {
	t.Helper()
	rows, err := s.Grants(t.Context())
	if err != nil {
		t.Fatalf("Grants: %v", err)
	}
	byID := make(map[string]GrantRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	return byID
}

// TestGrantClientHostRoundTrip stores grants whose clients run on the host "synthetic-desk", on another host and on
// the controller's own, the empty host, and reads them back: each reads back with ClientPlaced true and the ClientHost
// it was added with.
func TestGrantClientHostRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	wantHost := map[string]string{
		"g-desk":  controllerOneName,
		"g-other": controllerOtherHost,
		"g-here":  "",
	}
	for id, host := range wantHost {
		row := grantRowOf(id, engineNowAt())
		row.ClientHost = host
		if err := s.AddGrant(ctx, row); err != nil {
			t.Fatalf("AddGrant %s: %v", id, err)
		}
	}

	got := grantsByID(t, s)
	if len(got) != len(wantHost) {
		t.Fatalf("Grants returned %d grants, want %d", len(got), len(wantHost))
	}
	for id, host := range wantHost {
		row, ok := got[id]
		if !ok {
			t.Errorf("Grants returned no grant %s", id)
			continue
		}
		if !row.ClientPlaced {
			t.Errorf("grant %s ClientPlaced = false, want true", id)
		}
		if row.ClientHost != host {
			t.Errorf("grant %s ClientHost = %q, want %q", id, row.ClientHost, host)
		}
	}
}

// grantClientHostVersion is the version of 00217_grant_client_host.sql, the migration that adds grants.client_host.
const grantClientHostVersion = 217

// dbBeforeGrantClientHost returns the path of a migrated store, a connection to it that runs no store write, and the
// goose provider over that connection, with the store stepped down through the Down of 00217_grant_client_host.sql, so
// it stands at the version just before that migration. The test moves the store with the provider on its own
// connection, since a Store counts a row written outside its own writes.
func dbBeforeGrantClientHost(t *testing.T) (string, *sql.DB, *goose.Provider) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the migration connection: %v", err)
		}
	})
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatalf("sub migrations fs: %v", err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatalf("goose provider: %v", err)
	}
	if _, err := provider.UpTo(t.Context(), grantClientHostVersion-1); err != nil {
		t.Fatalf("Up to %d: %v", grantClientHostVersion-1, err)
	}
	return path, db, provider
}

// grantsColumns returns one line for each column of the grants table, in order: its name, type, NOT NULL flag, default
// and key position.
func grantsColumns(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(),
		`SELECT name, type, "notnull", COALESCE(dflt_value, ''), pk FROM pragma_table_info('grants') ORDER BY cid`)
	if err != nil {
		t.Fatalf("read grants columns: %v", err)
	}
	var lines []string
	for rows.Next() {
		var name, typ, dflt string
		var notNull, pk int
		if err = rows.Scan(&name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan grants columns: %v", err)
		}
		lines = append(lines, fmt.Sprintf("%s %s notnull=%d default=%q pk=%d", name, typ, notNull, dflt, pk))
	}
	if err = rowsDone(rows); err != nil {
		t.Fatalf("read grants columns: %v", err)
	}
	return lines
}

// TestGrantClientHostOldRow steps a migrated store down to the version just before 00217_grant_client_host.sql, writes
// a grant there, before the client host column, and runs the migration's Up. The grant reads back unplaced, with the
// empty ClientHost. Stepping down through 00217's Down then restores the table as it was before the migration.
func TestGrantClientHostOldRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path, db, provider := dbBeforeGrantClientHost(t)
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('g-before', '/proj/before', 4242, 987654, '{"build":["a"]}', '["make"]', 1700000000, '', '')`,
	); err != nil {
		t.Fatalf("seed grant row before 00217: %v", err)
	}
	rowBefore := orderedRows(t, db, "grants", "rowid")
	columnsBefore := grantsColumns(t, db)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00217: %v", err)
	}
	var client sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT client_host FROM grants WHERE id='g-before'").
		Scan(&client); err != nil ||
		client.Valid {
		t.Fatalf("unexpected placement %v: %v", client, err)
	}
	pgtest.Populate(
		t,
		path,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host,client_host)
 VALUES ('g-before','/proj/before',4242,987654,'{"build":["a"]}','["make"]',1700000000,'','',$1)`,
		client,
	)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open after Up: %v", err)
	}
	got := grantsByID(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	row, ok := got["g-before"]
	if !ok {
		t.Fatalf("Grants after Up returned no grant g-before: %v", got)
	}
	if row.ClientPlaced {
		t.Errorf("grant g-before ClientPlaced after Up = true, want false")
	}
	if row.ClientHost != "" {
		t.Errorf("grant g-before ClientHost after Up = %q, want none", row.ClientHost)
	}

	// Open migrated the store to the newest version, so it steps down through every later migration's Down and then
	// 00217's.
	if _, err := provider.DownTo(ctx, grantClientHostVersion-1); err != nil {
		t.Fatalf("Down to %d through 00217: %v", grantClientHostVersion-1, err)
	}
	if got := orderedRows(t, db, "grants", "rowid"); !reflect.DeepEqual(got, rowBefore) {
		t.Errorf("grants after Up and Down = %v, want %v", got, rowBefore)
	}
	if got := grantsColumns(t, db); !reflect.DeepEqual(got, columnsBefore) {
		t.Errorf("grants columns after Up and Down = %v, want %v as before 00217", got, columnsBefore)
	}
}

// TestGrantClientHostRename checks that RenameControllerHost renames a grant's client host that names the machine's
// host name to the controller's one name. A grant whose client host names another host stays as it is, and a grant
// with no stated place, whose client host is NULL, is not renamed.
func TestGrantClientHostRename(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	machine := grantRowOf("g-machine", engineNowAt())
	machine.ClientHost = controllerMachineHost
	if err := s.AddGrant(ctx, machine); err != nil {
		t.Fatalf("AddGrant g-machine: %v", err)
	}
	other := grantRowOf("g-other", engineNowAt())
	other.ClientHost = controllerOtherHost
	if err := s.AddGrant(ctx, other); err != nil {
		t.Fatalf("AddGrant g-other: %v", err)
	}
	if _, err := s.fixtureExec(
		ctx,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('g-unplaced', '/proj/unplaced', 4242, 987654, '{}', '[]', 1700000000, '', '')`,
	); err != nil {
		t.Fatalf("seed unplaced grant: %v", err)
	}

	renamed, err := s.RenameControllerHost(ctx, controllerMachineHost, controllerOneName)
	if err != nil {
		t.Fatalf("RenameControllerHost: %v", err)
	}
	if renamed != 1 {
		t.Errorf("RenameControllerHost renamed %d rows, want 1", renamed)
	}

	got := grantsByID(t, s)
	want := map[string]struct {
		host   string
		placed bool
	}{
		"g-machine":  {controllerOneName, true},
		"g-other":    {controllerOtherHost, true},
		"g-unplaced": {"", false},
	}
	for id, w := range want {
		row, ok := got[id]
		if !ok {
			t.Errorf("Grants returned no grant %s", id)
			continue
		}
		if row.ClientHost != w.host || row.ClientPlaced != w.placed {
			t.Errorf("grant %s client host = %q placed %t, want %q placed %t",
				id, row.ClientHost, row.ClientPlaced, w.host, w.placed)
		}
	}
}
