package store

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// hostInboxFollowIndexName is the index host_inbox_follow, over each host's items by follow column and then id.
const hostInboxFollowIndexName = "host_inbox_follow"

// writtenQueryFixture queues the items the indexed reads of the Written path must tell apart, and settles some of them. It
// returns the ids by name.
type writtenQueryFixture struct {
	s   *Store
	ids map[string]int64
}

// queueNamed queues an item of host with kind and follow column follow (empty for none), settles it when settled is set,
// and records its id under name.
func (f writtenQueryFixture) queueNamed(
	t *testing.T, name, host string, kind fleetv1.WorkKind, follow string, settled bool,
) {
	t.Helper()
	ctx := t.Context()
	queued := time.Unix(1700007000, 0)
	var id int64
	var err error
	if follow == "" {
		id, err = f.s.QueueWork(ctx, host, kind, WorkOwner{}, []byte(name), queued)
	} else {
		id, err = f.s.QueueFollowWork(ctx, host, kind, follow, []byte(name), queued)
	}
	if err != nil {
		t.Fatalf("queue %s: %v", name, err)
	}
	if settled {
		if _, err := pgtest.ExecContext(ctx, f.s.db.DB, `UPDATE host_inbox SET settled = $1, result = $2 WHERE id = $3`,
			queued.Unix(), []byte("done"), id); err != nil {
			t.Fatalf("settle %s: %v", name, err)
		}
	}
	f.ids[name] = id
}

// idsOf returns the ids of items, in order.
func idsOf(items []InboxItem) []int64 {
	out := make([]int64, 0, len(items))
	for _, item := range items {
		out = append(out, item.ID)
	}
	return out
}

