package fleetctl_test

import (
	"context"
	"io"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func TestOpenTakeDuringBlockedQueue(t *testing.T) {
	t.Parallel()
	keeper, _, counter := batchKeeper(t, io.Discard)
	cancel, _, done := startOpenTake(t, keeper)
	defer endTake(t, cancel, done)

	const other = "other"
	held := counter.Hold(func(call store.Call) bool { return batchCount(call, "InsertInboxItem") > 0 })
	defer held.Release()
	queued := make(chan error, 1)
	go func() {
		_, _, _, err := keeper.Send(t.Context(), other, sendTextWork("hello"))
		queued <- err
	}()
	<-held.Reached()

	checked := make(chan bool, 1)
	go func() { checked <- keeper.OpenTake(paneHost) && !keeper.OpenTake(other) }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case ok := <-checked:
		if !ok {
			t.Error("only the pane host should have an open Take")
		}
	case <-guard:
		t.Error("OpenTake waited for a blocked fleet queue write")
	}
	held.Release()
	if err := <-queued; err != nil {
		t.Fatalf("Send: %v", err)
	}
}

// pushAndRead answers the two pushes of the follow named follow on followHost that split data in half, the first at offset from and
// the second after it, and then reads feed, which must give data once each. A push that is not taken, because it is answered hold
// or at a gap, fails the test, and so does a read that gives other bytes. The pushes are answered on the test's own goroutine, and
// the read follows them, so it returns what they took.
func pushAndRead(t *testing.T, keeper *fleetctl.Keeper, follow string, feed io.Reader, from int64, data string) {
	t.Helper()
	half := len(data) / 2
	pushes := []struct {
		offset int64
		data   string
	}{{from, data[:half]}, {from + int64(half), data[half:]}}
	for _, push := range pushes {
		resp := followPush(t, keeper, follow, push.offset, push.data)
		if resp.GetHold() || resp.GetNeed() != 0 {
			t.Fatalf("push of %q at %d answered need %d hold %v, want the feed to take it",
				push.data, push.offset, resp.GetNeed(), resp.GetHold())
		}
	}
	buf := make([]byte, len(data)+8)
	n, err := feed.Read(buf)
	if err != nil || string(buf[:n]) != data {
		t.Fatalf("feed read %q, %v, want %q", buf[:n], err, data)
	}
}

// TestOutputNoWriteWaitDuringCursorWrite holds open the cursor write of the follow that the test pushes output for, and checks that
// the pushes of that follow are answered and their bytes read from the feed while the write is held. A push that waited for the
// write would not return until the write was released, so the test would never get past its push.
func TestOutputNoWriteWaitDuringCursorWrite(t *testing.T) {
	t.Parallel()
	keeper, _, counter := batchKeeper(t, io.Discard)
	ctx := t.Context()
	follow := followItem(t, keeper)
	feed := keeper.Feed(followHost, follow, 0)

	held := counter.Hold(func(call store.Call) bool { return batchCount(call, "ReplaceUntakenCursor") > 0 })
	defer held.Release()
	cursor := make(chan error, 1)
	go func() {
		cursor <- keeper.Cursor(ctx, followHost, &fleetv1.Cursor{Follow: follow, Consumed: 0, ReplayFrom: 0})
	}()
	<-held.Reached()

	pushAndRead(t, keeper, follow, feed, 0, "abcdef")
	held.Release()
	if err := <-cursor; err != nil {
		t.Fatalf("Cursor: %v", err)
	}
}

// TestOutputNoWriteWaitDuringClaimOrSettle holds open, under the inbox mutex, the claim write of a Take pass and then the settle write
// of a Result, and checks that the pushes of the follow are answered and read while each write is held. The Take sends the follow
// and then an update queued after it, and the update's Result is the settle that is held.
func TestOutputNoWriteWaitDuringClaimOrSettle(t *testing.T) {
	t.Parallel()
	keeper, _, counter := batchKeeper(t, io.Discard)
	ctx, cancel := context.WithCancel(t.Context())
	follow := followItem(t, keeper)
	feed := keeper.Feed(followHost, follow, 0)

	claimHold := counter.Hold(func(call store.Call) bool { return batchCount(call, "ClaimInboxItem") > 0 })
	defer claimHold.Release()
	sent, ended := startTake(ctx, keeper, followHost)
	defer func() {
		cancel()
		<-ended
	}()

	<-claimHold.Reached()
	pushAndRead(t, keeper, follow, feed, 0, "abcdef")
	claimHold.Release()
	select {
	case work := <-sent:
		if work.GetId() != follow {
			t.Fatalf("the first Work sent is %s, want the follow %s", work.GetId(), follow)
		}
	case err := <-ended:
		t.Fatalf("Take ended before it sent the follow: %v", err)
	}

	update := queueUpdate(t, keeper, followHost, "1111")
	select {
	case work := <-sent:
		if work.GetId() != update {
			t.Fatalf("the Work sent after the follow is %s, want the update %s", work.GetId(), update)
		}
	case err := <-ended:
		t.Fatalf("Take ended before it sent the update: %v", err)
	}

	settleHold := counter.Hold(func(call store.Call) bool { return batchCount(call, "SettleInboxItem") > 0 })
	defer settleHold.Release()
	settled := make(chan error, 1)
	go func() {
		_, err := keeper.Report(ctx, followHost, &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{
			Result: &fleetv1.Result{Id: update, Ok: true},
		}})
		settled <- err
	}()
	<-settleHold.Reached()

	pushAndRead(t, keeper, follow, feed, 6, "ghijkl")
	settleHold.Release()
	if err := <-settled; err != nil {
		t.Fatalf("Report of the update's Result: %v", err)
	}
}
