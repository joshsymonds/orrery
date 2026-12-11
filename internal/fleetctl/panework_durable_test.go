package fleetctl_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// passCallTimeout lets the clock pass CallTimeout for the controller: it fires each timer the controller started, and returns
// how many it fired. A call starts no timer, so a call's wait has nothing for the clock to fire.
func passCallTimeout(rig *paneRig) int {
	fired := 0
	for {
		select {
		case timer := <-rig.timers:
			close(timer.fire)
			fired++
		default:
			return fired
		}
	}
}

// awaitUnsettled waits until the inbox of paneHost holds n unsettled items, and returns their ids in id order. It reads the
// inbox once, then once for each signal on queued, which the Keeper's OnQueued hook sends as it queues an item. It fails at the
// guard of t, naming the items the inbox held at its last read.
func awaitUnsettled(t *testing.T, st *store.Store, queued <-chan struct{}, n int) []string {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	read := func() []store.InboxItem {
		items, err := st.UnsettledWork(t.Context(), paneHost)
		if err != nil {
			t.Fatalf("UnsettledWork %s: %v", paneHost, err)
		}
		return items
	}
	items := read()
	for len(items) < n {
		select {
		case <-queued:
			items = read()
		case <-guard:
			t.Fatalf("%s holds %d unsettled items %v at the guard, want %d", paneHost, len(items), idsOf(items), n)
		}
	}
	return idsOf(items)
}

// TestPaneWorkMessagesCallWithdrawnOnlyByCancel checks that a call is withdrawn by its asker's leaving and by nothing else. A
// Take that ends, a Take that a later one replaces, and a clock that passes CallTimeout each leave the call unsettled, and the
// next Take sends it again. When the asker leaves, the Take that sent the call sends a cancel Work naming it, and the call
// answers with the asker's ctx error.
func TestPaneWorkMessagesCallWithdrawnOnlyByCancel(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	askerCtx, leave := context.WithCancel(t.Context())
	defer leave()
	cancelFirst, firstWorks, firstErr := startOpenTake(t, rig.keeper)
	answers := startCall(askerCtx, rig.keeper, screenWork())
	id := (<-firstWorks).GetId()

	endTake(t, cancelFirst, firstErr)
	if fired := passCallTimeout(rig); fired != 0 {
		t.Fatalf("the clock passing CallTimeout fired %d timers of a call, want none", fired)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{id}) {
		t.Fatalf("unsettled after the Take ended = %v, want the call %s", ids, id)
	}

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	defer cancelSecond()
	secondWorks, secondErr := runTake(secondCtx, rig.keeper)
	if got := (<-secondWorks).GetId(); got != id {
		t.Fatalf("second Take's first Work = %s, want the call %s sent again", got, id)
	}
	thirdCtx, cancelThird := context.WithCancel(t.Context())
	defer cancelThird()
	thirdWorks, thirdErr := runTake(thirdCtx, rig.keeper)
	if err := <-secondErr; err != nil {
		t.Fatalf("replaced Take returned %v, want nil", err)
	}
	if got := (<-thirdWorks).GetId(); got != id {
		t.Fatalf("replacing Take's first Work = %s, want the call %s sent again", got, id)
	}
	if fired := passCallTimeout(rig); fired != 0 {
		t.Fatalf("the clock passing CallTimeout fired %d timers of a call, want none", fired)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{id}) {
		t.Fatalf("unsettled after the replacement = %v, want the call %s", ids, id)
	}

	leave()
	cancel := <-thirdWorks
	if got := cancel.GetCancel().GetWork(); got != id {
		t.Fatalf("cancel names %q, want the call %s", got, id)
	}
	if err := (<-answers).err; !errors.Is(err, context.Canceled) {
		t.Fatalf("Call after its asker left = %v, want the asker's context.Canceled", err)
	}
	reportFrom(t, rig.keeper, resultReport(cancel.GetId()))
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the cancel's Result = %v, want the call settled", ids)
	}
	endTake(t, cancelThird, thirdErr)
}

