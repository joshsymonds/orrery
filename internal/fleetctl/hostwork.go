package fleetctl

import (
	"context"
	"fmt"
	"strconv"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/fleethost"
	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/startctx"
	"github.com/joshsymonds/vada/internal/store"
)

// Compile-time checks that the Keeper is the fleethost.Keeper that a Host of a remote host works through, and that it keeps the
// writes of each follow (see fleethost.WrittenKeeper).
var (
	_ fleethost.Keeper        = (*Keeper)(nil)
	_ fleethost.WrittenKeeper = (*Keeper)(nil)
	_ fleethost.StoringKeeper = (*Keeper)(nil)
)

// kindCancel is the kind of the inbox item that cancels a host-work item a Take has already sent.
const kindCancel = fleetv1.WorkKind_WORK_KIND_CANCEL

// hostKind reports whether kind is the kind of a host-work Work: one the Keeper stores in host's inbox and waits on through
// CallHost, from launch on.
func hostKind(kind string) bool {
	switch kind {
	case "launch", "stop", "kill", "clear", "stop_orphan", "sessions", "git", "file",
		"wake_pane", "decline_pane", "follow", "write", "cursor", "open_pane", "run_command", "conversation_models":
		return true
	}
	return false
}

// CallHost stores work in host's inbox as a host-work item, and answers with the Result the host gives it. The item waits for
// the host however long that takes: each Take of host sends every unsettled item of its inbox, so a Take that ends, or is
// replaced, leaves the item to the next Take, and it is answered by the first Result that settles it. CallHost queues whether or
// not host holds an open Take, and whether or not it is behind, and it has no timeout of its own.
//
// PinTake restricts a call to a single open stream. In that case only an
// inbox id persists, and losing the stream ends the caller's context.
//
// When ctx ends first, the item is cancelled. An item no Take has sent is settled on the controller with a Result of code
// canceled, and is never sent. An item a Take has sent gets a cancel Work that names it, which the host carries out, and the
// item is not sent again: the cancel's Result settles the item too. CallHost reports the unconfirmed outcome and names
// the host as unavailable only if its report is stale or missing.
//
// A write Work is the exception. It is stored as an item of the follow its Write names, so that the controller knows which
// session's writes the host has applied, and when ctx ends first it is not cancelled: the item stays unsettled for a Take to send
// again, and the host answers a write it has applied as a duplicate, so the child reads the write once. CallHost then fails with
// ctx's error.
//
// Under the start context (see internal/startctx) CallHost waits on no host: it answers at once with a *StartAwaitError that names
// host and the Work's kind, and it stores nothing. It calls Config.StartAwait once for the refusal.
func (k *Keeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if startctx.Starting(ctx) {
		return nil, k.refuseStart(host, workKindName(work))
	}
	kind, body, err := encodeWork(work)
	if err != nil {
		return nil, fmt.Errorf("call host %s: %w", host, err)
	}
	if !hostKind(kindName(kind)) {
		return nil, fmt.Errorf("call host %s: %s is not host work", host, kindName(kind))
	}
	if kind == fleetv1.WorkKind_WORK_KIND_WRITE {
		return k.callWrite(ctx, host, work.GetWrite().GetFollow(), kind, body)
	}
	id, waiting, err := k.queueHost(ctx, host, kind, body)
	if err != nil {
		return nil, err
	}
	return k.awaitResult(ctx, host, id, waiting)
}

