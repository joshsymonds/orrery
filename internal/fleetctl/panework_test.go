package fleetctl_test

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// paneHost is the host the pane tests work with.
const paneHost = "b"

// paneTimer is one timer a Keeper started with its After: duration is what it asked for, and fire is the channel it waits
// on, which the test fires by closing it.
type paneTimer struct {
	duration time.Duration
	fire     chan time.Time
}

// undelivery is one call of Config.Undelivered.
type undelivery struct {
	host   string
	work   *fleetv1.Work
	result *fleetv1.Result
}

// paneRig is a Keeper over a new store in a temporary directory, on the fake clock inboxNow. Each timer the Keeper starts
// is sent on timers, and each call of Config.Undelivered on undelivered, so the test drives both.
type paneRig struct {
	store       *store.Store
	keeper      *fleetctl.Keeper
	timers      chan paneTimer
	undelivered chan undelivery
}

// newPaneRig returns a paneRig with a Keeper over a new store, which the test closes when it ends.
func newPaneRig(t *testing.T) *paneRig {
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
	rig := &paneRig{store: st, timers: make(chan paneTimer, 16), undelivered: make(chan undelivery, 16)}
	rig.keeper = rig.newKeeper()
	return rig
}

// newKeeper returns a Keeper over the rig's store, with the rig's clock, timers and Undelivered. The test calls it again to
// start a new controller over the same store.
func (r *paneRig) newKeeper() *fleetctl.Keeper {
	return fleetctl.New(fleetctl.Config{
		Store:  r.store,
		Now:    inboxNow,
		Logger: slog.New(slog.DiscardHandler),
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			r.undelivered <- undelivery{host: host, work: work, result: result}
		},
		After: func(duration time.Duration) <-chan time.Time {
			timer := paneTimer{duration: duration, fire: make(chan time.Time)}
			r.timers <- timer
			return timer.fire
		},
	})
}

// screenWork returns the Work of a screen of a pane, without an id.
func screenWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Screen{Screen: &orreryv1.ScreenRequest{Pane: "%1"}}}
}

// sendTextWork returns the Work of sending text to a pane, without an id.
func sendTextWork(text string) *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_SendText{SendText: &orreryv1.SendTextRequest{Pane: "%1", Text: text}}}
}

// watchRequest returns the request of a watch of a pane.
func watchRequest() *orreryv1.WatchConversationRequest {
	return &orreryv1.WatchConversationRequest{Pane: "%1"}
}

// watchWork returns the Work of a watch_conversation of a pane, without an id.
func watchWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_WatchConversation{WatchConversation: watchRequest()}}
}

// withID sets the id of work to id, as a Take sends the Work of an item, and returns work.
func withID(work *fleetv1.Work, id string) *fleetv1.Work {
	work.Id = id
	return work
}

// screenAnswer returns the Result of a screen Work that succeeded, with an answer.
func screenAnswer(id string) *fleetv1.Result {
	return &fleetv1.Result{
		Id:     id,
		Ok:     true,
		Answer: &fleetv1.Result_Screen{Screen: &orreryv1.ScreenResponse{Screen: []byte("hello")}},
	}
}

// failedResult returns the Result of the Work id, which failed: the pane is gone.
func failedResult(id string) *fleetv1.Result {
	return &fleetv1.Result{Id: id, Ok: false, Detail: "pane gone", Code: "not_found"}
}

// reportOf returns the report of result, as a host sends it.
func reportOf(result *fleetv1.Result) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}}
}

// deltaReport returns the report of the delta with sequence seq of the watch with id watch.
func deltaReport(watch string, seq int64) *fleetv1.ReportRequest {
	return &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_PaneDelta{PaneDelta: &fleetv1.PaneDelta{
		Watch: watch,
		Delta: &orreryv1.WatchConversationResponse{Seq: seq},
	}}}
}

