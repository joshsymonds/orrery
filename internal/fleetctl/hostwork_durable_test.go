package fleetctl_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// hostWorkKinds returns each kind of host work, from launch on, which a CallHost queues in a host's inbox.
func hostWorkKinds() []fleetv1.WorkKind {
	return []fleetv1.WorkKind{
		fleetv1.WorkKind_WORK_KIND_LAUNCH,
		fleetv1.WorkKind_WORK_KIND_FOLLOW,
		fleetv1.WorkKind_WORK_KIND_STOP,
		fleetv1.WorkKind_WORK_KIND_KILL,
		fleetv1.WorkKind_WORK_KIND_CLEAR,
		fleetv1.WorkKind_WORK_KIND_STOP_ORPHAN,
		fleetv1.WorkKind_WORK_KIND_SESSIONS,
		fleetv1.WorkKind_WORK_KIND_GIT,
		fleetv1.WorkKind_WORK_KIND_COMMAND,
		fleetv1.WorkKind_WORK_KIND_FILE,
		fleetv1.WorkKind_WORK_KIND_GATE_LAUNCH,
		fleetv1.WorkKind_WORK_KIND_GATE_STOP,
		fleetv1.WorkKind_WORK_KIND_GATE_CLEAR,
		fleetv1.WorkKind_WORK_KIND_EXIT_RECORD,
		fleetv1.WorkKind_WORK_KIND_KILL_LEFTOVERS,
		fleetv1.WorkKind_WORK_KIND_PROCESS_ALIVE,
		fleetv1.WorkKind_WORK_KIND_HOLDER_ALIVE,
		fleetv1.WorkKind_WORK_KIND_WAKE_PANE,
		fleetv1.WorkKind_WORK_KIND_DECLINE_PANE,
	}
}

// durableClock is the clock of the durable tests. Now signals queued each time the Keeper reads it, which it does under its
// lock when it queues an item, before the item is stored, so that a test which then takes the Keeper's lock, as Ready does,
// finds the item stored. After records each timer the Keeper asks for, and advance fires the timers that its time has passed.
type durableClock struct {
	queued chan struct{}
	mu     sync.Mutex
	now    time.Time
	timers []durableTimer
	asked  int
}

// durableTimer is a timer the Keeper asked for: the time it fires at, and the channel it fires on.
type durableTimer struct {
	at   time.Time
	fire chan time.Time
}

// newDurableClock returns a durableClock at the fleet tests' fixed time, with no timers set.
func newDurableClock() *durableClock {
	return &durableClock{queued: make(chan struct{}, 64), now: inboxNow()}
}

// Now returns the clock's time, and signals queued.
func (c *durableClock) Now() time.Time {
	select {
	case c.queued <- struct{}{}:
	default:
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After sets a timer that fires d after the clock's time, and returns the channel it fires on.
func (c *durableClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked++
	fire := make(chan time.Time, 1)
	c.timers = append(c.timers, durableTimer{at: c.now.Add(d), fire: fire})
	return fire
}

// advance moves the clock on by d, and fires each timer whose time has passed.
func (c *durableClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	var pending []durableTimer
	for _, timer := range c.timers {
		if timer.at.After(c.now) {
			pending = append(pending, timer)
			continue
		}
		timer.fire <- c.now
	}
	c.timers = pending
}

// timersAsked returns how many timers the Keeper has asked for.
func (c *durableClock) timersAsked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked
}

// ownedCall is one call of Config.Owned.
type ownedCall struct {
	host   string
	owner  fleetctl.Owner
	work   *fleetv1.Work
	result *fleetv1.Result
}

// durableRig is the controller of the durable tests: a store file, and a Keeper over it with the durable clock, whose Owned
// calls go to owned. newKeeper starts a Keeper over the same store, so a test can restart the controller.
type durableRig struct {
	store *store.Store
	path  string
	clock *durableClock
	owned chan ownedCall
}

// newDurableRig returns a durableRig over a new store, which the test closes when it ends.
func newDurableRig(t *testing.T) *durableRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return &durableRig{store: st, path: path, clock: newDurableClock(), owned: make(chan ownedCall, 64)}
}