// TestPaneWorkMessagesCallQueuedWithNoTake checks that a call is queued whether or not its host holds a Take, and whether or not
// the host is behind. With no Take it waits, and the first Take sends it, and its Result answers the call. A behind host's Take
// sends only its update, so the call waits until the host reports the controller's protocol, and then the Take sends it.
func TestPaneWorkMessagesCallQueuedWithNoTake(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	answers := startCall(ctx, rig.keeper, screenWork())
	takeCtx, cancelTake := context.WithCancel(ctx)
	works, takeErr := runTake(takeCtx, rig.keeper)
	sent := <-works
	if !proto.Equal(sent, withID(screenWork(), sent.GetId())) {
		t.Fatalf("sent %v, want the screen Work under the call's item", sent)
	}
	want := screenAnswer(sent.GetId())
	reportFrom(t, rig.keeper, reportOf(want))
	if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, want) {
		t.Fatalf("Call = %v, error %v, want the Result %v", answer.result, answer.err, want)
	}
	endTake(t, cancelTake, takeErr)

	reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
	marker := queueUpdate(t, rig.keeper, paneHost, "1111")
	behindAnswers := startCall(ctx, rig.keeper, screenWork())
	behindCtx, cancelBehind := context.WithCancel(ctx)
	behindWorks, behindErr := runTake(behindCtx, rig.keeper)
	if first := <-behindWorks; first.GetId() != marker {
		t.Fatalf("behind host's first Work = %s, want the update %s: its Take sends no call", first.GetId(), marker)
	}
	reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
	next := <-behindWorks
	if next.GetScreen() == nil {
		t.Fatalf("after the host caught up, sent %v, want the call", next)
	}
	reportFrom(t, rig.keeper, reportOf(screenAnswer(next.GetId())))
	if answer := <-behindAnswers; answer.err != nil || answer.result.GetId() != next.GetId() {
		t.Fatalf("behind Call = %v, error %v, want the answer to %s", answer.result, answer.err, next.GetId())
	}
	endTake(t, cancelBehind, behindErr)
}

// TestPaneWorkMessagesSendNeverWithdrawn checks that a send to a behind host, whose Take sends no send, is answered queued when
// CallTimeout passes, and stays unsettled: no timer, no caller and no Take's end withdraws it. The send is sent when the host
// catches up, and a Take that ends or a later Take sends it again, until its failed Result reaches Config.Undelivered.
func TestPaneWorkMessagesSendNeverWithdrawn(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	reportFrom(t, rig.keeper, protocolHeartbeat(behindProtocol))
	answers := startSend(ctx, rig.keeper, sendTextWork("hi"))

	timer := <-rig.timers
	if timer.duration != fleetctl.CallTimeout {
		t.Fatalf("Send's timer = %v, want CallTimeout %v", timer.duration, fleetctl.CallTimeout)
	}
	close(timer.fire)
	answer := <-answers
	if answer.err != nil || !answer.queued || answer.result != nil {
		t.Fatalf("Send after CallTimeout = queued %v, result %v, error %v, want queued with no result",
			answer.queued, answer.result, answer.err)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{answer.id}) {
		t.Fatalf("unsettled after CallTimeout = %v, want the send %s: a send is never withdrawn", ids, answer.id)
	}

	reportFrom(t, rig.keeper, protocolHeartbeat(fleetctl.ProtocolVersion))
	sent := <-works
	if !proto.Equal(sent, withID(sendTextWork("hi"), answer.id)) {
		t.Fatalf("sent %v, want the send %s once the host caught up", sent, answer.id)
	}
	endTake(t, cancelTake, takeErr)

	nextCtx, cancelNext := context.WithCancel(ctx)
	nextWorks, nextErr := runTake(nextCtx, rig.keeper)
	if again := <-nextWorks; !proto.Equal(again, sent) {
		t.Fatalf("the next Take sent %v, want the send again: %v", again, sent)
	}
	failed := failedResult(answer.id)
	reportFrom(t, rig.keeper, reportOf(failed))
	got := takeUndelivery(t, rig)
	if !proto.Equal(got.work, sent) || !proto.Equal(got.result, failed) {
		t.Fatalf("Undelivered(%v, %v), want the failed send", got.work, got.result)
	}
	endTake(t, cancelNext, nextErr)
}