// reportFrom sends req from paneHost to keeper, and fails the test when the report is refused.
func reportFrom(t *testing.T, keeper *fleetctl.Keeper, req *fleetv1.ReportRequest) {
	t.Helper()
	if err := keeper.Report(t.Context(), paneHost, req); err != nil {
		t.Fatalf("Report from %s: %v", paneHost, err)
	}
}

// runTake runs a Take of paneHost in its own goroutine. The Work of each message it sends is received from the returned
// channel, and its return value from the other once it returns.
func runTake(ctx context.Context, keeper *fleetctl.Keeper) (<-chan *fleetv1.Work, <-chan error) {
	work := make(chan *fleetv1.Work)
	result := make(chan error, 1)
	go func() {
		result <- keeper.Take(ctx, paneHost, func(resp *fleetv1.TakeResponse) error {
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

// unsettledIDs returns the ids of the unsettled inbox items of paneHost, in id order.
func unsettledIDs(t *testing.T, st *store.Store) []string {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), paneHost)
	if err != nil {
		t.Fatalf("UnsettledWork %s: %v", paneHost, err)
	}
	return idsOf(items)
}

// queueRaw queues work of kind in host's inbox through the store, as a controller that has since restarted left it: no
// Keeper holds a caller for it. It returns the item's id in decimal.
func queueRaw(t *testing.T, st *store.Store, host string, kind fleetv1.WorkKind, work *fleetv1.Work) string {
	t.Helper()
	body, err := proto.Marshal(work)
	if err != nil {
		t.Fatalf("marshal %s work: %v", kind, err)
	}
	id, err := st.QueueWork(t.Context(), host, kind, store.WorkOwner{}, body, inboxNow())
	if err != nil {
		t.Fatalf("QueueWork %s: %v", kind, err)
	}
	return strconv.FormatInt(id, 10)
}

// startOpenTake runs a Take of host, and returns once that Take is open, so a Call, Send or Watch that follows finds it
// open. It queues an update that only an open Take sends, receives it through the Take, and settles it. It returns the
// Take's cancel, the Work channel after that update, and the channel of the Take's return value.
func startOpenTake(t *testing.T, keeper *fleetctl.Keeper) (context.CancelFunc, <-chan *fleetv1.Work, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	marker := queueUpdate(t, keeper, paneHost, "0000")
	works, done := runTake(ctx, keeper)
	if got := <-works; got.GetId() != marker {
		t.Fatalf("first Work = %s, want the marker update %s", got.GetId(), marker)
	}
	reportFrom(t, keeper, resultReport(marker))
	return cancel, works, done
}

// endTake stops the Take that cancel stops, and fails the test unless the Take returned nil.
func endTake(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Take returned %v, want nil", err)
	}
}

// unavailableOf returns the *UnavailableError that err is, and fails the test when err is not one.
func unavailableOf(t *testing.T, err error) *fleetctl.UnavailableError {
	t.Helper()
	var unavailable *fleetctl.UnavailableError
	if !errors.As(err, &unavailable) {
		t.Fatalf("error = %v, want an *UnavailableError", err)
	}
	return unavailable
}

// callAnswer is what a Call answered with.
type callAnswer struct {
	result *fleetv1.Result
	err    error
}

// startCall runs a Call of work on paneHost in its own goroutine, and returns the channel its answer comes on.
func startCall(ctx context.Context, keeper *fleetctl.Keeper, work *fleetv1.Work) <-chan callAnswer {
	answers := make(chan callAnswer, 1)
	go func() {
		result, err := keeper.Call(ctx, paneHost, work)
		answers <- callAnswer{result: result, err: err}
	}()
	return answers
}

// sendAnswer is what a Send answered with.
type sendAnswer struct {
	id     string
	queued bool
	result *fleetv1.Result
	err    error
}

// startSend runs a Send of work to host in its own goroutine, and returns the channel its answer comes on.
func startSend(ctx context.Context, keeper *fleetctl.Keeper, host string, work *fleetv1.Work) <-chan sendAnswer {
	answers := make(chan sendAnswer, 1)
	go func() {
		id, queued, result, err := keeper.Send(ctx, host, work)
		answers <- sendAnswer{id: id, queued: queued, result: result, err: err}
	}()
	return answers
}

// startWatch runs a Watch of watchRequest on host in its own goroutine, passing its deltas to send, and returns the channel
// its return value comes on.
func startWatch(
	ctx context.Context,
	keeper *fleetctl.Keeper,
	host string,
	send func(*orreryv1.WatchConversationResponse) error,
) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- keeper.Watch(ctx, host, watchRequest(), send)
	}()
	return done
}

