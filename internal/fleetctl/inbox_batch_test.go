package fleetctl_test

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// batchKeeper returns a Keeper over a store whose calls are counted, whose clock reads inboxNow and which logs to logs. It also
// returns the store and its Counter.
func batchKeeper(t *testing.T, logs io.Writer) (*fleetctl.Keeper, *store.Store, *storetest.Counter) {
	t.Helper()
	st, _, counter := openCountingKeeperStore(t)
	keeper := fleetctl.New(fleetctl.Config{
		Store:  st,
		Now:    inboxNow,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	return keeper, st, counter
}

// batchLaunch returns the marshaled Work of a launch, a host-work item a Take sends as it sends any other item.
func batchLaunch(t *testing.T) []byte {
	t.Helper()
	body, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{}}})
	if err != nil {
		t.Fatalf("marshal launch: %v", err)
	}
	return body
}

// batchCount returns how many of the statements of call are query.
func batchCount(call store.Call, query string) int {
	n := 0
	for _, name := range call.Queries {
		if name == query {
			n++
		}
	}
	return n
}

// batchResultOf returns the Result stored for item id of host. It fails the test when the item holds none.
func batchResultOf(t *testing.T, st *store.Store, host, id string) *fleetv1.Result {
	t.Helper()
	item, held, err := st.WorkItem(t.Context(), host, mustParseID(t, id))
	if err != nil || !held || item.Result == nil {
		t.Fatalf("item %s of %s: held %t, result %v, err %v, want a stored Result", id, host, held, item.Result, err)
	}
	result := &fleetv1.Result{}
	if err = proto.Unmarshal(item.Result, result); err != nil {
		t.Fatalf("decode result of item %s of %s: %v", id, host, err)
	}
	return result
}

// mustParseID returns the item id that id spells in decimal. It fails the test when id is not one.
func mustParseID(t *testing.T, id string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatalf("item id %q: %v", id, err)
	}
	return n
}

// resultOfReport returns the report that carries result, as a host sends a Result.
func resultOfReport(result *fleetv1.Result) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}}
}

// TestInboxBatchTakePassClaimsInOneWrite queues n updates for a host and runs one Take over them. The Take's pass reads the
// host's unsettled items once and claims all n in one write, and then it sends them in id order.
func TestInboxBatchTakePassClaimsInOneWrite(t *testing.T) {
	t.Parallel()
	const n = 4
	keeper, _, counter := batchKeeper(t, io.Discard)
	ids := make([]string, 0, n)
	for i := range n {
		ids = append(ids, queueUpdate(t, keeper, "b", strconv.Itoa(1000+i)))
	}

	writes := len(counter.Writes())
	reads := counter.Reads("ListUnsettledInbox")
	sent := takeWorks(t, keeper, "b", n)

	var claimWrites, claims int
	for _, call := range counter.Writes()[writes:] {
		if c := batchCount(call, "ClaimInboxItem"); c > 0 {
			claimWrites++
			claims += c
		}
	}
	if claimWrites != 1 || claims != n {
		t.Fatalf("Take pass made %d writes claiming %d items, want one write claiming %d", claimWrites, claims, n)
	}
	if got := counter.Reads("ListUnsettledInbox") - reads; got != 1 {
		t.Fatalf("Take pass read the unsettled list %d times, want once", got)
	}
	if len(sent) != n {
		t.Fatalf("Take sent %d Works, want %d", len(sent), n)
	}
	for i, id := range ids {
		if sent[i].GetId() != id {
			t.Fatalf("Work %d sent = %s, want %s", i, sent[i].GetId(), id)
		}
	}
}

// TestInboxBatchSettleReadsNoList settles the Results of the three items a Take sent. Each settle reads and updates its own row
// by id, so none of the settles reads any unsettled list.
func TestInboxBatchSettleReadsNoList(t *testing.T) {
	t.Parallel()
	keeper, st, counter := batchKeeper(t, io.Discard)
	ids := []string{
		queueUpdate(t, keeper, "b", "1111"),
		queueUpdate(t, keeper, "b", "2222"),
		queueUpdate(t, keeper, "b", "3333"),
	}
	if sent := takeWorks(t, keeper, "b", len(ids)); len(sent) != len(ids) {
		t.Fatalf("Take sent %d Works, want %d", len(sent), len(ids))
	}

	lists := []string{"ListUnsettledInbox", "ListUnsettledInboxAll", "ListUnsettledInboxAllByID"}
	before := make(map[string]int, len(lists))
	for _, list := range lists {
		before[list] = counter.Reads(list)
	}
	for _, id := range ids {
		if _, err := keeper.Report(t.Context(), "b", resultReport(id)); err != nil {
			t.Fatalf("Report of %s: %v", id, err)
		}
	}
	for _, list := range lists {
		if got := counter.Reads(list) - before[list]; got != 0 {
			t.Fatalf("settling %d Results read %s %d times, want none", len(ids), list, got)
		}
	}
	if items, err := st.UnsettledWork(t.Context(), "b"); err != nil || len(items) != 0 {
		t.Fatalf("unsettled after the settles = %v, %v, want none", idsOf(items), err)
	}
}

