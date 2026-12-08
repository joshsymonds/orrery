package fleetctl_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	// The blank import registers the "sqlite3" driver the stored Results are read with.
	_ "github.com/mattn/go-sqlite3"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// inboxNow is the time the test Keeper's clock reads, and so when each item is queued, taken and settled.
func inboxNow() time.Time {
	return time.Unix(1700005000, 0)
}

// testArgv is the install argv the tests queue updates with.
func testArgv() []string {
	return []string{"install", "{host}"}
}

// testKeeper returns a Keeper over a new store file that logs to logs, and the store and its path, which a test reads
// the inbox through.
func testKeeper(t *testing.T, logs io.Writer) (*fleetctl.Keeper, *store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    inboxNow,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	return keeper, st, path
}

// queueUpdate queues an update of target on host and returns the id the Keeper answers with. It fails the test unless
// the update was queued.
func queueUpdate(t *testing.T, keeper *fleetctl.Keeper, host, target string) string {
	t.Helper()
	id, queued, err := keeper.QueueUpdate(t.Context(), host, target, testArgv(), nil)
	if err != nil {
		t.Fatalf("QueueUpdate %s %s: %v", host, target, err)
	}
	if !queued {
		t.Fatalf("QueueUpdate %s %s: queued = false, want true", host, target)
	}
	return id
}

// updateWork returns the Work of an update of target under id, as a Take sends it.
func updateWork(id, target string) *fleetv1.Work {
	return &fleetv1.Work{Id: id, Kind: &fleetv1.Work_UpdateOrrery{
		UpdateOrrery: &fleetv1.UpdateOrrery{TargetBuild: target, Argv: testArgv()},
	}}
}

// resultReport returns the report of a successful Result for the Work id, as a host sends it.
func resultReport(id string) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{
		Result: &fleetv1.Result{Id: id, Ok: true},
	}}
}

