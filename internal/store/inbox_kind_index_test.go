package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// kindIndexName is the index migration 00253 builds on host_inbox, over each host's items by kind and then id.
const kindIndexName = "host_inbox_host_kind_id"

// TestInboxItemsOfKindPlanSearchesHostAndKind runs EXPLAIN QUERY PLAN on the production text of ListInboxOfKind, over a
// store migrated to the head, and requires one search of host_inbox that constrains both host and kind through
// kindIndexName, with no temporary sort for ORDER BY id. A plan that reads host alone would scan every kind of a host.
func TestInboxItemsOfKindPlanSearchesHostAndKind(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ListInboxOfKind"]
	if !ok {
		t.Fatalf("query ListInboxOfKind is not defined in %s", queryPlanSource)
	}
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	details := planDetails(t, s.read.DB, "ListInboxOfKind", text)
	t.Logf("EXPLAIN QUERY PLAN of ListInboxOfKind:\n%s", strings.Join(details, "\n"))

	const search = "SEARCH host_inbox USING INDEX " + kindIndexName + " (host=? AND kind=?)"
	if !slices.Contains(details, search) {
		t.Errorf("plan of ListInboxOfKind %q does not contain %q", details, search)
	}
	for _, detail := range details {
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Errorf("plan of ListInboxOfKind sorts with %q, want ORDER BY id served by the index", detail)
		}
	}
}

// TestInboxItemsOfKindReturnsOwnKindInIDOrder queues items of two kinds for two hosts, interleaved, and settles one of
// them. InboxItemsOfKind must return exactly the items of the host and kind asked for, settled or not, in id order.
func TestInboxItemsOfKindReturnsOwnKindInIDOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	queued := time.Unix(1700006000, 0)

	queue := func(host string, kind fleetv1.WorkKind) int64 {
		t.Helper()
		id, err := s.QueueWork(ctx, host, kind, WorkOwner{}, []byte(kind.String()), queued)
		if err != nil {
			t.Fatalf("QueueWork %s %s: %v", host, kind, err)
		}
		return id
	}
	writeA1 := queue("a", fleetv1.WorkKind_WORK_KIND_WRITE)
	writeB1 := queue("b", fleetv1.WorkKind_WORK_KIND_WRITE)
	launchA1 := queue("a", fleetv1.WorkKind_WORK_KIND_LAUNCH)
	writeA2 := queue("a", fleetv1.WorkKind_WORK_KIND_WRITE)
	launchB1 := queue("b", fleetv1.WorkKind_WORK_KIND_LAUNCH)
	writeA3 := queue("a", fleetv1.WorkKind_WORK_KIND_WRITE)
	if _, err := s.db.ExecContext(ctx, `UPDATE host_inbox SET settled = ?, result = ? WHERE id = ?`,
		queued.Unix(), []byte("done"), writeA2); err != nil {
		t.Fatalf("settle item %d: %v", writeA2, err)
	}

	ids := func(items []InboxItem) []int64 {
		out := make([]int64, 0, len(items))
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	tests := []struct {
		name string
		host string
		kind fleetv1.WorkKind
		want []int64
	}{
		{"host a write", "a", fleetv1.WorkKind_WORK_KIND_WRITE, []int64{writeA1, writeA2, writeA3}},
		{"host a launch", "a", fleetv1.WorkKind_WORK_KIND_LAUNCH, []int64{launchA1}},
		{"host b write", "b", fleetv1.WorkKind_WORK_KIND_WRITE, []int64{writeB1}},
		{"host b launch", "b", fleetv1.WorkKind_WORK_KIND_LAUNCH, []int64{launchB1}},
		{"host with no items", "c", fleetv1.WorkKind_WORK_KIND_WRITE, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			items, err := s.InboxItemsOfKind(ctx, tt.host, tt.kind)
			if err != nil {
				t.Fatalf("InboxItemsOfKind(%s, %s): %v", tt.host, tt.kind, err)
			}
			if got := ids(items); !slices.Equal(got, tt.want) {
				t.Fatalf("InboxItemsOfKind(%s, %s) ids = %v, want %v", tt.host, tt.kind, got, tt.want)
			}
			for _, item := range items {
				if item.Host != tt.host || item.Kind != tt.kind {
					t.Errorf("item %d is host %s kind %s, want host %s kind %s",
						item.ID, item.Host, item.Kind, tt.host, tt.kind)
				}
			}
		})
	}
}

// TestHostInboxKindIndexMigration steps a migrated store down through migration 00253's Down, which must drop the index
// and nothing else, then up again, which must build it back. The step starts from the version just before 00253.
func TestHostInboxKindIndexMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	db := sql.OpenDB(newConnector(path + "?_synchronous=OFF&_foreign_keys=on"))
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	migrations, err := fs.Sub(migrationFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		t.Fatal(err)
	}
	indexes := func(t *testing.T) int {
		t.Helper()
		var n int
		const stmt = `SELECT count(*) FROM sqlite_schema WHERE type = 'index' AND name IN (?, 'host_inbox_host_id')`
		if err := db.QueryRowContext(ctx, stmt, kindIndexName).Scan(&n); err != nil {
			t.Fatalf("count indexes: %v", err)
		}
		return n
	}
	if got := indexes(t); got != 2 {
		t.Fatalf("migrated store has %d of the two host_inbox indexes, want 2", got)
	}
	if _, err := provider.DownTo(ctx, 252); err != nil {
		t.Fatalf("down to 252: %v", err)
	}
	if got := indexes(t); got != 1 {
		t.Fatalf("after down to 252 host_inbox has %d of the two indexes, want only host_inbox_host_id", got)
	}
	if _, err := provider.UpTo(ctx, 253); err != nil {
		t.Fatalf("up to 253: %v", err)
	}
	if got := indexes(t); got != 2 {
		t.Fatalf("after up to 253 host_inbox has %d of the two indexes, want 2", got)
	}
}