// TestInboxBatchRedeliveryAfterDroppedStream lets a Take send the first of two claimed items, and then fails to send the second,
// as a dropped stream does. Neither has a Result, so both stay unsettled, and the next Take sends both again, in order.
func TestInboxBatchRedeliveryAfterDroppedStream(t *testing.T) {
	t.Parallel()
	keeper, st, _ := batchKeeper(t, io.Discard)
	ctx := t.Context()
	first := queueUpdate(t, keeper, "b", "1111")
	second := queueUpdate(t, keeper, "b", "2222")

	errDropped := errors.New("stream dropped")
	var delivered []*fleetv1.Work
	err := keeper.Take(ctx, "b", func(resp *fleetv1.TakeResponse) error {
		if len(delivered) == 1 {
			return errDropped
		}
		delivered = append(delivered, resp.GetWork())
		return nil
	})
	if !errors.Is(err, errDropped) {
		t.Fatalf("Take over a dropped stream = %v, want the send's error", err)
	}
	if len(delivered) != 1 || !proto.Equal(delivered[0], updateWork(first, "1111")) {
		t.Fatalf("before the drop, Take delivered %v, want only %s", delivered, first)
	}
	items, err := st.UnsettledWork(ctx, "b")
	if err != nil || !slices.Equal(idsOf(items), []string{first, second}) {
		t.Fatalf("after the drop, unsettled = %v, %v, want %s and %s", idsOf(items), err, first, second)
	}

	again := takeWorks(t, keeper, "b", 2)
	if len(again) != 2 || !proto.Equal(again[0], updateWork(first, "1111")) ||
		!proto.Equal(again[1], updateWork(second, "2222")) {
		t.Fatalf("the next Take sent %v, want %s then %s", again, first, second)
	}
}

// TestInboxBatchCancel cancels two host-work items the controller started with. The untaken item, which no Take sent, is
// settled canceled and is never sent. The taken item gets a cancel Work that names it, which a Take sends in place of the item,
// and the cancel's Result settles the item too.
func TestInboxBatchCancel(t *testing.T) {
	t.Parallel()
	keeper, st, _ := batchKeeper(t, io.Discard)
	ctx := t.Context()
	untaken, err := st.QueueWork(
		ctx, "b", fleetv1.WorkKind_WORK_KIND_LAUNCH, store.WorkOwner{}, batchLaunch(t), inboxNow(),
	)
	if err != nil {
		t.Fatalf("queue untaken launch: %v", err)
	}
	taken, err := st.QueueWork(
		ctx, "c", fleetv1.WorkKind_WORK_KIND_LAUNCH, store.WorkOwner{}, batchLaunch(t), inboxNow(),
	)
	if err != nil {
		t.Fatalf("queue taken launch: %v", err)
	}
	if sent := takeWorks(t, keeper, "c", 1); len(sent) != 1 || sent[0].GetId() != strconv.FormatInt(taken, 10) {
		t.Fatalf("Take of c sent %v, want the launch %d", sent, taken)
	}

	if err = keeper.CancelOrphans(ctx); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	if got := batchResultOf(t, st, "b", strconv.FormatInt(untaken, 10)).GetResultCode(); got !=
		fleetv1.ResultCode_RESULT_CODE_CANCELED {
		t.Fatalf("untaken launch settled with code %v, want canceled", got)
	}
	if items, err := st.UnsettledWork(ctx, "b"); err != nil || len(items) != 0 {
		t.Fatalf("host b unsettled after cancel = %v, %v, want none", idsOf(items), err)
	}

	cancels := takeWorks(t, keeper, "c", 1)
	if len(cancels) != 1 || cancels[0].GetCancel().GetWork() != strconv.FormatInt(taken, 10) {
		t.Fatalf("Take of c after cancel sent %v, want one cancel of %d", cancels, taken)
	}
	cancelID := cancels[0].GetId()
	if _, err = keeper.Report(ctx, "c", resultReport(cancelID)); err != nil {
		t.Fatalf("Report of the cancel: %v", err)
	}
	if got := batchResultOf(t, st, "c", strconv.FormatInt(taken, 10)).GetResultCode(); got !=
		fleetv1.ResultCode_RESULT_CODE_CANCELED {
		t.Fatalf("cancelled launch settled with code %v, want canceled", got)
	}
	if items, err := st.UnsettledWork(ctx, "c"); err != nil || len(items) != 0 {
		t.Fatalf("host c unsettled after the cancel's Result = %v, %v, want none", idsOf(items), err)
	}
}

// TestInboxBatchLateResultForSettledRow settles an item with a Result, and then reports a second Result for it. The second is
// logged and changes nothing: the stored Result stays the first, and its Report answers without an error.
func TestInboxBatchLateResultForSettledRow(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	keeper, st, _ := batchKeeper(t, &logs)
	ctx := t.Context()
	id := queueUpdate(t, keeper, "b", "1111")
	if sent := takeWorks(t, keeper, "b", 1); len(sent) != 1 {
		t.Fatalf("Take sent %d Works, want 1", len(sent))
	}

	first := &fleetv1.Result{Id: id, Ok: true, Detail: "first"}
	if _, err := keeper.Report(ctx, "b", resultOfReport(first)); err != nil {
		t.Fatalf("Report of the first Result: %v", err)
	}
	late := &fleetv1.Result{Id: id, Ok: false, Detail: "late"}
	if _, err := keeper.Report(ctx, "b", resultOfReport(late)); err != nil {
		t.Fatalf("Report of the late Result: %v", err)
	}

	if got := batchResultOf(t, st, "b", id); !proto.Equal(got, first) {
		t.Fatalf("stored Result after a late one = %v, want the first %v", got, first)
	}
	if got := strings.Count(logs.String(), "result for unknown or settled work"); got != 1 {
		t.Fatalf("logged %d unknown results, want 1 for the late Result:\n%s", got, logs.String())
	}
}
