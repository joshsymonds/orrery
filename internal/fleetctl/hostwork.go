package fleetctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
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
// CallHost or Link, from launch on.
func hostKind(kind string) bool {
	switch kind {
	case "launch", "attach", "stop", "kill", "clear", "stop_orphan", "gone", "sessions", "end", "git", "command",
		"file", "gate_launch", "gate_attach", "gate_stop", "gate_clear", "exit_record", "kill_leftovers",
		"process_alive", "holder_alive", "wake_pane", "decline_pane", "follow", "write", "cursor":
		return true
	}
	return false
}

// linkKind reports whether kind is the kind of a host-work Work that needs the connection the host dials for it.
func linkKind(kind string) bool {
	switch kind {
	case "attach", "gate_attach", "gone":
		return true
	}
	return false
}

// CallHost stores work in host's inbox as a host-work item, and answers with the Result the host gives it. The item waits for
// the host however long that takes: each Take of host sends every unsettled item of its inbox, so a Take that ends, or is
// replaced, leaves the item to the next Take, and it is answered by the first Result that settles it. CallHost queues whether or
// not host holds an open Take, and whether or not it is behind, and it has no timeout of its own. The item's owner is the one
// OwnerOf gives ctx, which Config.Owned receives the Result of when no caller waits for it.
//
// When ctx ends first, the item is cancelled. An item no Take has sent is settled on the controller with a Result of code
// canceled, and is never sent. An item a Take has sent gets a cancel Work that names it, which the host carries out, and the
// item is not sent again: the cancel's Result settles the item too. CallHost then fails with an *UnavailableError that names
// host and when it was last heard.
//
// A write Work is the exception. It is stored as an item of the follow its Write names, so that the controller knows which
// session's writes the host has applied, and when ctx ends first it is not cancelled: the item stays unsettled for a Take to send
// again, and the host answers a write it has applied as a duplicate, so the child reads the write once. CallHost then fails with
// ctx's error.
func (k *Keeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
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
	id, waiting, err := k.queueHost(ctx, host, kind, body, false)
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
	if _, err = k.cfg.Store.QueueFollowWork(ctx, host, kind, follow, body, k.cfg.Now()); err != nil {
		return fmt.Errorf("queue %s of follow %s for %s: %w", kindName(kind), follow, host, err)
	}
	k.signalTakeLocked(host)
	return nil
}

// AwaitStops waits until each stop of the session named session that host's inbox holds unsettled has its Result, so that a clear of
// the session's holder runs after the stops have run. A stop that no caller waits for gets a waiter here, which the Result that
// settles it finishes. It returns once no stop of the session is unsettled. When ctx ends first, it returns ctx's error and cancels
// nothing: the stops stay stored and unsettled.
func (k *Keeper) AwaitStops(ctx context.Context, host, session string) error {
	waiters, err := k.stopWaiters(ctx, host, session)
	if err != nil {
		return err
	}
	for _, waiting := range waiters {
		select {
		case <-waiting.done:
		case <-ctx.Done():
			return fmt.Errorf("await the stops of session %s on %s: %w", session, host, ctx.Err())
		}
	}
	return nil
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

// Link stores work in host's inbox for a host-work kind that needs a connection: attach, gate_attach or gone. It queues the item
// as CallHost does, and it registers a pending link for the item's id, which the host dials at protocol.LinkPath followed by that
// id. It returns the connection once the host's upgrade arrives together with the item's ok Result, and it waits for both with no
// timeout. It returns an error carrying the Result's code and detail when a failed Result arrives first, and an *UnavailableError
// when ctx ends first, in which case the item is cancelled as CallHost cancels it.
func (k *Keeper) Link(ctx context.Context, host string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return nil, nil, fmt.Errorf("link on %s: %w", host, err)
	}
	if !linkKind(kindName(kind)) {
		return nil, nil, fmt.Errorf("link on %s: %s is not a link", host, kindName(kind))
	}
	id, waiting, err := k.queueHost(ctx, host, kind, body, true)
	if err != nil {
		return nil, nil, err
	}
	result, err := k.awaitResult(ctx, host, id, waiting)
	if err != nil {
		return nil, nil, errors.Join(err, closeLink(k.endLink(id, waiting)))
	}
	if !result.GetOk() {
		failure := fmt.Errorf("link on %s: work %s failed with result code %s: %s",
			host, result.GetId(), result.GetResultCode(), result.GetDetail())
		return nil, result, errors.Join(failure, closeLink(k.endLink(id, waiting)))
	}
	select {
	case <-waiting.dialed:
	case <-ctx.Done():
		unavailable := k.unavailable(context.WithoutCancel(ctx), host)
		return nil, nil, errors.Join(unavailable, closeLink(k.endLink(id, waiting)))
	}
	return k.endLink(id, waiting), result, nil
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
	waiting := newWaiter(host)
	k.waiters[id] = waiting
	k.signalTakeLocked(host)
	return id, waiting, nil
}

