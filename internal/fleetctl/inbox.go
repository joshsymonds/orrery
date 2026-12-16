package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// kindUpdateOrrery is the kind of the inbox item that asks a host to install a build of orrery.
const kindUpdateOrrery = fleetv1.WorkKind_WORK_KIND_UPDATE_ORRERY

// unknownResultMessage is what the Keeper logs for a Result that settles no unsettled item of its host.
const unknownResultMessage = "result for unknown or settled work"

// take is one open Take of a host. wake is signaled, without blocking, when work is queued for the host or the host's behind
// state changes, and replaced is closed when a later Take of the host replaces this one. exited is closed when the Take
// returns. behind is whether the host's stored heartbeat reports a protocol other than ProtocolVersion, and Keeper.mu guards
// it.
type take struct {
	wake     chan struct{}
	replaced chan struct{}
	exited   chan struct{}
	behind   bool
}

// ended reports whether the Take has ended: its ctx is done, or a later Take of its host has replaced it.
func (t *take) ended(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-t.replaced:
		return true
	default:
		return false
	}
}

// Take streams the unsettled work of host to send, one Work to each message, until ctx ends, a later Take of host replaces it,
// or send fails. Each pass sends every unsettled item of host's inbox, in id order, whether or not an earlier Take sent it: a
// stored item, a host-work item that CallHost or Link stored, and a cancel of a host-work item. A send settles nothing, so an
// item stays unsettled until a Result settles it, and the next Take of host sends it again. A call or a watch is sent by any Take,
// and only the cancel that its asker's leaving queues withdraws it. A taken item that an unsettled cancel names is not sent: only
// the cancel is.
// Then each item queued for the host while the Take is open is sent as it is queued: QueueUpdate, CallHost, Link and the other
// queueing calls wake it.
//
// A host that is behind, whose stored heartbeat reports a protocol other than ProtocolVersion, takes only its unsettled
// update_orrery items, which keep their decimal ids. Its other items stay unsettled, and host work waits, until its heartbeat
// reports ProtocolVersion, which wakes the Take.
func (k *Keeper) Take(ctx context.Context, host string, send func(*fleetv1.TakeResponse) error) error {
	open, ready, err := k.openTake(ctx, host)
	if err != nil {
		return err
	}
	defer k.closeTake(host, open)
	if ready {
		k.callReady(host)
	}
	// handled holds the id of each item this Take has sent, or has settled without a send, so a later pass leaves it alone.
	// The items a behind host may not send, and the taken items an unsettled cancel names, stay out of handled until they are sent
	// or settled.
	handled := make(map[int64]bool)
	for {
		err = k.sendQueued(ctx, host, open, handled, send)
		if err != nil {
			if ctx.Err() != nil {
				// The stream went with ctx, so its reads and sends fail for that reason and not for a fault.
				return nil
			}
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-open.replaced:
			return nil
		case <-open.wake:
		}
	}
}

// openTake makes the open Take of host, and ends the one it replaces. The new Take is registered, with the host's behind
// state as its stored heartbeat reports it, before it reads the inbox, so an item queued after that read wakes it. It
// reports whether the host is ready to take work, which is when it is not behind.
func (k *Keeper) openTake(ctx context.Context, host string) (*take, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, behind, err := k.storedBehind(ctx, host)
	if err != nil {
		return nil, false, err
	}
	open := &take{
		wake:     make(chan struct{}, 1),
		replaced: make(chan struct{}),
		exited:   make(chan struct{}),
		behind:   behind,
	}
	prev := k.takes[host]
	wasReady := prev != nil && !prev.behind
	if prev != nil {
		close(prev.replaced)
	}
	k.takesMu.Lock()
	k.takes[host] = open
	k.takesMu.Unlock()
	if ready := !behind; ready != wasReady {
		k.turnReadyLocked(host)
	}
	return open, !behind, nil
}