// takeUndelivery returns the one call of Config.Undelivered that the test expects, and fails the test when there is none.
func takeUndelivery(t *testing.T, rig *paneRig) undelivery {
	t.Helper()
	select {
	case got := <-rig.undelivered:
		return got
	default:
	}
	t.Fatal("Undelivered was not called")
	return undelivery{}
}

// noUndelivery fails the test when Config.Undelivered was called.
func noUndelivery(t *testing.T, rig *paneRig) {
	t.Helper()
	select {
	case got := <-rig.undelivered:
		t.Fatalf("Undelivered was called with %v, want no call", got)
	default:
	}
}

// TestPaneWorkKeeperCallAnswered checks that a Call queues one inbox item for its host, sends it once, and answers with
// the Result the host reports for that item, which settles it.
func TestPaneWorkKeeperCallAnswered(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCall(t.Context(), rig.keeper, screenWork())

	sent := <-works
	id := sent.GetId()
	if !proto.Equal(sent, withID(screenWork(), id)) {
		t.Fatalf("sent %v, want the screen Work under the call's item %s", sent, id)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{id}) {
		t.Fatalf("unsettled while the call waits = %v, want its one item %s", ids, id)
	}

	want := screenAnswer(id)
	reportFrom(t, rig.keeper, reportOf(want))
	answer := <-answers
	if answer.err != nil {
		t.Fatalf("Call: %v", answer.err)
	}
	if !proto.Equal(answer.result, want) {
		t.Fatalf("Call answered %v, want the Result %v", answer.result, want)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the Result = %v, want none", ids)
	}
	if timer := <-rig.timers; timer.duration != fleetctl.CallTimeout {
		t.Fatalf("Call's timer = %v, want CallTimeout %v", timer.duration, fleetctl.CallTimeout)
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWorkKeeperOrphanNotSent checks that a new Keeper over a store that holds a call and a watch with no caller
// withdraws them without sending them, and still sends a send, which it reports Undelivered when it fails.
func TestPaneWorkKeeperOrphanNotSent(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	orphanCall := queueRaw(t, rig.store, "b", fleetv1.WorkKind_WORK_KIND_SCREEN, screenWork())
	orphanWatch := queueRaw(t, rig.store, "b", fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION, watchWork())
	send := queueRaw(t, rig.store, "b", fleetv1.WorkKind_WORK_KIND_SEND_TEXT, sendTextWork("hi"))

	rig.keeper = rig.newKeeper()
	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeErr := runTake(takeCtx, rig.keeper)
	first := <-works
	if !proto.Equal(first, withID(sendTextWork("hi"), send)) {
		t.Fatalf("first Work = %v, want the send %s, not the orphaned call %s or watch %s",
			first, send, orphanCall, orphanWatch)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{send}) {
		t.Fatalf("unsettled = %v, want only the send %s: the orphans are withdrawn", ids, send)
	}

	failed := failedResult(send)
	reportFrom(t, rig.keeper, reportOf(failed))
	got := takeUndelivery(t, rig)
	if got.host != "b" || !proto.Equal(got.work, withID(sendTextWork("hi"), send)) || !proto.Equal(got.result, failed) {
		t.Fatalf("Undelivered(%s, %v, %v), want the failed send", got.host, got.work, got.result)
	}

	marker := queueUpdate(t, rig.keeper, "b", "1111")
	if next := <-works; next.GetId() != marker {
		t.Fatalf("next Work = %s, want the queued update %s", next.GetId(), marker)
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWorkKeeperRefusesOtherKinds checks that a Call refuses a send, and a Send refuses a call, without queuing
// anything.
func TestPaneWorkKeeperRefusesOtherKinds(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	if _, err := rig.keeper.Call(ctx, "b", sendTextWork("hi")); err == nil {
		t.Fatal("Call of a send_text = nil error, want refusal")
	}
	if _, _, _, err := rig.keeper.Send(ctx, "b", screenWork()); err == nil {
		t.Fatal("Send of a screen = nil error, want refusal")
	}
	if _, err := rig.keeper.Call(ctx, "b", &fleetv1.Work{}); err == nil {
		t.Fatal("Call of a Work with no kind = nil error, want refusal")
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("refused work queued %v, want nothing", ids)
	}
}

// TestOfflineSendQueuesKeeperCallUnavailable checks that a Call to a host with no open Take answers unavailable at once,
// naming the host and when it was last heard, and queues nothing.
func TestOfflineSendQueuesKeeperCallUnavailable(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	reportFrom(t, rig.keeper, heartbeatReport())

	_, err := rig.keeper.Call(ctx, "b", screenWork())
	unavailable := unavailableOf(t, err)
	if unavailable.Host != "b" || !unavailable.Heard.Equal(inboxNow()) {
		t.Fatalf("UnavailableError = %+v, want host b heard at %v", unavailable, inboxNow())
	}
	if !strings.Contains(err.Error(), "host b") || !strings.Contains(err.Error(), inboxNow().Format(time.RFC3339)) {
		t.Fatalf("error %q names neither the host nor when it was last heard", err)
	}

	_, err = rig.keeper.Call(ctx, "c", screenWork())
	if never := unavailableOf(t, err); !never.Heard.IsZero() || !strings.Contains(err.Error(), "never been heard") {
		t.Fatalf("host c's error = %q, want a host never heard", err)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unavailable Call queued %v, want nothing", ids)
	}
	if len(rig.timers) != 0 {
		t.Fatalf("unavailable Call started %d timers, want none", len(rig.timers))
	}
}

// TestOfflineSendQueuesKeeperCallWithdrawnOnCallerExit checks that a Call whose caller goes before the host answers is
// withdrawn: it answers unavailable, and its item is settled and never sent again.
func TestOfflineSendQueuesKeeperCallWithdrawnOnCallerExit(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	callCtx, cancelCall := context.WithCancel(t.Context())
	answers := startCall(callCtx, rig.keeper, screenWork())

	<-works
	cancelCall()
	unavailableOf(t, (<-answers).err)
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the caller went = %v, want the call's item withdrawn", ids)
	}
	marker := queueUpdate(t, rig.keeper, "b", "1111")
	if next := <-works; next.GetId() != marker {
		t.Fatalf("next Work = %s, want the update %s: the withdrawn call is not sent again", next.GetId(), marker)
	}
	endTake(t, cancelTake, takeErr)
}

// TestOfflineSendQueuesKeeperCallWithdrawnOnTakeEnd checks that a Call whose host's Take ends before the host answers is
// withdrawn, and that the next Take of the host does not send it again.
func TestOfflineSendQueuesKeeperCallWithdrawnOnTakeEnd(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCall(ctx, rig.keeper, screenWork())

	<-works
	endTake(t, cancelTake, takeErr)
	unavailableOf(t, (<-answers).err)

	marker := queueUpdate(t, rig.keeper, "b", "1111")
	nextCtx, cancelNext := context.WithCancel(ctx)
	nextWorks, nextErr := runTake(nextCtx, rig.keeper)
	if next := <-nextWorks; next.GetId() != marker {
		t.Fatalf("next Take's first Work = %s, want the update %s", next.GetId(), marker)
	}
	endTake(t, cancelNext, nextErr)
}

// TestOfflineSendQueuesKeeperCallWithdrawnOnTakeReplaced checks that a Call is withdrawn when a later Take of its host
// replaces the Take it was sent by, and that the replacing Take does not send it.
func TestOfflineSendQueuesKeeperCallWithdrawnOnTakeReplaced(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelFirst, firstWorks, firstErr := startOpenTake(t, rig.keeper)
	defer cancelFirst()
	answers := startCall(ctx, rig.keeper, screenWork())
	<-firstWorks

	// The second Take replaces the first, which returns nil, and the item the call queued is withdrawn rather than sent
	// by the second. The update queued after the replacement is the second Take's first Work.
	secondCtx, cancelSecond := context.WithCancel(ctx)
	secondWorks, secondErr := runTake(secondCtx, rig.keeper)
	if err := <-firstErr; err != nil {
		t.Fatalf("replaced Take returned %v, want nil", err)
	}
	unavailableOf(t, (<-answers).err)
	marker := queueUpdate(t, rig.keeper, "b", "1111")
	if next := <-secondWorks; next.GetId() != marker {
		t.Fatalf("replacing Take's first Work = %s, want the update %s", next.GetId(), marker)
	}
	endTake(t, cancelSecond, secondErr)
}

// TestOfflineSendQueuesKeeperCallWithdrawnAtTimeout checks that a Call the host does not answer within CallTimeout is
// withdrawn, and that a Result the host reports after that settles nothing and is not sent again.
func TestOfflineSendQueuesKeeperCallWithdrawnAtTimeout(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startCall(t.Context(), rig.keeper, screenWork())

	sent := <-works
	timer := <-rig.timers
	if timer.duration != fleetctl.CallTimeout {
		t.Fatalf("Call's timer = %v, want CallTimeout %v", timer.duration, fleetctl.CallTimeout)
	}
	close(timer.fire)
	unavailableOf(t, (<-answers).err)
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the timeout = %v, want the call's item withdrawn", ids)
	}

	reportFrom(t, rig.keeper, reportOf(screenAnswer(sent.GetId())))
	marker := queueUpdate(t, rig.keeper, "b", "1111")
	if next := <-works; next.GetId() != marker {
		t.Fatalf("next Work = %s, want the update %s: the timed-out call is not sent again", next.GetId(), marker)
	}
	endTake(t, cancelTake, takeErr)
}

// TestOfflineSendQueuesKeeperSendsLandInOrder checks that Sends to a host with no open Take answer queued at once, and
// that the host's next Take lands them in the order they were queued.
func TestOfflineSendQueuesKeeperSendsLandInOrder(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	queued := make([]string, 0, 3)
	for _, text := range []string{"a", "b", "c"} {
		id, isQueued, result, err := rig.keeper.Send(ctx, "b", sendTextWork(text))
		if err != nil || !isQueued || result != nil {
			t.Fatalf("Send %q = queued %v, result %v, error %v, want queued with no result",
				text, isQueued, result, err)
		}
		queued = append(queued, id)
	}
	if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, queued) {
		t.Fatalf("unsettled = %v, want the three sends %v", ids, queued)
	}

	sent := takeWorks(t, rig.keeper, "b", 3)
	for i, text := range []string{"a", "b", "c"} {
		if !proto.Equal(sent[i], withID(sendTextWork(text), queued[i])) {
			t.Fatalf("Take sent %v at %d, want send %q under %s", sent[i], i, text, queued[i])
		}
	}
	for _, id := range queued {
		reportFrom(t, rig.keeper, reportOf(&fleetv1.Result{Id: id, Ok: true}))
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the results = %v, want none", ids)
	}
	noUndelivery(t, rig)
}

// TestOfflineSendQueuesKeeperUndeliveredOnLateLanding checks that a Send answered queued, to a host with no open Take,
// whose Work later lands with a failed Result is passed to Undelivered with the Work and its Result.
func TestOfflineSendQueuesKeeperUndeliveredOnLateLanding(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	id, queued, _, err := rig.keeper.Send(ctx, "b", sendTextWork("hi"))
	if err != nil || !queued {
		t.Fatalf("Send = queued %v, error %v, want queued", queued, err)
	}

	takeCtx, cancelTake := context.WithCancel(ctx)
	works, takeErr := runTake(takeCtx, rig.keeper)
	if sent := <-works; !proto.Equal(sent, withID(sendTextWork("hi"), id)) {
		t.Fatalf("landed Work = %v, want the send %s", sent, id)
	}
	failed := failedResult(id)
	reportFrom(t, rig.keeper, reportOf(failed))

	got := takeUndelivery(t, rig)
	if got.host != "b" || !proto.Equal(got.work, withID(sendTextWork("hi"), id)) || !proto.Equal(got.result, failed) {
		t.Fatalf("Undelivered(%s, %v, %v), want the failed send", got.host, got.work, got.result)
	}
	endTake(t, cancelTake, takeErr)
}

// TestOfflineSendQueuesKeeperUndeliveredAfterTimeout checks that a Send the host did not answer within CallTimeout answers
// queued, and that its Work's failed Result, when it later lands, is passed to Undelivered.
func TestOfflineSendQueuesKeeperUndeliveredAfterTimeout(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startSend(ctx, rig.keeper, "b", sendTextWork("hi"))

	sent := <-works
	timer := <-rig.timers
	close(timer.fire)
	answer := <-answers
	if answer.err != nil || !answer.queued || answer.result != nil {
		t.Fatalf("Send after the timeout = queued %v, result %v, error %v, want queued with no result",
			answer.queued, answer.result, answer.err)
	}
	if answer.id != sent.GetId() {
		t.Fatalf("Send answered id %s, want %s", answer.id, sent.GetId())
	}

	failed := failedResult(sent.GetId())
	reportFrom(t, rig.keeper, reportOf(failed))
	got := takeUndelivery(t, rig)
	if !proto.Equal(got.work, withID(sendTextWork("hi"), sent.GetId())) || !proto.Equal(got.result, failed) {
		t.Fatalf("Undelivered(%v, %v), want the failed send", got.work, got.result)
	}
	endTake(t, cancelTake, takeErr)
}

// TestOfflineSendQueuesKeeperAnsweredWithResult checks that a Send whose host answers it in time gets the Result, queued
// false, and that Undelivered is not called for a failed Result its caller was answered with.
func TestOfflineSendQueuesKeeperAnsweredWithResult(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	answers := startSend(ctx, rig.keeper, "b", sendTextWork("hi"))

	sent := <-works
	want := failedResult(sent.GetId())
	reportFrom(t, rig.keeper, reportOf(want))
	answer := <-answers
	if answer.err != nil || answer.queued || !proto.Equal(answer.result, want) {
		t.Fatalf("Send = queued %v, result %v, error %v, want the failed Result, not queued", answer.queued,
			answer.result, answer.err)
	}
	noUndelivery(t, rig)
	endTake(t, cancelTake, takeErr)
}

// TestPaneWatchPushKeeperDeltasInOrder checks that a watch passes the deltas the host reports for it to its caller in
// the order they are reported, and that the watch ends with its Result, after which a delta is refused.
func TestPaneWatchPushKeeperDeltasInOrder(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	pushed := make(chan *orreryv1.WatchConversationResponse, 8)
	watchErr := startWatch(ctx, rig.keeper, "b", func(delta *orreryv1.WatchConversationResponse) error {
		pushed <- delta
		return nil
	})

	sent := <-works
	watchID := sent.GetId()
	if !proto.Equal(sent, withID(watchWork(), watchID)) {
		t.Fatalf("sent %v, want the watch under %s", sent, watchID)
	}
	for seq := int64(1); seq <= 3; seq++ {
		reportFrom(t, rig.keeper, deltaReport(watchID, seq))
	}
	for seq := int64(1); seq <= 3; seq++ {
		if got := (<-pushed).GetSeq(); got != seq {
			t.Fatalf("pushed delta %d, want %d: deltas are passed in order", got, seq)
		}
	}

	reportFrom(t, rig.keeper, resultReport(watchID))
	if err := <-watchErr; err != nil {
		t.Fatalf("Watch after its Result = %v, want nil", err)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the watch's Result = %v, want none", ids)
	}
	if err := rig.keeper.Report(ctx, "b", deltaReport(watchID, 4)); !errors.Is(err, fleetctl.ErrNoWatch) {
		t.Fatalf("delta after the watch ended = %v, want ErrNoWatch", err)
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWatchPushKeeperRefusesDeltaAfterCallerLeaves checks that a watch whose caller goes is withdrawn, and that a delta
// for it, or for an id that names no watch, is refused with ErrNoWatch.
func TestPaneWatchPushKeeperRefusesDeltaAfterCallerLeaves(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watchErr := startWatch(watchCtx, rig.keeper, "b", func(*orreryv1.WatchConversationResponse) error { return nil })

	watchID := (<-works).GetId()
	cancelWatch()
	if err := <-watchErr; err != nil {
		t.Fatalf("Watch after its caller went = %v, want nil", err)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the caller went = %v, want the watch withdrawn", ids)
	}
	for _, watch := range []string{watchID, "999999"} {
		if err := rig.keeper.Report(ctx, "b", deltaReport(watch, 1)); !errors.Is(err, fleetctl.ErrNoWatch) {
			t.Fatalf("delta of watch %s = %v, want ErrNoWatch", watch, err)
		}
	}
	endTake(t, cancelTake, takeErr)
}

// TestPaneWatchPushKeeperUnavailableWithoutTake checks that a watch of a host with no open Take answers unavailable at
// once, and queues nothing.
func TestPaneWatchPushKeeperUnavailableWithoutTake(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	err := rig.keeper.Watch(t.Context(), "b", watchRequest(), func(*orreryv1.WatchConversationResponse) error {
		return nil
	})
	if unavailable := unavailableOf(t, err); unavailable.Host != "b" || !unavailable.Heard.IsZero() {
		t.Fatalf("UnavailableError = %+v, want host b never heard", unavailable)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unavailable watch queued %v, want nothing", ids)
	}
}

// TestPaneWatchPushKeeperSendFailureWithdraws checks that a watch whose caller's send fails returns that failure, and is
// withdrawn so that a delta after it is refused.
func TestPaneWatchPushKeeperSendFailureWithdraws(t *testing.T) {
	t.Parallel()
	rig := newPaneRig(t)
	ctx := t.Context()
	cancelTake, works, takeErr := startOpenTake(t, rig.keeper)
	errStream := errors.New("stream closed")
	watchErr := startWatch(ctx, rig.keeper, "b", func(*orreryv1.WatchConversationResponse) error {
		return errStream
	})

	watchID := (<-works).GetId()
	reportFrom(t, rig.keeper, deltaReport(watchID, 1))
	if err := <-watchErr; !errors.Is(err, errStream) {
		t.Fatalf("Watch = %v, want the send's failure", err)
	}
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the send failed = %v, want the watch withdrawn", ids)
	}
	if err := rig.keeper.Report(ctx, "b", deltaReport(watchID, 2)); !errors.Is(err, fleetctl.ErrNoWatch) {
		t.Fatalf("delta after the send failed = %v, want ErrNoWatch", err)
	}
	endTake(t, cancelTake, takeErr)
}
