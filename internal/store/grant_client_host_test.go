package store

import (
	"reflect"
	"testing"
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

// TestGrantClientHostOldRow writes a grant at migration 00213, before the client host column, and migrates it up
// through 00214_grant_client_host.sql. The grant reads back unplaced, with the empty ClientHost. Down then restores the
// table as it was at 00213.
func TestGrantClientHostOldRow(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, provider := storeAtVersion(t, 213)
	if _, err := s.db.ExecContext(
		ctx,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('g-before', '/proj/before', 4242, 987654, '{"build":["a"]}', '["make"]', 1700000000, '', '')`,
	); err != nil {
		t.Fatalf("seed grant row at 00213: %v", err)
	}
	rowBefore := rowsOf(t, s.db.DB, "grants")
	schemaBefore := schemaLines(t, s.db.DB)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00214: %v", err)
	}
	got := grantsByID(t, s)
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

	if _, err := provider.Down(ctx); err != nil {
		t.Fatalf("Down of 00214: %v", err)
	}
	if got := rowsOf(t, s.db.DB, "grants"); !reflect.DeepEqual(got, rowBefore) {
		t.Errorf("grants after Up and Down = %v, want %v", got, rowBefore)
	}
	if got := schemaLines(t, s.db.DB); !reflect.DeepEqual(got, schemaBefore) {
		t.Errorf("schema after Up and Down differs from version 213:\n%s", lineDiff(got, schemaBefore))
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
	if _, err := s.db.ExecContext(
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
