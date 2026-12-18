package store

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/pgtest"
)

// TestGrantRowKindAndExpectationRoundTrip stores a grant that ran for a kind, with the expectation it was granted with,
// and a grant made with no kind, whose expectation is empty. Each reads back with KindStored true, and with the kind
// and the expectation it was added with.
func TestGrantRowKindAndExpectationRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	want := map[string]struct {
		kind        string
		expectation string
	}{
		"g-capture": {"capture", `{"PeakBytes":300,"Measured":true}`},
		"g-none":    {"", `{}`},
	}
	for id, w := range want {
		row := grantRowOf(id, engineNowAt())
		row.Kind, row.Expectation = w.kind, w.expectation
		if err := s.AddGrant(ctx, row); err != nil {
			t.Fatalf("AddGrant %s: %v", id, err)
		}
	}

	got := grantsByID(t, s)
	if len(got) != len(want) {
		t.Fatalf("Grants returned %d grants, want %d", len(got), len(want))
	}
	for id, w := range want {
		row, ok := got[id]
		if !ok {
			t.Errorf("Grants returned no grant %s", id)
			continue
		}
		if !row.KindStored {
			t.Errorf("grant %s KindStored = false, want true: AddGrant stores a kind", id)
		}
		if row.Kind != w.kind {
			t.Errorf("grant %s Kind = %q, want %q", id, row.Kind, w.kind)
		}
		if row.Expectation != w.expectation {
			t.Errorf("grant %s Expectation = %q, want %q", id, row.Expectation, w.expectation)
		}
	}
}

// TestGrantRowNoKindReadsAsUnstored writes two rows that state no kind: one inserted without the kind and expectation
// columns, as a row stored before them, and one with both NULL. Each reads back with KindStored false, the empty Kind
// and the empty Expectation. The rows are written on a connection of their own, since a Store counts a row written
// outside its own writes.
func TestGrantRowNoKindReadsAsUnstored(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	pgtest.Populate(
		t,
		path,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('g-before', '/proj/before', 4242, 987654, '{}', '[]', 1700000000, '', '')`,
	)
	pgtest.Populate(
		t,
		path,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host, kind, expectation)
		VALUES ('g-null', '/proj/null', 4242, 987654, '{}', '[]', 1700000000, '', '', NULL, NULL)`,
	)
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	got := grantsByID(t, s)
	for _, id := range []string{"g-before", "g-null"} {
		row, ok := got[id]
		if !ok {
			t.Errorf("Grants returned no grant %s", id)
			continue
		}
		if row.KindStored || row.Kind != "" || row.Expectation != "" {
			t.Errorf("grant %s reads KindStored %t, Kind %q, Expectation %q, want none stored",
				id, row.KindStored, row.Kind, row.Expectation)
		}
	}
}

// grantKindExpectationVersion is the version of 00220_grant_kind_expectation.sql, the migration that adds grants.kind
// and grants.expectation.
const grantKindExpectationVersion = 220

// TestGrantRowKindMigrationUpDown steps a migrated store down to the version just before 00217_grant_client_host.sql, runs
// 00217 and every later migration before 00220, and writes a grant there, before the kind and expectation columns. The
// migration 00220_grant_kind_expectation.sql then runs its Up, which adds the two columns, and the grant reads back with
// KindStored false. Down restores the table as it was before 00220.
func TestGrantRowKindMigrationUpDown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path, db, provider := dbBeforeGrantClientHost(t)
	if _, err := provider.UpTo(ctx, grantKindExpectationVersion-1); err != nil {
		t.Fatalf("Up to %d from 00217: %v", grantKindExpectationVersion-1, err)
	}
	if _, err := db.ExecContext(
		ctx,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host)
		VALUES ('g-before', '/proj/before', 4242, 987654, '{"build":["a"]}', '["make"]', 1700000000, '', '')`,
	); err != nil {
		t.Fatalf("seed grant row before 00220: %v", err)
	}
	rowsBefore := orderedRows(t, db, "grants", "rowid")
	columnsBefore := grantsColumns(t, db)

	if _, err := provider.UpByOne(ctx); err != nil {
		t.Fatalf("Up of 00220: %v", err)
	}
	wantColumns := append(slices.Clone(columnsBefore),
		`kind TEXT notnull=0 default="" pk=0`, `expectation TEXT notnull=0 default="" pk=0`)
	if got := grantsColumns(t, db); !reflect.DeepEqual(got, wantColumns) {
		t.Errorf("grants columns after Up of 00220 = %v, want %v", got, wantColumns)
	}
	var kind, expectation sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT kind,expectation FROM grants WHERE id='g-before'").
		Scan(&kind, &expectation); err != nil || kind.Valid ||
		expectation.Valid {
		t.Fatalf("unexpected kind after migration: %v %v %v", kind, expectation, err)
	}
	pgtest.Populate(
		t,
		path,
		`INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host,kind,expectation)
 VALUES ('g-before','/proj/before',4242,987654,'{"build":["a"]}','["make"]',1700000000,'','',$1,$2)`,
		kind,
		expectation,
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
	if row.KindStored || row.Kind != "" || row.Expectation != "" {
		t.Errorf("grant g-before after Up reads KindStored %t, Kind %q, Expectation %q, want none stored",
			row.KindStored, row.Kind, row.Expectation)
	}

	// Reverse the source migration independently of the PostgreSQL read.
	if _, err := provider.DownTo(ctx, grantKindExpectationVersion-1); err != nil {
		t.Fatalf("Down of 00220: %v", err)
	}
	if got := orderedRows(t, db, "grants", "rowid"); !reflect.DeepEqual(got, rowsBefore) {
		t.Errorf("grants after Up and Down = %v, want %v", got, rowsBefore)
	}
	if got := grantsColumns(t, db); !reflect.DeepEqual(got, columnsBefore) {
		t.Errorf("grants columns after Up and Down = %v, want %v as before 00220", got, columnsBefore)
	}
}