// queueHost stores work of kind in host's inbox, owned by the Owner that ctx carries, and registers waiting as the waiter of the
// new item under its store id. Both happen under k.mu, so a Take that sends the item finds its waiter in place. A link also gets
// the channel that its dial closes.
func (k *Keeper) queueHost(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
	link bool,
) (int64, *waiter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	owner, _ := OwnerOf(ctx)
	id, err := k.cfg.Store.QueueWork(
		ctx, host, kind, store.WorkOwner{Epic: owner.Epic, Seq: owner.Seq}, body, k.cfg.Now(),
	)
	if err != nil {
		return 0, nil, fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	waiting := newWaiter(host)
	if link {
		waiting.link = true
		waiting.dialed = make(chan struct{})
	}
	k.waiters[id] = waiting
	k.signalTakeLocked(host)
	return id, waiting, nil
}

// awaitResult waits until the host answers item id, which waiting waits on, and returns its Result. When ctx ends first, the item
// is cancelled, as cancelHost cancels it, and awaitResult returns an *UnavailableError unless a Result settled the item in the
// meantime, which it then returns.
func (k *Keeper) awaitResult(ctx context.Context, host string, id int64, waiting *waiter) (*fleetv1.Result, error) {
	select {
	case <-waiting.done:
		return waiting.result, nil
	case <-ctx.Done():
	}
	bg := context.WithoutCancel(ctx)
	result, orphans := k.cancelHost(bg, host, id, waiting)
	if err := k.notify(host, orphans); err != nil {
		k.cfg.Logger.ErrorContext(bg, "fleetctl: notify a canceled item", "host", host, "id", id, "error", err)
	}
	if result != nil {
		return result, nil
	}
	return nil, k.unavailable(bg, host)
}

// cancelHost ends the wait of waiting on item id, whose caller's ctx has ended. A Result that settled the item first is returned,
// and nothing is cancelled. Otherwise the waiter is forgotten, so a dial for the item is refused, and the item is cancelled: when
// no Take has sent it, it is settled canceled here, and it is returned as an orphan for Config.Owned; when a Take has sent it, a
// cancel Work that names it is queued on host's inbox.
func (k *Keeper) cancelHost(ctx context.Context, host string, id int64, waiting *waiter) (*fleetv1.Result, []orphan) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if waiting.result != nil {
		return waiting.result, nil
	}
	if k.waiters[id] == waiting {
		delete(k.waiters, id)
	}
	items, err := k.cfg.Store.UnsettledWork(ctx, host)
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: cancel work", "host", host, "id", id, "error", err)
		return nil, nil
	}
	item, found := itemOf(items, id)
	if !found {
		return nil, nil
	}
	if item.Taken.IsZero() {
		return nil, k.settleCanceledLocked(ctx, host, item)
	}
	k.queueCancelLocked(ctx, host, id)
	return nil, nil
}

// settleCanceledLocked settles item, which no Take has sent, with a canceled Result, and returns it as an orphan. The caller
// holds k.mu.
func (k *Keeper) settleCanceledLocked(ctx context.Context, host string, item store.InboxItem) []orphan {
	result := canceledResult(item.ID)
	body, err := proto.Marshal(result)
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: marshal a canceled result", "host", host, "id", item.ID, "error", err)
		return nil
	}
	settled, err := k.cfg.Store.SettleWork(ctx, host, item.ID, body, k.cfg.Now())
	if err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: settle a canceled item", "host", host, "id", item.ID, "error", err)
		return nil
	}
	if !settled {
		return nil
	}
	if k.finishFeedLocked(host, item.ID, result) {
		return nil
	}
	return []orphan{{item: item, result: result}}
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
	if _, err = k.cfg.Store.QueueWork(ctx, host, kindCancel, store.WorkOwner{}, body, k.cfg.Now()); err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: queue a cancel", "host", host, "id", id, "error", err)
		return
	}
	k.signalTakeLocked(host)
}