// newKeeper returns a Keeper over the rig's store, on the rig's clock, whose Owned calls go to the rig.
func (r *durableRig) newKeeper() *fleetctl.Keeper {
	return fleetctl.New(fleetctl.Config{
		Store:  r.store,
		Now:    r.clock.Now,
		After:  r.clock.After,
		Logger: slog.New(slog.DiscardHandler),
		Owned: func(host string, owner fleetctl.Owner, work *fleetv1.Work, result *fleetv1.Result) {
			r.owned <- ownedCall{host: host, owner: owner, work: work, result: result}
		},
	})
}

// emptyWorkOf returns the Work of kind t's test names, with the field of that kind set to an empty message and no id.
func emptyWorkOf(t *testing.T, kind fleetv1.WorkKind) *fleetv1.Work {
	t.Helper()
	work := &fleetv1.Work{}
	msg := work.ProtoReflect()
	field := msg.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(kind))
	if field == nil {
		t.Fatalf("the Work has no field for kind %s", kind)
	}
	msg.Set(field, msg.NewField(field))
	return work
}

// receiveWork returns the next Work the stream sends, and fails the test when answers delivers an answer first, since the
// call that the answer belongs to then ended without its Work being sent. A nil answers waits for the Work alone.
func receiveWork(t *testing.T, works <-chan *fleetv1.Work, answers <-chan callAnswer) *fleetv1.Work {
	t.Helper()
	select {
	case work := <-works:
		return work
	case answer := <-answers:
		t.Fatalf("the call answered %v, %v before any Work of it was sent", answer.result, answer.err)
	}
	return nil
}

// requireStoredItem fails the test unless host's inbox holds the unsettled item id, of kind, untaken or taken as taken says.
func requireStoredItem(t *testing.T, st *store.Store, id string, kind fleetv1.WorkKind, taken bool) {
	t.Helper()
	items, err := st.UnsettledWork(t.Context(), paneHost)
	if err != nil {
		t.Fatalf("UnsettledWork: %v", err)
	}
	for _, item := range items {
		if itemID(item) != id {
			continue
		}
		if item.Kind != kind {
			t.Fatalf("item %s is kind %s, want %s", id, item.Kind, kind)
		}
		if item.Taken.IsZero() == taken {
			t.Fatalf("item %s taken = %v, want taken %v", id, item.Taken, taken)
		}
		return
	}
	t.Fatalf("host_inbox holds no unsettled item %s; unsettled = %v", id, unsettledIDs(t, st))
}

// TestFleetWorkDurableKeeperStoresEveryHostKind checks that each kind of host work is stored as a host_inbox row with its store
// id: the Work a Take sends carries that id in decimal, the row holds the kind, and the Result settles the row.
func TestFleetWorkDurableKeeperStoresEveryHostKind(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	keeper := rig.newKeeper()
	ctx, cancelTake := context.WithCancel(t.Context())
	works, takeDone := runTake(ctx, keeper)
	for _, kind := range hostWorkKinds() {
		work := emptyWorkOf(t, kind)
		answers := startCallHost(t.Context(), keeper, work)
		sent := receiveWork(t, works, answers)
		id := sent.GetId()
		if _, err := strconv.ParseInt(id, 10, 64); err != nil {
			t.Fatalf("the Work's id %q is not decimal: %v", id, err)
		}
		if !proto.Equal(sent, withID(emptyWorkOf(t, kind), id)) {
			t.Fatalf("sent %v, want the %s Work under id %s", sent, kind, id)
		}
		requireStoredItem(t, rig.store, id, kind, true)
		result := &fleetv1.Result{
			Id:         id,
			Ok:         true,
			Detail:     "stored",
			ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED,
		}
		reportFrom(t, keeper, reportOf(result))
		if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, result) {
			t.Fatalf("CallHost answered %v, %v, want the Result %v", answer.result, answer.err, result)
		}
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the %s Result = %v, want none", kind, ids)
		}
	}
	endTake(t, cancelTake, takeDone)
}

