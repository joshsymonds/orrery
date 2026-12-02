package fleetctl

import (
	"context"
	"fmt"
	"strconv"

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

// Take streams the work queued for host to send, one Work to each message, until ctx ends, a later Take of host replaces
// it, or send fails. It first sends every unsettled item of the host, taken or not, in id order, marking each untaken one
// taken as it is sent. Then it sends each item queued for the host while it is open, as it is queued: QueueUpdate and
// CallHost wake it. Each host-work item that CallHost or Link queued for the host is sent after the stored items that
// are due, once, and is never stored. Items the stream does not settle stay unsettled, so the next Take of the host
// sends them again, except a call or a watch that no caller waits on through this Take, which is withdrawn rather than
// sent.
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
	// handled holds the id of each item this Take has sent, or has withdrawn unsent, so a later pass leaves it alone. A
	// behind host's pass skips the items it may not send, and they stay out of handled until they are sent.
	handled := make(map[int64]bool)
	for {
		err = k.sendQueued(ctx, host, open, handled, send)
		if err == nil {
			err = k.sendHostWork(ctx, host, open, send)
		}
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
	k.takes[host] = open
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
		delete(k.takes, host)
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
	if open := k.takes[host]; open != nil {
		select {
		case open.wake <- struct{}{}:
		default:
		}
	}
}

// sendQueued sends each unsettled item of host's inbox that handled does not hold, in id order, marking each untaken one
// taken as it is sent, and adds each item it sends or withdraws to handled. While open's host is behind, it sends only the
// update_orrery items, and leaves the others unhandled for a later pass. It sends nothing once open has ended. A call or a
// watch that no caller waits on through open is withdrawn, not sent.
func (k *Keeper) sendQueued(
	ctx context.Context,
	host string,
	open *take,
	handled map[int64]bool,
	send func(*fleetv1.TakeResponse) error,
) error {
	items, err := k.unsettled(ctx, host)
	if err != nil {
		return err
	}
	for _, item := range items {
		if handled[item.ID] {
			continue
		}
		if open.ended(ctx) {
			return nil
		}
		if !k.mayTake(open, item.Kind) {
			continue
		}
		if needsCaller(item.Kind) {
			waited, waitErr := k.waitedOn(ctx, host, item.ID, open)
			if waitErr != nil {
				return waitErr
			}
			if !waited {
				handled[item.ID] = true
				continue
			}
		}
		if sendErr := k.sendItem(ctx, host, item, send); sendErr != nil {
			return sendErr
		}
		handled[item.ID] = true
	}
	return nil
}

// sendItem marks item of host taken if no Take has yet, and sends its Work through send.
func (k *Keeper) sendItem(
	ctx context.Context,
	host string,
	item store.InboxItem,
	send func(*fleetv1.TakeResponse) error,
) error {
	work, err := workOf(item)
	if err != nil {
		return err
	}
	if item.Taken.IsZero() {
		if markErr := k.cfg.Store.MarkTaken(ctx, host, item.ID, k.cfg.Now()); markErr != nil {
			return fmt.Errorf("mark work %d of %s taken: %w", item.ID, host, markErr)
		}
	}
	if sendErr := send(&fleetv1.TakeResponse{Work: work}); sendErr != nil {
		return fmt.Errorf("send work %d to %s: %w", item.ID, host, sendErr)
	}
	return nil
}

// settle records the Result of one Work of host, which settles the item it names. A Result that names no unsettled item
// of host is logged and changes nothing. A failed Result of a send that no caller waits for is passed to
// Config.Undelivered.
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
	item, undeliver, err := k.settleResult(ctx, host, id, result, body)
	if err != nil {
		return err
	}
	if undeliver && k.cfg.Undelivered != nil {
		work, workErr := workOf(item)
		if workErr != nil {
			return workErr
		}
		k.cfg.Undelivered(host, work, result)
	}
	return nil
}

// settleResult settles item id of host with result, under k.mu. A caller waiting on the item gets the Result. Otherwise
// the item is the one settled, and undeliver is true when it is a send whose Result failed with no caller to tell: the
// caller then passes the item's Work to Config.Undelivered, once k.mu is released.
func (k *Keeper) settleResult(
	ctx context.Context,
	host string,
	id int64,
	result *fleetv1.Result,
	body []byte,
) (item store.InboxItem, undeliver bool, err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.waiters[id]
	var found bool
	if waiting == nil {
		item, found, err = k.unsettledItem(ctx, host, id)
		if err != nil {
			return store.InboxItem{}, false, err
		}
	}
	settled, err := k.cfg.Store.SettleWork(ctx, host, id, body, k.cfg.Now())
	if err != nil {
		return store.InboxItem{}, false, fmt.Errorf("settle work %d of %s: %w", id, host, err)
	}
	if !settled {
		k.cfg.Logger.InfoContext(ctx, unknownResultMessage, "host", host, "id", id)
		return store.InboxItem{}, false, nil
	}
	if waiting != nil {
		k.finishLocked(id, waiting, result)
		return store.InboxItem{}, false, nil
	}
	return item, found && !result.GetOk() && sendKind(item.Kind), nil
}

// unsettledItem returns the item id of host's inbox, and whether no Result has settled it yet. The caller holds k.mu.
func (k *Keeper) unsettledItem(ctx context.Context, host string, id int64) (store.InboxItem, bool, error) {
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return store.InboxItem{}, false, fmt.Errorf("list work of %s: %w", host, err)
	}
	for _, item := range items {
		if item.ID == id {
			return item, true, nil
		}
	}
	return store.InboxItem{}, false, nil
}

// unsettled returns host's unsettled inbox items in id order, read under k.mu, so that the waiter of an item queued by a
// call, a watch or a send is in place before any Take can read the item.
func (k *Keeper) unsettled(ctx context.Context, host string) ([]store.InboxItem, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("list work of %s: %w", host, err)
	}
	return items, nil
}

// mayTake reports whether open may send an item of kind now. An open Take of a behind host sends only update_orrery. The
// behind state is read under k.mu at each item, so a heartbeat that makes the host behind ends the pass at its next item.
func (k *Keeper) mayTake(open *take, kind fleetv1.WorkKind) bool {
	if kind == kindUpdateOrrery {
		return true
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return !open.behind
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

// workID parses an id that a Work or a Result names its item by, in decimal. The bool is false when id is not one.
func workID(id string) (int64, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	return n, err == nil
}