// takeWorks runs a Take of host that ends once it has sent n Works, and returns the Works in the order it sent them.
func takeWorks(t *testing.T, keeper *fleetctl.Keeper, host string, n int) []*fleetv1.Work {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var sent []*fleetv1.Work
	err := keeper.Take(ctx, host, func(resp *fleetv1.TakeResponse) error {
		sent = append(sent, resp.GetWork())
		if len(sent) == n {
			cancel()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Take %s: %v", host, err)
	}
	return sent
}

// startTake runs a Take of host in its own goroutine. The Work of each message it sends is received from the returned
// channel, and its return value from the other once it returns.
func startTake(ctx context.Context, keeper *fleetctl.Keeper, host string) (<-chan *fleetv1.Work, <-chan error) {
	work := make(chan *fleetv1.Work)
	result := make(chan error, 1)
	go func() {
		result <- keeper.Take(ctx, host, func(resp *fleetv1.TakeResponse) error {
			select {
			case work <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return work, result
}

// idsOf returns the ids of the items, in order, in the decimal form a Work carries them.
func idsOf(items []store.InboxItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, itemID(item))
	}
	return ids
}

// itemID returns the id of item in the decimal form a Work carries it.
func itemID(item store.InboxItem) string {
	return strconv.FormatInt(item.ID, 10)
}

// TestHostTakesStreamsQueuedInOrder checks that a Take sends the unsettled work of its host first, marking each taken as
// it goes, and then each item queued while it is open, in order, as it is queued.
func TestHostTakesStreamsQueuedInOrder(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	first := queueUpdate(t, keeper, "b", "1111")

	firstCtx, cancelFirst := context.WithCancel(t.Context())
	t.Cleanup(cancelFirst)
	got, done := startTake(firstCtx, keeper, "b")

	if work := <-got; !proto.Equal(work, updateWork(first, "1111")) {
		t.Fatalf("first Work = %v, want %v", work, updateWork(first, "1111"))
	}
	second := queueUpdate(t, keeper, "b", "2222")
	if work := <-got; !proto.Equal(work, updateWork(second, "2222")) {
		t.Fatalf("second Work = %v, want %v", work, updateWork(second, "2222"))
	}
	third := queueUpdate(t, keeper, "b", "3333")
	if work := <-got; !proto.Equal(work, updateWork(third, "3333")) {
		t.Fatalf("third Work = %v, want %v", work, updateWork(third, "3333"))
	}

	items, err := st.UnsettledWork(t.Context(), "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if want := []string{first, second, third}; !reflect.DeepEqual(idsOf(items), want) {
		t.Fatalf("unsettled = %v, want %v", idsOf(items), want)
	}
	for _, item := range items {
		if !item.Taken.Equal(inboxNow()) {
			t.Errorf("item %s taken = %v, want taken as it was sent at %v", itemID(item), item.Taken, inboxNow())
		}
	}

	// A second Take of the host replaces the first, which ends. The second sends the unsettled work again, taken or not,
	// and then each item queued after it.
	secondCtx, cancelSecond := context.WithCancel(t.Context())
	t.Cleanup(cancelSecond)
	gotSecond, doneSecond := startTake(secondCtx, keeper, "b")
	if err := <-done; err != nil {
		t.Fatalf("replaced Take returned %v, want nil", err)
	}
	for _, want := range []string{first, second, third} {
		if work := <-gotSecond; work.GetId() != want {
			t.Fatalf("replacing Take sent work %s, want %s", work.GetId(), want)
		}
	}
	fourth := queueUpdate(t, keeper, "b", "4444")
	if work := <-gotSecond; !proto.Equal(work, updateWork(fourth, "4444")) {
		t.Fatalf("replacing Take's next Work = %v, want %v", work, updateWork(fourth, "4444"))
	}

	cancelSecond()
	if err := <-doneSecond; err != nil {
		t.Fatalf("Take returned %v after ctx ended, want nil", err)
	}
}

// TestHostTakesSettledOnlyByResult checks that a Take never settles an item, that a Result settles its host's item
// once, and that a Result for an unknown or settled id is logged and changes nothing.
func TestHostTakesSettledOnlyByResult(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	keeper, st, _ := testKeeper(t, &logs)
	ctx := t.Context()
	id := queueUpdate(t, keeper, "b", "1111")

	if sent := takeWorks(t, keeper, "b", 1); len(sent) != 1 || !proto.Equal(sent[0], updateWork(id, "1111")) {
		t.Fatalf("Take sent %v, want the one update %s", sent, id)
	}
	items, err := st.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork after Take: %v", err)
	}
	if want := []string{id}; !reflect.DeepEqual(idsOf(items), want) {
		t.Fatalf("Take settled work: unsettled = %v, want %v", idsOf(items), want)
	}

	if _, err := keeper.Report(ctx, "b", resultReport("99")); err != nil {
		t.Fatalf("Report unknown id: %v", err)
	}
	if _, err := keeper.Report(ctx, "c", resultReport(id)); err != nil {
		t.Fatalf("Report on another host: %v", err)
	}
	if items, err = st.UnsettledWork(ctx, "b"); err != nil || len(items) != 1 {
		t.Fatalf("Results for unknown or another host's id settled work: unsettled = %v, %v", idsOf(items), err)
	}

	if _, err := keeper.Report(ctx, "b", resultReport(id)); err != nil {
		t.Fatalf("Report: %v", err)
	}
	if items, err = st.UnsettledWork(ctx, "b"); err != nil || len(items) != 0 {
		t.Fatalf("after Result, unsettled = %v, %v, want none", idsOf(items), err)
	}
	if _, err := keeper.Report(ctx, "b", resultReport(id)); err != nil {
		t.Fatalf("Report of a settled id: %v", err)
	}

	// The settled item stays out of the next Take, which sends only the item queued after it.
	after := queueUpdate(t, keeper, "b", "3333")
	if sent := takeWorks(t, keeper, "b", 1); len(sent) != 1 || !proto.Equal(sent[0], updateWork(after, "3333")) {
		t.Fatalf("Take after the Result sent %v, want only %s", sent, after)
	}
	if got := strings.Count(logs.String(), "result for unknown or settled work"); got != 3 {
		t.Errorf("logged %d unknown results, want 3 (unknown id, another host's id, settled id):\n%s",
			got, logs.String())
	}
}

// TestHostTakesReconnectGetsUnsettledAgain checks that items a Take sent and no Result settled are sent again by the
// next Take of the host, taken or not, and that a settled item is not.
func TestHostTakesReconnectGetsUnsettledAgain(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	first := queueUpdate(t, keeper, "b", "1111")
	second := queueUpdate(t, keeper, "b", "2222")

	errBroken := errors.New("stream broke")
	err := keeper.Take(ctx, "b", func(*fleetv1.TakeResponse) error { return errBroken })
	if !errors.Is(err, errBroken) {
		t.Fatalf("Take with a failing send = %v, want the send's error", err)
	}
	items, err := st.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork after failed send: %v", err)
	}
	if want := []string{first, second}; !reflect.DeepEqual(idsOf(items), want) {
		t.Fatalf("after failed send, unsettled = %v, want %v", idsOf(items), want)
	}
	// The Take's one claim marked both items taken, though only the first reached the host. Neither has a Result.
	if !items[0].Taken.Equal(inboxNow()) || !items[1].Taken.Equal(inboxNow()) {
		t.Fatalf("after failed send, taken = %v, %v, want both taken by the one claim at %v",
			items[0].Taken, items[1].Taken, inboxNow())
	}

	sent := takeWorks(t, keeper, "b", 2)
	if len(sent) != 2 || !proto.Equal(sent[0], updateWork(first, "1111")) ||
		!proto.Equal(sent[1], updateWork(second, "2222")) {
		t.Fatalf("reconnected Take sent %v, want the two unsettled updates in order", sent)
	}

	if _, err := keeper.Report(ctx, "b", resultReport(first)); err != nil {
		t.Fatalf("Report first: %v", err)
	}
	if sent := takeWorks(t, keeper, "b", 1); len(sent) != 1 || !proto.Equal(sent[0], updateWork(second, "2222")) {
		t.Fatalf("Take after the first Result sent %v, want only the second update", sent)
	}
}

// TestHostTakesWaitsWhileDisconnected checks that items queued for a host with no open Take wait in the store, untaken,
// and that the next Take of the host sends them in order.
func TestHostTakesWaitsWhileDisconnected(t *testing.T) {
	t.Parallel()
	keeper, _, path := testKeeper(t, io.Discard)
	first := queueUpdate(t, keeper, "b", "1111")
	second := queueUpdate(t, keeper, "b", "2222")

	stats, err := store.NewReader(path).InboxStats(t.Context())
	if err != nil {
		t.Fatalf("InboxStats: %v", err)
	}
	if want := map[string]store.InboxStat{"b": {Untaken: 2, FirstQueued: inboxNow()}}; !reflect.DeepEqual(stats, want) {
		t.Fatalf("while disconnected, InboxStats = %+v, want %+v", stats, want)
	}
	// Another host's Take sends that host's item and none of b's, which keep waiting.
	elsewhere := queueUpdate(t, keeper, "c", "9999")
	if sent := takeWorks(t, keeper, "c", 1); len(sent) != 1 || !proto.Equal(sent[0], updateWork(elsewhere, "9999")) {
		t.Fatalf("Take of host c sent %v, want only %s", sent, elsewhere)
	}

	sent := takeWorks(t, keeper, "b", 2)
	if len(sent) != 2 || !proto.Equal(sent[0], updateWork(first, "1111")) ||
		!proto.Equal(sent[1], updateWork(second, "2222")) {
		t.Fatalf("connected Take sent %v, want %s then %s", sent, first, second)
	}
	stats, err = store.NewReader(path).InboxStats(t.Context())
	if err != nil {
		t.Fatalf("InboxStats after Take: %v", err)
	}
	if len(stats) != 0 {
		t.Fatalf("after Take, InboxStats = %+v, want none untaken", stats)
	}
}

// TestHostTakesQueueUpdateOnce checks that QueueUpdate queues an update of a target once while the host holds it
// unsettled, and queues it again once a Result settles it.
func TestHostTakesQueueUpdateOnce(t *testing.T) {
	t.Parallel()
	keeper, st, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	first := queueUpdate(t, keeper, "b", "1111")

	again, queued, err := keeper.QueueUpdate(ctx, "b", "1111", testArgv(), nil)
	if err != nil {
		t.Fatalf("QueueUpdate again: %v", err)
	}
	if again != first || queued {
		t.Fatalf("QueueUpdate again = %q, %v, want %q, false", again, queued, first)
	}
	other := queueUpdate(t, keeper, "b", "2222")
	elsewhere := queueUpdate(t, keeper, "c", "1111")

	items, err := st.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	if want := []string{first, other}; !reflect.DeepEqual(idsOf(items), want) {
		t.Fatalf("host b unsettled = %v, want %v", idsOf(items), want)
	}
	elsewhereItems, err := st.UnsettledWork(ctx, "c")
	if err != nil || !reflect.DeepEqual(idsOf(elsewhereItems), []string{elsewhere}) {
		t.Fatalf("host c unsettled = %v, %v, want only %s", idsOf(elsewhereItems), err, elsewhere)
	}

	if _, err := keeper.Report(ctx, "b", resultReport(first)); err != nil {
		t.Fatalf("Report: %v", err)
	}
	requeued, queued, err := keeper.QueueUpdate(ctx, "b", "1111", testArgv(), nil)
	if err != nil {
		t.Fatalf("QueueUpdate after Result: %v", err)
	}
	if !queued || requeued == first {
		t.Fatalf("QueueUpdate after Result = %q, %v, want a new item queued", requeued, queued)
	}
}

// TestHostTakesListsUnsettledUpdates checks that Hosts lists each host with an unsettled item, with its unsettled
// UpdateOrrery items in id order, and drops an update once a Result settles it.
func TestHostTakesListsUnsettledUpdates(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	ctx := t.Context()
	first := queueUpdate(t, keeper, "b", "1111")
	second := queueUpdate(t, keeper, "b", "2222")
	elsewhere := queueUpdate(t, keeper, "c", "3333")

	want := []*fleetv1.HostRecord{
		{Name: "b", Updates: []*fleetv1.QueuedUpdate{
			{Id: first, TargetBuild: "1111"},
			{Id: second, TargetBuild: "2222"},
		}},
		{Name: "c", Updates: []*fleetv1.QueuedUpdate{{Id: elsewhere, TargetBuild: "3333"}}},
	}
	checkHosts := func(when string, want []*fleetv1.HostRecord) {
		t.Helper()
		hosts, err := keeper.Hosts(ctx)
		if err != nil {
			t.Fatalf("Hosts %s: %v", when, err)
		}
		if len(hosts) != len(want) {
			t.Fatalf("Hosts %s = %v, want %v", when, hosts, want)
		}
		for i := range want {
			if !proto.Equal(hosts[i], want[i]) {
				t.Fatalf("Hosts %s[%d] = %v, want %v", when, i, hosts[i], want[i])
			}
		}
	}
	checkHosts("with two hosts' updates", want)

	if _, err := keeper.Report(ctx, "b", resultReport(first)); err != nil {
		t.Fatalf("Report: %v", err)
	}
	want[0].Updates = want[0].Updates[1:]
	checkHosts("after a Result settles the first", want)
}

// storedResult returns the Result the store at path holds for inbox item id, read on a connection of its own. It fails
// the test when the item holds none.
func storedResult(t *testing.T, path, id string) *fleetv1.Result {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store connection: %v", err)
		}
	}()
	var raw []byte
	if err := db.QueryRow("SELECT result FROM host_inbox WHERE id = ?", id).Scan(&raw); err != nil {
		t.Fatalf("read result of item %s: %v", id, err)
	}
	if raw == nil {
		t.Fatalf("item %s holds no Result, want one", id)
	}
	result := &fleetv1.Result{}
	if err := proto.Unmarshal(raw, result); err != nil {
		t.Fatalf("decode result of item %s: %v", id, err)
	}
	return result
}