// TestFleetWorkDurableKeeperRedeliversAfterTakeEnds checks that a host-work item a Take sent, and no Result settled, is sent again
// by the next Take of its host: its caller is not answered when the first Take ends, and the second Take sends the same item.
func TestFleetWorkDurableKeeperRedeliversAfterTakeEnds(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	keeper := rig.newKeeper()
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	firstWorks, firstDone := runTake(firstCtx, keeper)
	answers := startCallHost(t.Context(), keeper, sessionsWork())
	first := receiveWork(t, firstWorks, answers)
	endTake(t, cancelFirst, firstDone)

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	t.Cleanup(cancelSecond)
	secondWorks, secondDone := runTake(secondCtx, keeper)
	second := receiveWork(t, secondWorks, answers)
	if !proto.Equal(second, first) {
		t.Fatalf("the second Take sent %v, want the item the first Take sent, %v", second, first)
	}
	result := &fleetv1.Result{Id: first.GetId(), Ok: true, Detail: "two sessions"}
	reportFrom(t, keeper, reportOf(result))
	if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, result) {
		t.Fatalf("CallHost answered %v, %v, want the Result %v", answer.result, answer.err, result)
	}
	endTake(t, cancelSecond, secondDone)
}

// TestFleetWorkDurableKeeperRedeliversAfterTakeReplaced checks that a host-work item a Take sent, and no Result settled, is sent
// again by a later Take that replaces the first while it is open, and that the replaced Take ends without sending it again.
func TestFleetWorkDurableKeeperRedeliversAfterTakeReplaced(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	keeper := rig.newKeeper()
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	t.Cleanup(cancelFirst)
	firstWorks, firstDone := runTake(firstCtx, keeper)
	answers := startCallHost(t.Context(), keeper, sessionsWork())
	first := receiveWork(t, firstWorks, answers)

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	t.Cleanup(cancelSecond)
	secondWorks, secondDone := runTake(secondCtx, keeper)
	if err := <-firstDone; err != nil {
		t.Fatalf("the replaced Take returned %v, want nil", err)
	}
	second := receiveWork(t, secondWorks, answers)
	if !proto.Equal(second, first) {
		t.Fatalf("the replacing Take sent %v, want the item the replaced Take sent, %v", second, first)
	}
	reportFrom(t, keeper, reportOf(&fleetv1.Result{Id: first.GetId(), Ok: true}))
	if answer := <-answers; answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	endTake(t, cancelSecond, secondDone)
}

// TestFleetWorkDurableKeeperNoTimeoutWithdrawal checks that host work waits with no timeout of its own: the clock is advanced past
// CallTimeout while the item is sent and unanswered, and the item stays unsettled, so the next Take sends it again. The Keeper
// asks for no timer for host work at all, and the CallHost ends with the Result the host gives, not with a timeout.
func TestFleetWorkDurableKeeperNoTimeoutWithdrawal(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	keeper := rig.newKeeper()
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	firstWorks, firstDone := runTake(firstCtx, keeper)
	answers := startCallHost(t.Context(), keeper, followWork("s"))
	first := receiveWork(t, firstWorks, answers)

	rig.clock.advance(fleetctl.CallTimeout + time.Hour)
	requireStoredItem(t, rig.store, first.GetId(), fleetv1.WorkKind_WORK_KIND_FOLLOW, true)
	endTake(t, cancelFirst, firstDone)

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	t.Cleanup(cancelSecond)
	secondWorks, secondDone := runTake(secondCtx, keeper)
	second := receiveWork(t, secondWorks, answers)
	if !proto.Equal(second, first) {
		t.Fatalf("the second Take sent %v, want the item the first Take sent, %v", second, first)
	}
	failed := &fleetv1.Result{
		Id:         first.GetId(),
		Ok:         false,
		Detail:     "no holder",
		ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED,
	}
	reportFrom(t, keeper, reportOf(failed))
	if answer := <-answers; answer.err != nil || !proto.Equal(answer.result, failed) {
		t.Fatalf("CallHost answered %v, %v, want the failed Result %v, not a timeout",
			answer.result, answer.err, failed)
	}
	if asked := rig.clock.timersAsked(); asked != 0 {
		t.Fatalf("the Keeper asked for %d timers for host work, want none", asked)
	}
	endTake(t, cancelSecond, secondDone)
}