// StoreFollowWork stores work, a host-work Work that belongs to the follow named follow, in host's inbox as an item of that follow,
// and returns once the item is stored. Nothing waits for the Result: the item has no waiter, so the Result that settles it reaches
// no caller. Each Take of host sends it until a Result or a cancel settles it. Unlike CallHost, it is not cancelled when ctx ends:
// ctx only bounds the store. A work that is not host work, or that names no follow, is an error.
func (k *Keeper) StoreFollowWork(ctx context.Context, host, follow string, work *fleetv1.Work) error {
	kind, body, err := encodeWork(work)
	if err != nil {
		return fmt.Errorf("store work on %s: %w", host, err)
	}
	if !hostKind(kindName(kind)) {
		return fmt.Errorf("store work on %s: %s is not host work", host, kindName(kind))
	}
	if follow == "" {
		return fmt.Errorf("store work on %s: %s names no follow", host, kindName(kind))
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	id, err := k.cfg.Store.QueueFollowWork(ctx, host, kind, follow, body, k.cfg.Now())
	if err != nil {
		return fmt.Errorf("queue %s of follow %s for %s: %w", kindName(kind), follow, host, err)
	}
	k.callQueued(host, id)
	k.signalTakeLocked(host)
	return nil
}

// AwaitStops waits until each stop of the session named session that host's inbox holds unsettled has its Result, so that a clear of
// the session's holder runs after the stops have run. A stop that no caller waits for gets a waiter here, which the Result that
// settles it finishes. It returns once no stop of the session is unsettled. It also returns, with an error, once host holds no open
// Take while a stop is still awaited: a Result comes only over a Take, so none can come, and the stop stays stored for the next
// Take to send. When ctx ends first, it returns ctx's error and cancels nothing: the stops stay stored and unsettled.
//
// Under the start context (see internal/startctx) AwaitStops answers at once with a *StartAwaitError that names host and the kind
// stop, and it registers no waiter. It calls Config.StartAwait once for the refusal.
func (k *Keeper) AwaitStops(ctx context.Context, host, session string) error {
	if startctx.Starting(ctx) {
		return k.refuseStart(host, kindName(fleetv1.WorkKind_WORK_KIND_STOP))
	}
	waiters, err := k.stopWaiters(ctx, host, session)
	if err != nil {
		return err
	}
	for _, waiting := range waiters {
		if awaitErr := k.awaitStop(ctx, host, session, waiting); awaitErr != nil {
			return awaitErr
		}
	}
	return nil
}

// awaitStop waits until waiting has its Result, and returns an error instead once host holds no open Take, or ctx ends. Ready's
// channel closes at each change of host's Take, so the wait ends at the Take's end, not at a bound of its own.
func (k *Keeper) awaitStop(ctx context.Context, host, session string, waiting *waiter) error {
	for {
		select {
		case <-waiting.done:
			return nil
		default:
		}
		ready, changed := k.Ready(host)
		if !ready {
			return fmt.Errorf(
				"await the stops of session %s on %s: the host holds no take, so no Result comes", session, host,
			)
		}
		select {
		case <-waiting.done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("await the stops of session %s on %s: %w", session, host, ctx.Err())
		case <-changed:
		}
	}
}

// stopWaiters returns the waiter of each stop of session that host's inbox holds unsettled. A stop that has no waiter gets a new one,
// registered under k.mu with the listing of the unsettled work, so that the Result which settles the stop finds it.
func (k *Keeper) stopWaiters(ctx context.Context, host, session string) ([]*waiter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list unsettled work of %s: %w", host, err)
	}
	var waiters []*waiter
	for _, item := range items {
		if item.Kind != fleetv1.WorkKind_WORK_KIND_STOP {
			continue
		}
		work, workErr := workOf(item)
		if workErr != nil {
			return nil, workErr
		}
		if work.GetStop().GetSession() != session {
			continue
		}
		waiting := k.waiters[item.ID]
		if waiting == nil {
			waiting = newWaiter(host)
			k.waiters[item.ID] = waiting
		}
		waiters = append(waiters, waiting)
	}
	return waiters, nil
}