// endLink forgets the link waiter of item id, so no dial reaches it any longer, and returns the connection host dialed for it,
// or nil when none arrived.
func (k *Keeper) endLink(id int64, waiting *waiter) net.Conn {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.waiters[id] == waiting {
		delete(k.waiters, id)
	}
	return waiting.conn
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

// LinkHandler returns the relay-side handler of LinkPath. A request for LinkPath followed by the id of a pending link, from
// the host its Orrery-Host header names, is answered 101 Switching Protocols with the LinkUpgrade token, and its connection,
// with any bytes already buffered, is handed to the Link that waits for it. Any other request is answered 404 and hijacks
// nothing.
func (k *Keeper) LinkHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		host := req.Header.Get(protocol.HeaderHost)
		id, found := strings.CutPrefix(req.URL.Path, protocol.LinkPath)
		if !found || !k.linkPending(host, id) {
			http.NotFound(w, req)
			return
		}
		conn, brw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			http.Error(w, "fleetctl: hijack the link: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if err = writeUpgrade(brw); err != nil {
			k.closeUpgraded(req.Context(), host, id, conn)
			return
		}
		if !k.deliverLink(host, id, &bufferedConn{Conn: conn, reader: brw.Reader}) {
			k.closeUpgraded(req.Context(), host, id, conn)
		}
	})
}

// linkPending reports whether a Link of host waits for the connection with id.
func (k *Keeper) linkPending(host, id string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.linkPendingLocked(host, id) != nil
}

// linkPendingLocked returns the Link of host that waits for the connection with id, which has not been dialed and whose
// Result, if it has one, is ok. It returns nil when there is none. The caller holds k.mu.
func (k *Keeper) linkPendingLocked(host, id string) *waiter {
	item, ok := workID(id)
	if !ok {
		return nil
	}
	waiting := k.waiters[item]
	if waiting == nil || waiting.host != host || !waiting.link || waiting.conn != nil {
		return nil
	}
	if waiting.result != nil && !waiting.result.GetOk() {
		return nil
	}
	return waiting
}

// deliverLink hands conn, the connection that host dialed for the link id, to the Link that waits for it, and closes the channel
// that the Link waits on for it. It reports false, and hands nothing, when no Link of host still waits for id.
func (k *Keeper) deliverLink(host, id string, conn net.Conn) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.linkPendingLocked(host, id)
	if waiting == nil {
		return false
	}
	waiting.conn = conn
	close(waiting.dialed)
	return true
}

// closeUpgraded closes conn, which the link id of host upgraded but which no Link takes, and logs a failure to close it.
func (k *Keeper) closeUpgraded(ctx context.Context, host, id string, conn net.Conn) {
	if err := closeLink(conn); err != nil {
		k.cfg.Logger.WarnContext(ctx, "fleetctl: close a link", "host", host, "id", id, "error", err)
	}
}

// writeUpgrade writes the 101 Switching Protocols response that accepts a link on brw, and flushes it.
func writeUpgrade(brw *bufio.ReadWriter) error {
	if _, err := fmt.Fprintf(brw,
		"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", protocol.LinkUpgrade,
	); err != nil {
		return fmt.Errorf("write the upgrade: %w", err)
	}
	if err := brw.Flush(); err != nil {
		return fmt.Errorf("flush the upgrade: %w", err)
	}
	return nil
}

// closeLink closes conn when it is not nil, and returns the error that closing it failed with.
func closeLink(conn net.Conn) error {
	if conn == nil {
		return nil
	}
	if err := conn.Close(); err != nil {
		return fmt.Errorf("close the link: %w", err)
	}
	return nil
}

// bufferedConn is a hijacked connection whose reads come first from reader, which holds the bytes that were buffered when the
// connection was hijacked.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

// Read reads the bytes that were buffered when the connection was hijacked, then the connection. io.EOF is returned as it is,
// since readers such as io.Copy compare it with ==.
func (c *bufferedConn) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("read the link: %w", err)
	}
	return n, nil
}