// TestFleetWorkDurableKeeperQueuesWithNoTake checks that CallHost queues an item while its host holds no open Take: the item is
// stored untaken, the call waits rather than being refused, and the first Take that opens sends the item.
func TestFleetWorkDurableKeeperQueuesWithNoTake(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	keeper := rig.newKeeper()
	answers := startCallHost(t.Context(), keeper, sessionsWork())
	// The clock is read under the Keeper's lock as the item is queued, before it is stored, so Ready, which takes that lock, returns
	// once the item is stored, and it reports that no Take is open.
	<-rig.clock.queued
	if ready, _ := keeper.Ready(paneHost); ready {
		t.Fatal("Ready = true with no open Take, want false")
	}
	ids := unsettledIDs(t, rig.store)
	if len(ids) != 1 {
		t.Fatalf("unsettled while no Take is open = %v, want the one queued item", ids)
	}
	requireStoredItem(t, rig.store, ids[0], fleetv1.WorkKind_WORK_KIND_SESSIONS, false)

	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, takeDone := runTake(takeCtx, keeper)
	sent := receiveWork(t, works, answers)
	if sent.GetId() != ids[0] {
		t.Fatalf("the first Take sent %s, want the queued item %s", sent.GetId(), ids[0])
	}
	reportFrom(t, keeper, reportOf(&fleetv1.Result{Id: ids[0], Ok: true}))
	if answer := <-answers; answer.err != nil {
		t.Fatalf("CallHost: %v", answer.err)
	}
	endTake(t, cancelTake, takeDone)
}

// TestFleetWorkDurableKeeperSurvivesRestart checks that an item a controller queued survives its restart: a new Keeper over the
// same store sends the unsettled item on its next Take, and the Result then settles it. The owner the item was queued under
// gets the Result, since the new Keeper has no caller that waits for it.
func TestFleetWorkDurableKeeperSurvivesRestart(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	owner := fleetctl.Owner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	oldKeeper := rig.newKeeper()
	oldCtx, cancelOld := context.WithCancel(t.Context())
	oldWorks, oldDone := runTake(oldCtx, oldKeeper)
	callCtx, cancelCall := context.WithCancel(fleetctl.WithOwner(t.Context(), owner))
	t.Cleanup(cancelCall)
	oldAnswers := startCallHost(callCtx, oldKeeper, sessionsWork())
	sent := receiveWork(t, oldWorks, oldAnswers)
	endTake(t, cancelOld, oldDone)

	// The old Keeper is gone with its waiter. The new Keeper has none, so the item is sent to no caller and answered to the owner.
	newKeeper := rig.newKeeper()
	newCtx, cancelNew := context.WithCancel(t.Context())
	newWorks, newDone := runTake(newCtx, newKeeper)
	resent := receiveWork(t, newWorks, nil)
	if !proto.Equal(resent, sent) {
		t.Fatalf("the new Keeper's Take sent %v, want the unsettled item %v", resent, sent)
	}
	result := &fleetv1.Result{Id: sent.GetId(), Ok: true, Detail: "two sessions"}
	reportFrom(t, newKeeper, reportOf(result))
	if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
		t.Fatalf("unsettled after the Result = %v, want none", ids)
	}
	select {
	case call := <-rig.owned:
		if call.host != paneHost || call.owner != owner || !proto.Equal(call.result, result) ||
			!proto.Equal(call.work, withID(sessionsWork(), sent.GetId())) {
			t.Fatalf("Owned(%s, %+v, %v, %v), want the Result of the owned item",
				call.host, call.owner, call.work, call.result)
		}
	default:
		t.Fatal("Owned was not called for the Result of an owned item with no caller")
	}
	endTake(t, cancelNew, newDone)
}