// closeTake removes open as the open Take of host, unless a later Take has replaced it, and marks open exited. A host that
// was ready stops being ready when its open Take is removed.
func (k *Keeper) closeTake(host string, open *take) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.takes[host] == open {
		k.takesMu.Lock()
		delete(k.takes, host)
		k.takesMu.Unlock()
		if !open.behind {
			k.turnReadyLocked(host)
		}
	}
	close(open.exited)
}

// Ready reports whether host is ready to take work: it holds an open Take and is not behind. It also returns a channel that
// closes at the next change in that, such as a Take that ends, or a heartbeat that moves a behind host's protocol to match.
func (k *Keeper) Ready(host string) (bool, <-chan struct{}) {
	k.mu.Lock()
	defer k.mu.Unlock()
	open := k.takes[host]
	changed := k.readies[host]
	if changed == nil {
		changed = make(chan struct{})
		k.readies[host] = changed
	}
	return open != nil && !open.behind, changed
}

// turnReadyLocked closes the channel that Ready returned for host, if there is one, and forgets it, so the next Ready starts
// the channel of the next change. The caller holds k.mu.
func (k *Keeper) turnReadyLocked(host string) {
	if changed := k.readies[host]; changed != nil {
		close(changed)
		delete(k.readies, host)
	}
}

// noteProtocol records that host's stored heartbeat now reports protocol. When that moves an open Take of host into or out of
// being behind, the Take is woken to send what the new state allows, and the host's readiness changes. It reports whether the
// host became ready, so the caller calls the OnReady hook once it holds no lock.
func (k *Keeper) noteProtocol(host string, protocol uint32) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	open := k.takes[host]
	behind := protocol != ProtocolVersion
	if open == nil || open.behind == behind {
		return false
	}
	open.behind = behind
	k.turnReadyLocked(host)
	select {
	case open.wake <- struct{}{}:
	default:
	}
	return !behind
}

// wakeHost signals the open Take of host that work was queued for it. A signal already pending covers this one, since
// the Take reads the whole inbox each time it wakes.
func (k *Keeper) wakeHost(host string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.signalTakeLocked(host)
}

// signalTakeLocked signals the open Take of host, without blocking, as wakeHost does. The caller holds k.mu.
func (k *Keeper) signalTakeLocked(host string) {
	if open := k.takes[host]; open != nil {
		select {
		case open.wake <- struct{}{}:
		default:
		}
	}
}

// mayTakeLocked reports whether open may send an item of kind now. An open Take of a behind host sends only update_orrery. The
// caller holds k.mu.
func mayTakeLocked(open *take, kind fleetv1.WorkKind) bool {
	return kind == kindUpdateOrrery || !open.behind
}

// claimQueued claims in one write each unsettled item of host that open may send now and that handled does not hold, and
// returns the items the write left unsettled, in id order. The host's unsettled items are read once, under k.mu, so the decision
// to send an item and a cancel of it, which also reads under k.mu, cannot both settle it: the claim marks each item taken before
// a cancel can see it. An item that an unsettled cancel names waits, as does an item a behind host may not take. An item the
// write leaves out, because a Result settled it in the meantime, counts as handled, and is added to handled without a send.
// It claims nothing once open has ended. A cursor write does not wait for mu, so a cursor that Keeper.Cursor replaces before the
// claim is claimed with its newest body, which the claim reads inside its write and returns for the send; a cursor put after the
// claim finds its predecessor taken, so it is a new item, which the Take wakes for and sends.
func (k *Keeper) claimQueued(
	ctx context.Context,
	host string,
	open *take,
	handled map[int64]bool,
) ([]store.InboxItem, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if open.ended(ctx) {
		return nil, nil
	}
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list work of %s: %w", host, err)
	}
	named, err := cancelTargets(items)
	if err != nil {
		return nil, err
	}
	ids := readyInboxIDs(items, handled, named, open)
	if len(ids) == 0 {
		return nil, nil
	}
	claimed, err := k.cfg.Store.ClaimWork(ctx, host, ids, k.cfg.Now())
	if err != nil {
		return nil, fmt.Errorf("claim work of %s: %w", host, err)
	}
	returned := make(map[int64]bool, len(claimed))
	for _, item := range claimed {
		returned[item.ID] = true
	}
	for _, id := range ids {
		if !returned[id] {
			handled[id] = true
		}
	}
	return claimed, nil
}

