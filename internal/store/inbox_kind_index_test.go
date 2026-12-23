package store

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// kindIndexName is the index on host_inbox, over each host's items by kind and then id.
const kindIndexName = "host_inbox_host_kind_id"

// TestInboxItemsOfKindPlanSearchesHostAndKind runs EXPLAIN on the production text of ListInboxOfKind, and
// requires one search of host_inbox that constrains both host and kind through
// kindIndexName, with no temporary sort for ORDER BY id. A plan that reads host alone would scan every kind of a host.
func TestInboxItemsOfKindPlanSearchesHostAndKind(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ListInboxOfKind"]
	if !ok {
		t.Fatalf("query ListInboxOfKind is not defined in %s", queryPlanSource)
	}
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	details := planDetails(t, s.read.DB, "ListInboxOfKind", text)
	t.Logf("EXPLAIN of ListInboxOfKind:\n%s", strings.Join(details, "\n"))

	const search = "SEARCH host_inbox USING INDEX " + kindIndexName + " Index Scan ((host = $1) AND (kind = $2))"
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
		id, err := s.QueueWork(ctx, host, kind, []byte(kind.String()), queued)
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
	if _, err := pgtest.ExecContext(ctx, s.db.DB, `UPDATE host_inbox SET settled = $1, result = $2 WHERE id = $3`,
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

// cursorIndexName is the partial index on host_inbox, over each host's untaken, unsettled items by
// kind, follow. It is what the cursor replacement of PutCursor searches.
const cursorIndexName = "host_inbox_host_kind_follow_untaken"

// TestReplaceUntakenCursorPlanSearchesHostKindFollow runs EXPLAIN on the production text of
// ReplaceUntakenCursor, the UPDATE that PutCursor runs first. The plan must search
// host_inbox by host, kind and follow through cursorIndexName, and must not scan the table nor search host_inbox through
// kindIndexName, which constrains only host and kind and so reads every untaken item of that kind on the host.
func TestReplaceUntakenCursorPlanSearchesHostKindFollow(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ReplaceUntakenCursor"]
	if !ok {
		t.Fatalf("query ReplaceUntakenCursor is not defined in %s", queryPlanSource)
	}
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	details := planDetails(t, s.read.DB, "ReplaceUntakenCursor", text)
	t.Logf("EXPLAIN of ReplaceUntakenCursor:\n%s", strings.Join(details, "\n"))

	const search = "SEARCH host_inbox USING INDEX " + cursorIndexName + " Index Scan ((host = $2) AND (kind = $3) AND (follow = $4))"
	if !slices.Contains(details, search) {
		t.Errorf("plan of ReplaceUntakenCursor %q does not contain %q", details, search)
	}
	for _, detail := range details {
		if strings.HasPrefix(detail, "SCAN host_inbox") || strings.Contains(detail, kindIndexName) {
			t.Errorf("plan of ReplaceUntakenCursor reads %q, want only %q", detail, search)
		}
	}
}

// TestHostInboxReadPlansAvoidTheCursorIndex checks that the queries which read host_inbox keep their plans with
// cursorIndexName in place. ListInboxOfKind keeps its host and kind search, and the unsettled queries never scan the table
// without an index.
func TestHostInboxReadPlansAvoidTheCursorIndex(t *testing.T) {
	t.Parallel()
	texts := sqlcQueryTexts(t)
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))

	const kindSearch = "SEARCH host_inbox USING INDEX " + kindIndexName + " Index Scan ((host = $1) AND (kind = $2))"
	const unsettledSearch = "SEARCH host_inbox USING INDEX host_inbox_unsettled Index Scan (host = $1)"
	tests := []struct {
		query  string
		search string
	}{
		{"ListInboxOfKind", kindSearch},
		{"ListUnsettledInbox", unsettledSearch},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()
			text, ok := texts[tt.query]
			if !ok {
				t.Fatalf("query %s is not defined in %s", tt.query, queryPlanSource)
			}
			details := planDetails(t, s.read.DB, tt.query, text)
			t.Logf("EXPLAIN of %s:\n%s", tt.query, strings.Join(details, "\n"))
			if !slices.Contains(details, tt.search) {
				t.Errorf("plan of %s %q does not contain %q", tt.query, details, tt.search)
			}
			for _, detail := range details {
				if strings.Contains(detail, cursorIndexName) {
					t.Errorf("plan of %s reads %q, the cursor index is for untaken items only", tt.query, detail)
				}
			}
		})
	}

	// The settled-only queries have no host-and-kind equality to search by, so they must not scan host_inbox
	// without an index.
	for _, query := range []string{"ListUnsettledInboxAll", "ListUnsettledInboxAllByID"} {
		t.Run(query, func(t *testing.T) {
			t.Parallel()
			text, ok := texts[query]
			if !ok {
				t.Fatalf("query %s is not defined in %s", query, queryPlanSource)
			}
			details := planDetails(t, s.read.DB, query, text)
			t.Logf("EXPLAIN of %s:\n%s", query, strings.Join(details, "\n"))
			for _, detail := range details {
				if strings.HasPrefix(detail, "SCAN host_inbox") && !strings.Contains(detail, "USING INDEX") {
					t.Errorf("plan of %s %q scans host_inbox without an index", query, detail)
				}
			}
		})
	}
}