// TestFleetWorkDurableKeeperCancelOnCallerGone checks that a caller going cancels its host-work item. An item no Take has sent is
// settled canceled and is never sent. An item a Take has sent gets a cancel Work that names it, which is sent, and the item is
// not sent again; the host's Result for the cancel settles the item too.
func TestFleetWorkDurableKeeperCancelOnCallerGone(t *testing.T) {
	t.Parallel()
	t.Run("untaken_settled_canceled_never_sent", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		ctx, cancel := context.WithCancel(t.Context())
		answers := startCallHost(ctx, keeper, sessionsWork())
		<-rig.clock.queued
		if ready, _ := keeper.Ready(paneHost); ready {
			t.Fatal("Ready = true with no open Take, want false")
		}
		ids := unsettledIDs(t, rig.store)
		if len(ids) != 1 {
			t.Fatalf("unsettled before the caller went = %v, want the queued item", ids)
		}
		cancel()
		unavailableOf(t, (<-answers).err)
		if ids := unsettledIDs(t, rig.store); len(ids) != 0 {
			t.Fatalf("unsettled after the caller went = %v, want the item settled", ids)
		}
		stored := storedResult(t, rig.path, ids[0])
		if got := stored.GetResultCode(); got != fleetv1.ResultCode_RESULT_CODE_CANCELED {
			t.Fatalf("the canceled item's result_code = %v, want RESULT_CODE_CANCELED", got)
		}

		// The Take sends the fence and nothing else, so the canceled item is never sent.
		takeCtx, cancelTake := context.WithCancel(t.Context())
		works, done := runTake(takeCtx, keeper)
		fence := queueUpdate(t, keeper, paneHost, "1111")
		if got := <-works; got.GetId() != fence {
			t.Fatalf("the first Work = %s, want the fence %s: the canceled item was sent", got.GetId(), fence)
		}
		endTake(t, cancelTake, done)
	})
	t.Run("taken_gets_cancel_not_resent", func(t *testing.T) {
		t.Parallel()
		rig := newDurableRig(t)
		keeper := rig.newKeeper()
		takeCtx, cancelTake := context.WithCancel(t.Context())
		works, done := runTake(takeCtx, keeper)
		ctx, cancel := context.WithCancel(t.Context())
		answers := startCallHost(ctx, keeper, sessionsWork())
		item := receiveWork(t, works, answers)

		cancel()
		unavailableOf(t, (<-answers).err)
		cancelWork := <-works
		if cancelWork.GetCancel() == nil || cancelWork.GetCancel().GetWork() != item.GetId() {
			t.Fatalf("the Take sent %v after the caller went, want a cancel of item %s", cancelWork, item.GetId())
		}

		// The Take that sent the item and the cancel ends while the cancel is still unsettled.
		endTake(t, cancelTake, done)

		// A new Keeper over the same store opens a new Take with the cancel unsettled. The item the cancel names is held back for
		// the cancel, so the first Work is the cancel again, and not the item, which sorts before it and has no waiter to withdraw it.
		restarted := rig.newKeeper()
		newCtx, cancelNew := context.WithCancel(t.Context())
		newWorks, newDone := runTake(newCtx, restarted)
		if got := <-newWorks; !proto.Equal(got, cancelWork) {
			t.Fatalf(
				"the new Take sent %v first, want the unsettled cancel %v: the item it names was sent again",
				got,
				cancelWork,
			)
		}

		// A fence queued now is sent after the cancel, and the canceled item is still never sent.
		fence := queueUpdate(t, restarted, paneHost, "1111")
		if got := <-newWorks; got.GetId() != fence {
			t.Fatalf(
				"the Work after the cancel = %s, want the fence %s: the canceled item was sent again",
				got.GetId(),
				fence,
			)
		}

		// The host answers the cancel, and that settles the item it names too, so only the fence is left unsettled.
		reportFrom(t, restarted, reportOf(&fleetv1.Result{Id: cancelWork.GetId(), Ok: true}))
		if ids := unsettledIDs(t, rig.store); !slices.Equal(ids, []string{fence}) {
			t.Fatalf("unsettled after the cancel's Result = %v, want only the fence %s", ids, fence)
		}
		endTake(t, cancelNew, newDone)
	})
}