// readyInboxIDs admits only the oldest unsettled cursor per follow, including
// on reconnect. Keep its successor untaken so PutCursor can replace it. Count
// already sent items too, even though this Take must not resend them.
func readyInboxIDs(items []store.InboxItem, handled, named map[int64]bool, open *take) []int64 {
	var ids []int64
	pending := make(map[string]bool)
	for _, item := range items {
		if item.Kind == fleetv1.WorkKind_WORK_KIND_CURSOR {
			if pending[item.Follow] {
				continue
			}
			pending[item.Follow] = true
		}
		if !handled[item.ID] && !named[item.ID] && mayTakeLocked(open, item.Kind) {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

// Operational work keeps its order, ahead of progress acknowledgements.
func cursorLast(a, b store.InboxItem) int {
	const cursor = fleetv1.WorkKind_WORK_KIND_CURSOR
	switch {
	case a.Kind == cursor && b.Kind != cursor:
		return 1
	case b.Kind == cursor && a.Kind != cursor:
		return -1
	default:
		return 0
	}
}

// sendQueued claims the unsettled items of host that open may send now, in one write (see claimQueued), and sends them in
// id order within each class, adding each to handled after sending it. If open ends or falls behind, unsent claims stay unsettled for a later
// pass or Take.
func (k *Keeper) sendQueued(
	ctx context.Context,
	host string,
	open *take,
	handled map[int64]bool,
	send func(*fleetv1.TakeResponse) error,
) error {
	claimed, err := k.claimQueued(ctx, host, open, handled)
	if err != nil {
		return err
	}
	slices.SortStableFunc(claimed, cursorLast)
	for _, item := range claimed {
		// A heartbeat can arrive during a send. If the next item must wait, noteProtocol has already woken the Take
		// to reconsider the rest in order, including any updates it can still send.
		k.mu.Lock()
		allowed := mayTakeLocked(open, item.Kind)
		k.mu.Unlock()
		if open.ended(ctx) || !allowed {
			return nil
		}
		if sendErr := sendItem(host, item, send); sendErr != nil {
			return sendErr
		}
		handled[item.ID] = true
	}
	return nil
}

// sendItem sends the Work of item, which a claim marked taken, through send.
func sendItem(host string, item store.InboxItem, send func(*fleetv1.TakeResponse) error) error {
	work, err := workOf(item)
	if err != nil {
		return err
	}
	if sendErr := send(&fleetv1.TakeResponse{Work: work}); sendErr != nil {
		return fmt.Errorf("send work %d to %s: %w", item.ID, host, sendErr)
	}
	return nil
}

// orphan is a Result that settled an item no caller in this process waits on: the item, and the Result that settled it.
// undeliver is set for a send whose Result failed, which Config.Undelivered receives. message is set for the work of a pane
// message, which Config.PaneResult receives.
type orphan struct {
	item      store.InboxItem
	result    *fleetv1.Result
	undeliver bool
	message   bool
}

// notify hands each orphan to Config.Undelivered when it is a failed send, to Config.Owned when its item is owned, and to
// Config.PaneResult when it is a pane message's work. Each is called with no lock held.
func (k *Keeper) notify(host string, orphans []orphan) error {
	var errs []error
	for _, entry := range orphans {
		work, err := workOf(entry.item)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if entry.undeliver && k.cfg.Undelivered != nil {
			k.cfg.Undelivered(host, work, entry.result)
		}
		if owner, owned := ownerOfItem(entry.item); owned && k.cfg.Owned != nil {
			k.cfg.Owned(host, owner, work, entry.result)
		}
		if entry.message && k.cfg.PaneResult != nil {
			k.cfg.PaneResult(host, entry.item.ID, entry.result)
		}
	}
	return errors.Join(errs...)
}

// isMessageWork reports whether item is the work of a pane message that SendMessage queued: a send_text or send_keys that a
// client message names.
func (k *Keeper) isMessageWork(ctx context.Context, item store.InboxItem) (bool, error) {
	if !messageSendKind(item.Kind) {
		return false, nil
	}
	_, isMessage, err := k.cfg.Store.MessageOfWork(ctx, item.ID)
	if err != nil {
		return false, fmt.Errorf("read the message of work %d of %s: %w", item.ID, item.Host, err)
	}
	return isMessage, nil
}

// settle records the Result of one Work of host, which settles the item it names. A Result that names no unsettled item of host
// is logged and changes nothing. A Result that settles an item no caller waits for is passed on as notify describes. The Result
// waits in the queue of Results to settle, and is stored with the others that wait in one write (see settleQueued).
func (k *Keeper) settle(ctx context.Context, host string, result *fleetv1.Result) error {
	id, ok := workID(result.GetId())
	if !ok {
		k.cfg.Logger.InfoContext(ctx, unknownResultMessage, "host", host, "id", result.GetId())
		return nil
	}
	body, err := proto.Marshal(result)
	if err != nil {
		return fmt.Errorf("marshal result %d of %s: %w", id, host, err)
	}
	req := &settleReq{
		host: host, id: id, result: result, body: body, lead: make(chan struct{}), done: make(chan struct{}),
	}
	if settleErr := k.settleQueued(ctx, req); settleErr != nil {
		return settleErr
	}
	return k.notify(host, req.orphans)
}

// settleReq is one Result waiting to be settled: the Result of item id of host, marshaled as body, which arrived at at. lead is
// closed when the write that is running hands the writing of the queue to it, and done is closed once its Result is settled or
// refused. Once done is closed, orphans holds the items the Result settled that no caller waits for, and err is what the write
// failed with, if it did.
type settleReq struct {
	host    string
	id      int64
	result  *fleetv1.Result
	body    []byte
	at      time.Time
	lead    chan struct{}
	done    chan struct{}
	orphans []orphan
	err     error
}

// settleQueued queues req among the Results waiting to be settled, and returns once req is settled or refused. When no write is
// running, the caller writes the queue at once, which holds req and each Result queued by then, in one write (see leadSettles).
// When a write is running, req waits, and the writer hands the writing to the first Result still queued when its write ends, which
// writes everything queued by then. No timer delays a write. req's arrival time is read under settleMu, in the same critical
// section that queues req, so a write never begins with req half queued.
func (k *Keeper) settleQueued(ctx context.Context, req *settleReq) error {
	k.settleMu.Lock()
	req.at = k.cfg.Now()
	k.settleQueue = append(k.settleQueue, req)
	if !k.settling {
		k.settling = true
		k.settleMu.Unlock()
		k.leadSettles(ctx)
	} else {
		k.settleMu.Unlock()
		select {
		case <-req.lead:
			k.leadSettles(ctx)
		case <-req.done:
		}
	}
	// The write that holds req closes done, so this returns at once.
	<-req.done
	return req.err
}

// leadSettles writes every Result queued so far in one write, and then hands the writing to the first Result still queued, or
// stops writing when none is. The writer's own Result is queued before it leads, so it is in the batch it writes.
func (k *Keeper) leadSettles(ctx context.Context) {
	k.settleMu.Lock()
	batch := k.settleQueue
	k.settleQueue = nil
	k.settleMu.Unlock()
	k.writeSettles(ctx, batch)

	k.settleMu.Lock()
	defer k.settleMu.Unlock()
	if len(k.settleQueue) == 0 {
		k.settling = false
		return
	}
	close(k.settleQueue[0].lead)
}

// writeSettles settles the Results of batch in one write under k.mu, and finishes each one (see finishSettleLocked): its
// waiter is finished, its feed is finished, or its item is returned as an orphan for its caller to notify. A write that fails
// fails every Result of the batch. Each Result's caller is woken once the write ends, with its own outcome. The write runs on ctx
// without its cancellation, since it stores the Results of other callers as well.
func (k *Keeper) writeSettles(ctx context.Context, batch []*settleReq) {
	ctx = context.WithoutCancel(ctx)
	settles := make([]store.Settle, 0, len(batch))
	for _, req := range batch {
		settles = append(settles, store.Settle{Host: req.host, ID: req.id, Result: req.body, At: req.at})
	}
	k.mu.Lock()
	settled, err := k.cfg.Store.SettleWorks(ctx, settles)
	if err == nil {
		for i, req := range batch {
			req.orphans, req.err = k.finishSettleLocked(ctx, req, settled[i])
		}
	}
	k.mu.Unlock()
	for _, req := range batch {
		if err != nil {
			req.err = fmt.Errorf("settle work %d of %s: %w", req.id, req.host, err)
		}
		close(req.done)
	}
}

// finishSettleLocked finishes req after its settle, which settled reports. A Result that settled nothing is logged and changes
// nothing. A Result that settled its item hands the Result to the caller that waits on the item, or to the feed of its follow,
// and otherwise returns the item as an orphan. A Result of a cancel also settles the item it names, when that item is still
// unsettled, since the host answers the cancel and not the item. The caller holds k.mu.
func (k *Keeper) finishSettleLocked(ctx context.Context, req *settleReq, settled store.Settled) ([]orphan, error) {
	if !settled.Settled {
		k.cfg.Logger.InfoContext(ctx, unknownResultMessage, "host", req.host, "id", req.id)
		return nil, nil
	}
	if waiting := k.waiters[req.id]; waiting != nil {
		k.finishLocked(req.id, waiting, req.result)
		return nil, nil
	}
	if k.finishFeedLocked(req.host, req.id, req.result) {
		return nil, nil
	}
	item := settled.Item
	if item.Kind == fleetv1.WorkKind_WORK_KIND_CURSOR {
		k.signalTakeLocked(req.host)
	}
	message, err := k.isMessageWork(ctx, item)
	if err != nil {
		return nil, err
	}
	orphans := []orphan{{
		item: item, result: req.result, undeliver: !req.result.GetOk() && sendKind(item.Kind), message: message,
	}}
	if item.Kind == kindCancel {
		target, targetErr := k.cancelTargetLocked(ctx, req.host, item)
		if targetErr != nil {
			return nil, targetErr
		}
		orphans = append(orphans, target...)
	}
	return orphans, nil
}

// cancelTargetLocked settles the item that cancel names with a canceled Result, when that item is unsettled, and returns it as an
// orphan. The item is read by its id. The caller holds k.mu.
func (k *Keeper) cancelTargetLocked(ctx context.Context, host string, cancel store.InboxItem) ([]orphan, error) {
	work, err := workOf(cancel)
	if err != nil {
		return nil, err
	}
	target, ok := workID(work.GetCancel().GetWork())
	if !ok {
		return nil, nil
	}
	item, held, err := k.cfg.Store.WorkItem(ctx, host, target)
	if err != nil {
		return nil, fmt.Errorf("read work %d of %s: %w", target, host, err)
	}
	if !held || !item.Settled.IsZero() {
		return nil, nil
	}
	return k.settleCanceledLocked(ctx, host, item), nil
}

// QueueUpdate queues an UpdateOrrery that installs target on host, running argv on it, in host's inbox. It returns the
// id of the queued item, and queued is false when the host already has an unsettled UpdateOrrery for target, in which
// case it returns that item's id and queues nothing. When it queues the item, it also settles each of supersedes that
// names an unsettled UpdateOrrery of host, in the same write, with a Result that says it was superseded by the new
// item. An id in supersedes that names no such item is left alone.
func (k *Keeper) QueueUpdate(
	ctx context.Context,
	host, target string,
	argv []string,
	supersedes []string,
) (string, bool, error) {
	k.queueMu.Lock()
	defer k.queueMu.Unlock()
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return "", false, fmt.Errorf("list work of %s: %w", host, err)
	}
	unsettledUpdates := make(map[int64]bool)
	for _, item := range items {
		work, workErr := workOf(item)
		if workErr != nil {
			return "", false, workErr
		}
		if update := work.GetUpdateOrrery(); update != nil {
			if update.GetTargetBuild() == target {
				return strconv.FormatInt(item.ID, 10), false, nil
			}
			unsettledUpdates[item.ID] = true
		}
	}
	body, err := proto.Marshal(&fleetv1.Work{Kind: &fleetv1.Work_UpdateOrrery{
		UpdateOrrery: &fleetv1.UpdateOrrery{TargetBuild: target, Argv: argv},
	}})
	if err != nil {
		return "", false, fmt.Errorf("marshal update of %s: %w", host, err)
	}
	superseded := supersededIDs(supersedes, unsettledUpdates)
	id, err := k.cfg.Store.QueueWorkSettling(
		ctx,
		host,
		kindUpdateOrrery,
		store.WorkOwner{},
		body,
		k.cfg.Now(),
		superseded,
		func(queued, old int64) ([]byte, error) {
			return supersededResult(old, queued, target)
		},
	)
	if err != nil {
		return "", false, fmt.Errorf("queue update on %s: %w", host, err)
	}
	k.callQueued(host, id)
	k.wakeHost(host)
	return strconv.FormatInt(id, 10), true, nil
}

// supersededIDs returns the ids that supersedes names and that unsettled holds, in the order given. An id that is not
// decimal, or that names no unsettled item, is left out.
func supersededIDs(supersedes []string, unsettled map[int64]bool) []int64 {
	var ids []int64
	for _, raw := range supersedes {
		id, ok := workID(raw)
		if ok && unsettled[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

// supersededResult returns the marshaled Result that settles item old as superseded by the queued item, an UpdateOrrery
// for target.
func supersededResult(old, queued int64, target string) ([]byte, error) {
	result := &fleetv1.Result{
		Id:     strconv.FormatInt(old, 10),
		Detail: fmt.Sprintf("superseded by inbox item %d, an UpdateOrrery for %s", queued, target),
	}
	body, err := proto.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("marshal superseded result %d: %w", old, err)
	}
	return body, nil
}

// CancelOrphans cancels the unsettled inbox items that the previous controller's callers left. It runs once when the
// controller starts, before its Fleet service takes streams, over every unsettled item of every host. Those are the items no
// drive owns, other than an UpdateOrrery, a send and a cancel, and each item of a kind this build no longer knows, which an
// older build queued and no node can carry out. Other items stay unsettled and are sent on the next Take as they were. An item
// no Take has sent is settled on the controller with a Result of code canceled, and it is never sent. An item a Take has sent
// gets a cancel Work that names it, unless an unsettled cancel already names it, and the cancel's Result settles the item too.
// A Result that arrives later for an item settled here settles nothing and is logged. A failure to read the inbox is returned,
// and a failure to settle or queue one item is logged, so that item stays unsettled for the next start to cancel.
func (k *Keeper) CancelOrphans(ctx context.Context) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	items, err := k.cfg.Store.UnsettledWorkAll(ctx)
	if err != nil {
		return fmt.Errorf("list unsettled work of every host: %w", err)
	}
	named, err := cancelTargets(items)
	if err != nil {
		return err
	}
	for _, item := range items {
		if !cancelsOnStart(item) {
			continue
		}
		if item.Taken.IsZero() {
			// The orphan settleCanceledLocked returns has no one to pass it to: an unowned item has no drive, and an owned item of
			// a kind this build does not know has a drive of the previous build, which no flow waits on at start.
			k.settleCanceledLocked(ctx, item.Host, item)
		} else if !named[item.ID] {
			k.queueCancelLocked(ctx, item.Host, item.ID)
		}
	}
	return nil
}

// cancelsOnStart reports whether a controller that starts cancels item. An item of a kind this build does not know is cancelled
// whatever owns it, since no node can carry it out and a Take would otherwise hand it to one. Any other item must have no drive
// owner, and be neither an UpdateOrrery, a send, a cancel nor a follow's item. A follow, its writes and its cursors are settled by
// their Results or a cancel, and their session's row owns them, so they are left unsettled.
func cancelsOnStart(item store.InboxItem) bool {
	if _, known := fleetv1.WorkKind_name[int32(item.Kind)]; !known {
		return true
	}
	if _, owned := ownerOfItem(item); owned {
		return false
	}
	if followKind(item.Kind) {
		return false
	}
	return item.Kind != kindUpdateOrrery && item.Kind != kindCancel && !sendKind(item.Kind)
}

// cancelTargets returns the ids of the items that the cancels among items name. An id is unique in the inbox, whichever host
// holds the item, so the ids alone name the items.
func cancelTargets(items []store.InboxItem) (map[int64]bool, error) {
	named := make(map[int64]bool)
	for _, item := range items {
		if item.Kind != kindCancel {
			continue
		}
		work, err := workOf(item)
		if err != nil {
			return nil, err
		}
		if target, ok := workID(work.GetCancel().GetWork()); ok {
			named[target] = true
		}
	}
	return named, nil
}

// hostRecordOf returns the HostRecord of state: the heard time, build and protocol of the host's stored heartbeat, and
// its unsettled UpdateOrrery items.
func hostRecordOf(state store.HostState) (*fleetv1.HostRecord, error) {
	record := &fleetv1.HostRecord{Name: state.Host}
	if state.Report != nil {
		heartbeat := &fleetv1.Heartbeat{}
		if err := proto.Unmarshal(state.Report.Heartbeat, heartbeat); err != nil {
			return nil, fmt.Errorf("decode heartbeat of %s: %w", state.Host, err)
		}
		record.Heard = state.Report.Heard.Unix()
		record.Build = heartbeat.GetBuild()
		record.Protocol = heartbeat.GetProtocol()
	}
	for _, item := range state.Unsettled {
		work, err := workOf(item)
		if err != nil {
			return nil, err
		}
		if update := work.GetUpdateOrrery(); update != nil {
			record.Updates = append(record.Updates, &fleetv1.QueuedUpdate{
				Id:          work.GetId(),
				TargetBuild: update.GetTargetBuild(),
			})
		}
	}
	return record, nil
}

// workOf decodes the Work that item stores, with the id item takes in its inbox.
func workOf(item store.InboxItem) (*fleetv1.Work, error) {
	work := &fleetv1.Work{}
	if err := proto.Unmarshal(item.Work, work); err != nil {
		return nil, fmt.Errorf("decode work %d: %w", item.ID, err)
	}
	work.Id = strconv.FormatInt(item.ID, 10)
	return work, nil
}

// itemOf returns the item of id among items, and whether items holds it.
func itemOf(items []store.InboxItem, id int64) (store.InboxItem, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return store.InboxItem{}, false
}

// ownerOfItem returns the Owner that item was queued under, and whether it has one.
func ownerOfItem(item store.InboxItem) (Owner, bool) {
	if item.Owner.Epic == "" {
		return Owner{}, false
	}
	return Owner{Epic: item.Owner.Epic, Seq: item.Owner.Seq}, true
}

// workID parses an id that a Work or a Result names its item by, in decimal. The bool is false when id is not one.
func workID(id string) (int64, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	return n, err == nil
}
