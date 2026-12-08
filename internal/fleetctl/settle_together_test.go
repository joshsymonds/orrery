package fleetctl_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// settleTogetherWaiting is how many Results wait behind the write a test holds open.
const settleTogetherWaiting = 4

// TestSettleWaitingTogetherOneWrite holds open the write that settles the first Result of a host. While it is held, each of
// settleTogetherWaiting more Results is reported, and each Report waits. Releasing the write settles all of them in one more
// write, and each Report returns only once its own item is settled.
//
// The Keeper's clock signals each Result as it arrives, before the Result's write can begin, so the test releases the held write
// only once every waiting Result is queued.
func TestSettleWaitingTogetherOneWrite(t *testing.T) {
	t.Parallel()
	st, _, counter := openCountingKeeperStore(t)
	arrivals := make(chan struct{}, 2*(settleTogetherWaiting+1))
	keeper := fleetctl.New(fleetctl.Config{
		Store: st,
		Now: func() time.Time {
			arrivals <- struct{}{}
			return inboxNow()
		},
	})
	ctx := t.Context()
	ids := make([]int64, 0, settleTogetherWaiting+1)
	for i := range settleTogetherWaiting + 1 {
		body, err := proto.Marshal(updateWork("", strconv.Itoa(2000+i)))
		if err != nil {
			t.Fatalf("marshal update %d: %v", i, err)
		}
		id, err := st.QueueWork(ctx, "b", fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY, store.WorkOwner{}, body, inboxNow())
		if err != nil {
			t.Fatalf("queue update %d: %v", i, err)
		}
		ids = append(ids, id)
	}

	hold := counter.Hold(func(call store.Call) bool { return slices.Contains(call.Queries, "SettleInboxItem") })
	leader := make(chan error, 1)
	go func() {
		_, err := keeper.Report(ctx, "b", resultReport(strconv.FormatInt(ids[0], 10)))
		leader <- err
	}()
	<-hold.Reached()
	<-arrivals // the first Result's arrival, which came before its write

	type reply struct {
		err     error
		settled bool
	}
	replies := make(chan reply, settleTogetherWaiting)
	for _, id := range ids[1:] {
		go func() {
			_, err := keeper.Report(ctx, "b", resultReport(strconv.FormatInt(id, 10)))
			item, held, readErr := st.WorkItem(ctx, "b", id)
			replies <- reply{err: errors.Join(err, readErr), settled: held && !item.Settled.IsZero()}
		}()
	}
	for range settleTogetherWaiting {
		<-arrivals
	}
	hold.Release()

	if err := <-leader; err != nil {
		t.Fatalf("Report of the first Result: %v", err)
	}
	for range settleTogetherWaiting {
		r := <-replies
		if r.err != nil {
			t.Fatalf("Report of a waiting Result: %v", r.err)
		}
		if !r.settled {
			t.Errorf("a Report returned before its item was settled")
		}
	}

	var settling []store.Call
	for _, call := range counter.Writes() {
		if slices.Contains(call.Queries, "SettleInboxItem") {
			settling = append(settling, call)
		}
	}
	if len(settling) != 2 {
		t.Fatalf("writes settling Results = %d, want 2: the held write, then one for the %d waiting",
			len(settling), settleTogetherWaiting)
	}
	if got := batchCount(settling[0], "SettleInboxItem"); got != 1 {
		t.Fatalf("the held write settled %d Results, want 1", got)
	}
	if got := batchCount(settling[1], "SettleInboxItem"); got != settleTogetherWaiting {
		t.Fatalf("the write after the held one settled %d Results, want all %d waiting", got, settleTogetherWaiting)
	}
}