// TestFleetWorkDurableKeeperHoldsNoDeliveryState checks that the Keeper holds no delivery state of host work in memory: no
// sequence, queue or wait list of host work is in fleetctl's sources, since the store is what holds each item.
func TestFleetWorkDurableKeeperHoldsNoDeliveryState(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the fleetctl sources: %v", err)
	}
	banned := []string{"hostSeq", "hostQueue", "hostWaits", "hostPrefix", "hostIDForm", "nextHostWork", "sendHostWork"}
	var scanned int
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		scanned++
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for _, word := range banned {
			if strings.Contains(string(src), word) {
				t.Errorf("%s holds %s, which is host-work delivery state the store should hold instead", name, word)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("found no fleetctl source to scan")
	}
}

// TestFleetWorkDurableStartCancelsRemovedKinds checks that a start cancels each unsettled item of a kind this build no longer
// knows, which an older build queued, whether or not a drive owns it: each is settled canceled on the controller, and the next
// Take sends neither, so no node is handed an item it cannot carry out.
func TestFleetWorkDurableStartCancelsRemovedKinds(t *testing.T) {
	t.Parallel()
	rig := newDurableRig(t)
	owner := fleetctl.Owner{Epic: "orrery-0668c87/fleet-durable-messages", Seq: 7}
	// Kind 14 was the attach kind, which the fleet proto no longer names, so the store holds it as a number this build does not know.
	removed := fleetv1.WorkKind(14)
	unowned, err := rig.store.QueueWork(t.Context(), paneHost, removed, store.WorkOwner{}, []byte{}, inboxNow())
	if err != nil {
		t.Fatalf("QueueWork of an unowned removed kind: %v", err)
	}
	owned, err := rig.store.QueueWork(
		t.Context(), paneHost, removed, store.WorkOwner{Epic: owner.Epic, Seq: owner.Seq}, []byte{}, inboxNow(),
	)
	if err != nil {
		t.Fatalf("QueueWork of an owned removed kind: %v", err)
	}
	ids := []string{strconv.FormatInt(unowned, 10), strconv.FormatInt(owned, 10)}

	keeper := rig.newKeeper()
	if err := keeper.CancelOrphans(t.Context()); err != nil {
		t.Fatalf("CancelOrphans: %v", err)
	}
	for _, id := range ids {
		if got := storedResult(t, rig.path, id).GetResultCode(); got != fleetv1.ResultCode_RESULT_CODE_CANCELED {
			t.Fatalf("removed kind item %s result_code = %v, want RESULT_CODE_CANCELED", id, got)
		}
	}
	if left := unsettledIDs(t, rig.store); len(left) != 0 {
		t.Fatalf("unsettled after the start = %v, want the removed kind items settled", left)
	}

	// The first Work the Take sends is the fence, so no removed kind item is handed to the host.
	takeCtx, cancelTake := context.WithCancel(t.Context())
	works, done := runTake(takeCtx, keeper)
	fence := queueUpdate(t, keeper, paneHost, "1111")
	if got := <-works; got.GetId() != fence {
		t.Fatalf("the first Work = %s, want the fence %s: a removed kind item was sent", got.GetId(), fence)
	}
	endTake(t, cancelTake, done)
}