// TestPaneWorkMessagesDeltasNeverWaitOnAsker checks that the Reports of many deltas of a watch return while its asker reads
// nothing, and that the asker then receives them all, in the order they were reported.
func TestPaneWorkMessagesDeltasNeverWaitOnAsker(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	pushed := make(chan *orreryv1.WatchConversationResponse)
	watchErr := startWatch(ctx, rig.keeper, func(delta *orreryv1.WatchConversationResponse) error {
		pushed <- delta
		return nil
	})
	watchID := (<-works).GetId()

	const count = 50
	for seq := int64(1); seq <= count; seq++ {
		reportFrom(t, rig.keeper, deltaReport(watchID, seq))
	}
	reportFrom(t, rig.keeper, resultReport(watchID))
	for seq := int64(1); seq <= count; seq++ {
		if got := (<-pushed).GetSeq(); got != seq {
			t.Fatalf("pushed delta %d, want %d: the asker gets the deltas in the order they were reported", got, seq)
		}
	}
	if err := <-watchErr; err != nil {
		t.Fatalf("Watch after its Result = %v, want nil", err)
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWorkMessagesDeltasInSeqOrder checks how a watch's asker passes on the deltas the host numbers. The deltas of a run are
// passed in order, a delta whose seq has passed already in the run is dropped, and a seq of 1 after a higher one starts a new
// run and is passed. A delta numbered 0 is not numbered by its host, and is passed as it is.
func TestPaneWorkMessagesDeltasInSeqOrder(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	pushed := make(chan *orreryv1.WatchConversationResponse, 16)
	watchErr := startWatch(ctx, rig.keeper, func(delta *orreryv1.WatchConversationResponse) error {
		pushed <- delta
		return nil
	})
	watchID := (<-works).GetId()

	for _, seq := range []int64{1, 2, 3, 2, 1, 2, 4, 0} {
		reportFrom(t, rig.keeper, deltaReport(watchID, seq))
	}
	reportFrom(t, rig.keeper, resultReport(watchID))
	if err := <-watchErr; err != nil {
		t.Fatalf("Watch after its Result = %v, want nil", err)
	}
	for _, want := range []int64{1, 2, 3, 1, 2, 4, 0} {
		if got := (<-pushed).GetSeq(); got != want {
			t.Fatalf("pushed delta %d, want %d", got, want)
		}
	}
	if n := len(pushed); n != 0 {
		t.Fatalf("%d more deltas were passed, want none", n)
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWorkMessagesAskerGoneCancelsWatch checks that a watch whose asker goes is cancelled and its deltas are refused. A
// watch no Take has sent is settled canceled on the controller and never sent. A watch a Take has sent gets a cancel Work naming
// it, and the cancel's Result settles it.
func TestPaneWorkMessagesAskerGoneCancelsWatch(t *testing.T) {
	t.Parallel()
	t.Run("untaken", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		watchCtx, leave := context.WithCancel(t.Context())
		watchErr := startWatch(watchCtx, rig.keeper, func(*orreryv1.WatchConversationResponse) error {
			return nil
		})
		watchID := awaitUnsettled(t, rig.store, rig.queued, 1)[0]
		leave()
		if err := <-watchErr; err != nil {
			t.Fatalf("Watch after its asker went = %v, want nil", err)
		}
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the asker went = %v, want the watch settled canceled", ids)
		}
		_, err := rig.keeper.Report(t.Context(), paneHost, deltaReport(watchID, 1))
		if !errors.Is(err, fleetctl.ErrNoWatch) {
			t.Fatalf("delta of the cancelled watch = %v, want ErrNoWatch", err)
		}

		// The update is queued after the watch, so a Take that sent the watch would send it first.
		marker := queueUpdate(t, rig.keeper, paneHost, "1111")
		takeCtx, cancelTake := context.WithCancel(t.Context())
		works, takeErr := runTake(takeCtx, rig.keeper)
		if first := <-works; first.GetId() != marker {
			t.Fatalf("first Work = %s, want the update %s: the cancelled watch %s is not sent",
				first.GetId(), marker, watchID)
		}
		endTake(t, cancelTake, takeErr)
	})
	t.Run("taken", func(t *testing.T) {
		t.Parallel()
		rig := newPaneRig(t)
		cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
		watchCtx, leave := context.WithCancel(t.Context())
		watchErr := startWatch(watchCtx, rig.keeper, func(*orreryv1.WatchConversationResponse) error {
			return nil
		})
		watchID := (<-works).GetId()
		leave()
		if err := <-watchErr; err != nil {
			t.Fatalf("Watch after its asker went = %v, want nil", err)
		}
		_, err := rig.keeper.Report(t.Context(), paneHost, deltaReport(watchID, 1))
		if !errors.Is(err, fleetctl.ErrNoWatch) {
			t.Fatalf("delta of the cancelled watch = %v, want ErrNoWatch", err)
		}
		cancel := <-works
		if got := cancel.GetCancel().GetWork(); got != watchID {
			t.Fatalf("cancel names %q, want the watch %s", got, watchID)
		}
		reportFrom(t, rig.keeper, resultReport(cancel.GetId()))
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the cancel's Result = %v, want the watch settled", ids)
		}
		endTake(t, cancelTake, takeErr)
	})
}