// TestUpdateSupersedesInboxSettlesNamedItems checks that a queued update settles each item it supersedes that names an
// unsettled UpdateOrrery of its host, with a Result that names the new item, and leaves alone the item of another host
// and an id that names nothing. A Take of the host then sends only the items still unsettled.
func TestUpdateSupersedesInboxSettlesNamedItems(t *testing.T) {
	t.Parallel()
	keeper, st, path := testKeeper(t, io.Discard)
	ctx := t.Context()
	oldA := queueUpdate(t, keeper, "b", "1111")
	oldB := queueUpdate(t, keeper, "b", "2222")
	keptC := queueUpdate(t, keeper, "b", "3333")
	elsewhere := queueUpdate(t, keeper, "c", "4444")

	newD, queued, err := keeper.QueueUpdate(ctx, "b", "5555", testArgv(), []string{oldA, oldB, elsewhere, "not-an-id"})
	if err != nil {
		t.Fatalf("QueueUpdate superseding: %v", err)
	}
	if !queued {
		t.Fatalf("QueueUpdate superseding: queued = false, want the update queued")
	}

	for _, old := range []string{oldA, oldB} {
		want := &fleetv1.Result{
			Id:     old,
			Detail: "superseded by inbox item " + newD + ", an UpdateOrrery for 5555",
		}
		if got := storedResult(t, path, old); !proto.Equal(got, want) {
			t.Errorf("settled result of %s = %v, want %v", old, got, want)
		}
	}

	items, err := st.UnsettledWork(ctx, "b")
	if err != nil {
		t.Fatalf("UnsettledWork b: %v", err)
	}
	if want := []string{keptC, newD}; !reflect.DeepEqual(idsOf(items), want) {
		t.Fatalf("host b unsettled = %v, want %v", idsOf(items), want)
	}
	elsewhereItems, err := st.UnsettledWork(ctx, "c")
	if err != nil || !reflect.DeepEqual(idsOf(elsewhereItems), []string{elsewhere}) {
		t.Fatalf("host c unsettled = %v, %v, want only %s", idsOf(elsewhereItems), err, elsewhere)
	}

	sent := takeWorks(t, keeper, "b", 2)
	if len(sent) != 2 || !proto.Equal(sent[0], updateWork(keptC, "3333")) ||
		!proto.Equal(sent[1], updateWork(newD, "5555")) {
		t.Fatalf("Take of b sent %v, want %s then %s", sent, keptC, newD)
	}
}

// TestHostTakesCallsTheTakeOpenedHook checks that each Take calls the hook OnReady set with the host it takes for, once its
// stream is open, so a caller hears that the host can take work again, and that a cleared hook is not called.
func TestHostTakesCallsTheTakeOpenedHook(t *testing.T) {
	t.Parallel()
	keeper, _, _ := testKeeper(t, io.Discard)
	opened := make(chan string, 2)
	keeper.OnReady(func(host string) { opened <- host })

	ctx, cancel := context.WithCancel(t.Context())
	_, done := startTake(ctx, keeper, "c")
	if host := <-opened; host != "c" {
		t.Fatalf("hook called with %q, want c", host)
	}
	cancel()
	<-done

	keeper.OnReady(nil)
	again, cancelAgain := context.WithCancel(t.Context())
	got, doneAgain := startTake(again, keeper, "c")
	second := queueUpdate(t, keeper, "c", "2222")
	if work := <-got; work.GetId() != second {
		t.Fatalf("Work = %v, want item %s, so the second Take was open", work, second)
	}
	cancelAgain()
	<-doneAgain
	if len(opened) != 0 {
		t.Errorf("a cleared hook was called with %q", <-opened)
	}
}