// callWrite stores body, a write Work of the follow named follow, as an item of that follow, and waits for the Result the host gives
// it. A write names no follow, which is an error, since the follow is what its session's writes are read by. A write whose ctx has
// already ended is not stored, so no host carries it out for a caller that was refused. A ctx that ends later leaves the item
// unsettled, and the write's waiter is forgotten, so the Result that settles the item later has no caller.
func (k *Keeper) callWrite(
	ctx context.Context,
	host, follow string,
	kind fleetv1.WorkKind,
	body []byte,
) (*fleetv1.Result, error) {
	if follow == "" {
		return nil, fmt.Errorf("call host %s: write names no follow", host)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("call host %s: write to follow %s: %w", host, follow, err)
	}
	id, waiting, err := k.queueFollowWork(ctx, host, follow, kind, body)
	if err != nil {
		return nil, err
	}
	select {
	case <-waiting.done:
		return waiting.result, nil
	case <-ctx.Done():
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if waiting.result != nil {
		return waiting.result, nil
	}
	if k.waiters[id] == waiting {
		delete(k.waiters, id)
	}
	return nil, fmt.Errorf("write %d to follow %s on %s: %w", id, follow, host, ctx.Err())
}

// queueFollowWork stores body, a Work of kind that belongs to the follow named follow, in host's inbox, and registers the waiter
// of the new item under k.mu, so that a Take which sends the item finds its waiter in place. It returns the new item's id.
func (k *Keeper) queueFollowWork(
	ctx context.Context,
	host, follow string,
	kind fleetv1.WorkKind,
	body []byte,
) (int64, *waiter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	id, err := k.cfg.Store.QueueFollowWork(ctx, host, kind, follow, body, k.cfg.Now())
	if err != nil {
		return 0, nil, fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	k.callQueued(host, id)
	waiting := newWaiter(host)
	k.waiters[id] = waiting
	k.signalTakeLocked(host)
	return id, waiting, nil
}

// queueHost stores work of kind in host's inbox, and registers a new waiter for the new item under its store id. Both
// happen under k.mu, so a Take that sends the item finds its waiter in place.
func (k *Keeper) queueHost(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
) (int64, *waiter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	// Persist the id for settlement and cancellation, but keep the payload
	// of a connection-bound call only with its waiter. There is nothing
	// to replay after the controller or the verified connection goes away.
	pin, pinned := ctx.Value(takeKey{}).(*take)
	stored := body
	if pinned {
		if pin != k.takes[host] || pin.behind || pin.ended(ctx) {
			return 0, nil, fmt.Errorf("connection to %s changed", host)
		}
		stored = []byte{}
	}
	id, err := k.cfg.Store.QueueWork(ctx, host, kind, stored, k.cfg.Now())
	if err != nil {
		return 0, nil, fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	k.callQueued(host, id)
	waiting := newWaiter(host)
	if pinned {
		waiting.stream, waiting.payload = pin, body
	}
	k.waiters[id] = waiting
	k.signalTakeLocked(host)
	return id, waiting, nil
}

// awaitResult waits until the host answers item id, which waiting waits on, and returns its Result. When ctx ends first, the item
// is cancelled, as cancelHost cancels it, and awaitResult reports the missing answer unless a Result settled the item in the
// meantime, which it then returns.
func (k *Keeper) awaitResult(ctx context.Context, host string, id int64, waiting *waiter) (*fleetv1.Result, error) {
	select {
	case <-waiting.done:
		return waiting.result, nil
	case <-ctx.Done():
	}
	bg := context.WithoutCancel(ctx)
	if result := k.cancelHost(bg, host, id, waiting); result != nil {
		return result, nil
	}
	return nil, k.unanswered(bg, host, ctx.Err())
}

// cancelHost ends the wait of waiting on item id, whose caller's ctx has ended. A Result that settled the item first is returned,
// and nothing is cancelled. Otherwise the waiter is forgotten, and the item is cancelled: when no Take has sent it, it is
// settled canceled here; when a Take has sent it, a cancel Work that names it is queued on host's inbox.
func (k *Keeper) cancelHost(ctx context.Context, host string, id int64, waiting *waiter) *fleetv1.Result {
	k.mu.Lock()
	defer k.mu.Unlock()
	if waiting.result != nil {
		return waiting.result
	}
	if k.waiters[id] == waiting {
		delete(k.waiters, id)
	}
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: cancel work", "host", host, "id", id, "error", err)
		return nil
	}
	item, found := itemOf(items, id)
	if !found {
		return nil
	}
	if item.Taken.IsZero() {
		k.settleCanceledLocked(ctx, host, item)
		return nil
	}
	k.queueCancelLocked(ctx, host, id)
	return nil
}

// settleCanceledLocked settles item, which no Take has sent, with a canceled Result. The caller holds k.mu.
func (k *Keeper) settleCanceledLocked(ctx context.Context, host string, item store.InboxItem) {
	result := canceledResult(item.ID)
	body, err := proto.Marshal(result)
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: marshal a canceled result", "host", host, "id", item.ID, "error", err)
		return
	}
	settled, err := k.cfg.Store.SettleWork(ctx, host, item.ID, body, k.cfg.Now())
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: settle a canceled item", "host", host, "id", item.ID, "error", err)
		return
	}
	if settled {
		k.finishFeedLocked(host, item.ID, result)
	}
}

// queueCancelLocked queues on host's inbox a cancel Work that names item id, and wakes host's open Take to send it. The caller
// holds k.mu.
func (k *Keeper) queueCancelLocked(ctx context.Context, host string, id int64) {
	body, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_Cancel{
		Cancel: &fleetv1.Cancel{Work: strconv.FormatInt(id, 10)},
	}})
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: marshal a cancel", "host", host, "id", id, "error", err)
		return
	}
	cancelID, err := k.cfg.Store.QueueWork(ctx, host, kindCancel, body, k.cfg.Now())
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: queue a cancel", "host", host, "id", id, "error", err)
		return
	}
	k.callQueued(host, cancelID)
	k.signalTakeLocked(host)
}

// canceledResult returns the Result that settles item id as canceled: its result_code is canceled, and its detail says the
// caller went.
func canceledResult(id int64) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         strconv.FormatInt(id, 10),
		Detail:     detailCallerWent,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_CANCELED,
	}
}

type takeKey struct{}

// PinTake binds command and file calls to the current stream. A caller that
// has checked a node's identity must repeat that check after any disconnect,
// including replacement without a change in readiness.
func (k *Keeper) PinTake(ctx context.Context, host string) (context.Context, context.CancelFunc, error) {
	k.mu.Lock()
	open := k.takes[host]
	ready := open != nil && !open.behind
	k.mu.Unlock()
	if !ready {
		return nil, nil, fmt.Errorf("no ready connection to %s", host)
	}
	pinned, cancel := context.WithCancel(context.WithValue(ctx, takeKey{}, open))
	go func() {
		select {
		case <-pinned.Done():
		case <-open.done:
		case <-open.exited:
		case <-open.replaced:
		}
		cancel()
	}()
	return pinned, cancel, nil
}