// TestSettledInboxOfKindBeforePagesNewestFirst pages the settled launches of a host, newest first, below a bound. Unsettled
// items, other kinds, and other hosts are left out, and a page that ends where the history does gives nothing more.
func TestSettledInboxOfKindBeforePagesNewestFirst(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := writtenQueryFixture{s: openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db")), ids: map[string]int64{}}
	const launch = fleetv1.WorkKind_WORK_KIND_LAUNCH
	f.queueNamed(t, "l1", "a", launch, "", true)
	f.queueNamed(t, "w1", "a", fleetv1.WorkKind_WORK_KIND_WRITE, "", true)
	f.queueNamed(t, "l2", "a", launch, "", true)
	f.queueNamed(t, "l3", "a", launch, "", false)
	f.queueNamed(t, "other", "b", launch, "", true)
	f.queueNamed(t, "l4", "a", launch, "", true)
	f.queueNamed(t, "l5", "a", launch, "", true)

	page := func(before int64, limit int) []int64 {
		t.Helper()
		items, err := f.s.SettledInboxOfKindBefore(ctx, "a", launch, before, limit)
		if err != nil {
			t.Fatalf("SettledInboxOfKindBefore(a, launch, %d, %d): %v", before, limit, err)
		}
		return idsOf(items)
	}
	if got, want := page(math.MaxInt64, 2), []int64{f.ids["l5"], f.ids["l4"]}; !slices.Equal(got, want) {
		t.Fatalf("first page = %v, want %v", got, want)
	}
	if got, want := page(f.ids["l4"], 2), []int64{f.ids["l2"], f.ids["l1"]}; !slices.Equal(got, want) {
		t.Fatalf("second page = %v, want %v (l3 is unsettled and skipped)", got, want)
	}
	if got := page(f.ids["l1"], 2); len(got) != 0 {
		t.Fatalf("page past the oldest launch = %v, want none", got)
	}
	all := []int64{f.ids["l5"], f.ids["l4"], f.ids["l2"], f.ids["l1"]}
	if got := page(math.MaxInt64, 10); !slices.Equal(got, all) {
		t.Fatalf("page of 10 = %v, want the four settled launches of a, newest first: %v", got, all)
	}
}

// TestSettledInboxOfKindBeforePlanSearchesHostKindAndID requires the query behind SettledInboxOfKindBefore to search
// host_inbox through kindIndexName, constrained by host, kind and id, with no scan and no temporary sort.
func TestSettledInboxOfKindBeforePlanSearchesHostKindAndID(t *testing.T) {
	t.Parallel()
	text, ok := sqlcQueryTexts(t)["ListSettledInboxOfKindBefore"]
	if !ok {
		t.Fatalf("query ListSettledInboxOfKindBefore is not defined in %s", queryPlanSource)
	}
	s := openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db"))
	details := planDetails(t, s.read.DB, "ListSettledInboxOfKindBefore", text)
	t.Logf("EXPLAIN QUERY PLAN of ListSettledInboxOfKindBefore:\n%s", strings.Join(details, "\n"))

	const search = "SEARCH host_inbox USING INDEX " + kindIndexName + " Index Scan ((host = $1) AND (kind = $2) AND (id < $3))"
	if !slices.Contains(details, search) {
		t.Errorf("plan of ListSettledInboxOfKindBefore %q does not contain %q", details, search)
	}
	for _, detail := range details {
		if strings.HasPrefix(detail, "SCAN") || strings.Contains(detail, "TEMP B-TREE") {
			t.Errorf("plan of ListSettledInboxOfKindBefore has %q, want a newest-first index walk", detail)
		}
	}
}

// TestInboxItemsOfKindBetweenReturnsTheRangeInIDOrder reads the items of one host and kind whose ids lie in an inclusive
// range. Items of other kinds, other hosts, and ids outside the range are left out, settled or not.
func TestInboxItemsOfKindBetweenReturnsTheRangeInIDOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := writtenQueryFixture{s: openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db")), ids: map[string]int64{}}
	const follow = fleetv1.WorkKind_WORK_KIND_FOLLOW
	f.queueNamed(t, "before", "a", follow, "", false)
	f.queueNamed(t, "lo", "a", follow, "", true)
	f.queueNamed(t, "mid-launch", "a", fleetv1.WorkKind_WORK_KIND_LAUNCH, "", true)
	f.queueNamed(t, "other-host", "b", follow, "", false)
	f.queueNamed(t, "mid", "a", follow, "", false)
	f.queueNamed(t, "hi", "a", follow, "", true)
	f.queueNamed(t, "after", "a", follow, "", false)

	items, err := f.s.InboxItemsOfKindBetween(ctx, "a", follow, f.ids["lo"], f.ids["hi"])
	if err != nil {
		t.Fatalf("InboxItemsOfKindBetween: %v", err)
	}
	if got, want := idsOf(items), []int64{f.ids["lo"], f.ids["mid"], f.ids["hi"]}; !slices.Equal(got, want) {
		t.Fatalf("InboxItemsOfKindBetween ids = %v, want %v", got, want)
	}
	for _, item := range items {
		if item.Host != "a" || item.Kind != follow {
			t.Errorf("item %d is host %s kind %s, want host a kind %s", item.ID, item.Host, item.Kind, follow)
		}
	}
	if got, err := f.s.InboxItemsOfKindBetween(ctx, "a", follow, 1, 0); err != nil || len(got) != 0 {
		t.Fatalf("empty range = %v, %v, want none", idsOf(got), err)
	}

	text, ok := sqlcQueryTexts(t)["ListInboxOfKindBetween"]
	if !ok {
		t.Fatalf("query ListInboxOfKindBetween is not defined in %s", queryPlanSource)
	}
	details := planDetails(t, f.s.read.DB, "ListInboxOfKindBetween", text)
	t.Logf("EXPLAIN QUERY PLAN of ListInboxOfKindBetween:\n%s", strings.Join(details, "\n"))
	const search = "SEARCH host_inbox USING INDEX " + kindIndexName + " Index Scan ((host = $1) AND (kind = $2) AND (id >= $3) AND (id <= $4))"
	if !slices.Contains(details, search) {
		t.Errorf("plan of ListInboxOfKindBetween %q does not contain %q", details, search)
	}
	for _, detail := range details {
		if strings.HasPrefix(detail, "SCAN") || strings.Contains(detail, "TEMP B-TREE") {
			t.Errorf("plan of ListInboxOfKindBetween has %q, want an index range walk", detail)
		}
	}
}

// TestInboxItemsOfFollowsReturnsEveryKindOfTheNamedFollows reads the items of one host whose follow column names one of
// the follows given. Every kind and every settled state of those items is returned, in id order. Follow items, which have
// no follow column, other follows, and other hosts are left out, and an empty set reads nothing.
func TestInboxItemsOfFollowsReturnsEveryKindOfTheNamedFollows(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := writtenQueryFixture{s: openWriterAt(t, filepath.Join(t.TempDir(), "orrery.db")), ids: map[string]int64{}}
	f.queueNamed(t, "f1", "a", fleetv1.WorkKind_WORK_KIND_FOLLOW, "", true)
	f.queueNamed(t, "f2", "a", fleetv1.WorkKind_WORK_KIND_FOLLOW, "", false)
	f.queueNamed(t, "f3", "a", fleetv1.WorkKind_WORK_KIND_FOLLOW, "", false)
	f1, f2 := strconv.FormatInt(f.ids["f1"], 10), strconv.FormatInt(f.ids["f2"], 10)
	f3 := strconv.FormatInt(f.ids["f3"], 10)
	f.queueNamed(t, "w1", "a", fleetv1.WorkKind_WORK_KIND_WRITE, f1, true)
	f.queueNamed(t, "c2", "a", fleetv1.WorkKind_WORK_KIND_CURSOR, f2, false)
	f.queueNamed(t, "w2", "a", fleetv1.WorkKind_WORK_KIND_WRITE, f2, false)
	f.queueNamed(t, "w3", "a", fleetv1.WorkKind_WORK_KIND_WRITE, f3, true)
	f.queueNamed(t, "s1", "a", fleetv1.WorkKind_WORK_KIND_STOP, f1, true)
	f.queueNamed(t, "other-host", "b", fleetv1.WorkKind_WORK_KIND_WRITE, f1, true)

	items, err := f.s.InboxItemsOfFollows(ctx, "a", []string{f1, f2})
	if err != nil {
		t.Fatalf("InboxItemsOfFollows: %v", err)
	}
	want := []int64{f.ids["w1"], f.ids["c2"], f.ids["w2"], f.ids["s1"]}
	if got := idsOf(items); !slices.Equal(got, want) {
		t.Fatalf("InboxItemsOfFollows(a, {%s, %s}) ids = %v, want %v", f1, f2, got, want)
	}
	if got, err := f.s.InboxItemsOfFollows(ctx, "a", nil); err != nil || len(got) != 0 {
		t.Fatalf("empty follow set = %v, %v, want none", idsOf(got), err)
	}
	if got, err := f.s.InboxItemsOfFollows(ctx, "a", []string{"not-an-id"}); err != nil || len(got) != 0 {
		t.Fatalf("unknown follow = %v, %v, want none", idsOf(got), err)
	}

	text, ok := sqlcQueryTexts(t)["ListInboxItemsOfFollows"]
	if !ok {
		t.Fatalf("query ListInboxItemsOfFollows is not defined in %s", queryPlanSource)
	}
	details := planDetails(t, f.s.read.DB, "ListInboxItemsOfFollows", text)
	t.Logf("EXPLAIN QUERY PLAN of ListInboxItemsOfFollows:\n%s", strings.Join(details, "\n"))
	const search = "SEARCH host_inbox USING INDEX " + hostInboxFollowIndexName
	if !slices.ContainsFunc(details, func(d string) bool {
		return strings.HasPrefix(d, search+" ") && strings.Contains(d, "host = $1") &&
			strings.Contains(d, "follow = ANY")
	}) {
		t.Errorf("plan of ListInboxItemsOfFollows %q does not contain %q", details, search)
	}
	for _, detail := range details {
		if strings.HasPrefix(detail, "SCAN host_inbox") {
			t.Errorf("plan of ListInboxItemsOfFollows has %q, want the follow index, not a scan", detail)
		}
	}
}
