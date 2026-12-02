package fleetctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Compile-time check that the Keeper is the fleethost.Keeper that a Host of a remote host works through.
var _ fleethost.Keeper = (*Keeper)(nil)

// hostPrefix begins the id of each host-work item, which the Keeper holds in memory and never stores.
const hostPrefix = "h"

// hostIDForm is the id of the host-work item numbered seq: hostPrefix followed by seq in decimal. The fleet protocol's
// fingerprint reads the Work id form from it, so a change to the form changes the fingerprint that the version pins.
func hostIDForm(seq int64) string {
	return hostPrefix + strconv.FormatInt(seq, 10)
}

// hostWait is the caller waiting on one host-work item of a host. The item is queued on the open Take of its host, sent by
// that Take once, and answered by the Result the host reports for its id. link is set for a Link, which also waits for the
// connection the host dials for the item, conn. wake is signaled, without blocking, when result or conn is set, so the
// caller checks them again. The fields id, host, take, link and work are set when the item is queued, sent is set under the
// Keeper's mu when the Take sends it, and result and conn are set under the Keeper's mu too. The item is removed from the
// Keeper when its caller ends the wait. A withdraw Work that queueWithdrawLocked queues is a hostWait with no caller: nothing
// waits on it, and no Result is expected for it.
type hostWait struct {
	id     string
	host   string
	work   *fleetv1.Work
	take   *take
	link   bool
	sent   bool
	result *fleetv1.Result
	conn   net.Conn
	wake   chan struct{}
}

// signal wakes the caller waiting on w, without blocking, since a signal already pending covers this one. The caller
// holds k.mu.
func (w *hostWait) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// answered reports whether the caller of w has the answer it waits for: the Result of the item, and for a Link, also a
// failed Result, or the connection the host dialed with an ok one. The caller holds k.mu.
func (w *hostWait) answered() bool {
	if w.result == nil {
		return false
	}
	return !w.link || !w.result.GetOk() || w.conn != nil
}

// hostKind reports whether kind is the kind of a host-work Work: one the Keeper holds in memory and runs through CallHost or
// Link, from launch on.
func hostKind(kind string) bool {
	switch kind {
	case "launch", "attach", "stop", "kill", "clear", "stop_orphan", "gone", "sessions", "end", "git", "command",
		"file", "gate_launch", "gate_attach", "gate_stop", "gate_clear", "exit_record", "kill_leftovers",
		"process_alive", "holder_alive", "host_state", "wake_pane", "decline_pane":
		return true
	}
	return false
}

// hostWorkKind returns the kind of work when work is host work. The fleet protocol names each kind of a Work by its oneof
// field, so the kind is the name of the field that work sets, and it is host work when hostKind names it.
func hostWorkKind(work *fleetv1.Work) (string, bool) {
	msg := work.ProtoReflect()
	field := msg.WhichOneof(msg.Descriptor().Oneofs().ByName("kind"))
	if field == nil {
		return "", false
	}
	kind := string(field.Name())
	return kind, hostKind(kind)
}

// linkKind reports whether kind is the kind of a host-work Work that needs the connection the host dials for it.
func linkKind(kind string) bool {
	switch kind {
	case "attach", "gate_attach", "gone":
		return true
	}
	return false
}

// hostWorkID reports whether id is the id of a host-work item.
func hostWorkID(id string) bool {
	return strings.HasPrefix(id, hostPrefix)
}

// hostTimeout returns the channel that ends the wait of an item of kind after CallTimeout. Only a link kind waits within
// CallTimeout, for the connection the host dials for it, so the channel is nil, which never ends, for every other kind: those
// wait until their Result comes, their caller's ctx ends or their Take ends.
func (k *Keeper) hostTimeout(kind string) <-chan time.Time {
	if !linkKind(kind) {
		return nil
	}
	return k.cfg.After(CallTimeout)
}

// CallHost runs one host-work Work on host and answers with the Result the host gives it. The Work is held in the Keeper's
// memory, not stored in host's inbox: it is given an id 'h' followed by a number the Keeper counts, and it is sent on host's
// open Take after the stored items of the inbox that are due. The wait ends when the Result comes, or when the item is
// withdrawn: when ctx ends, when its Take ends or is replaced, or when CallTimeout passes, which bounds only the link kinds
// (attach, gate_attach and gone). A withdrawn item is never redelivered, and CallHost fails with an *UnavailableError that
// names host and when it was last heard. CallHost refuses at once with an *UnavailableError when host holds no open Take,
// and with a *BehindError, which queues nothing, when host is behind. An item that host's open Take already sent is
// withdrawn on the host too: a withdraw Work that names it is sent on that Take, and the host stops the item's run.
func (k *Keeper) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	kind, err := kindOf(work)
	if err != nil {
		return nil, fmt.Errorf("call host %s: %w", host, err)
	}
	if !hostKind(kind) {
		return nil, fmt.Errorf("call host %s: %s is not host work", host, kind)
	}
	waiting, queued, err := k.queueHost(ctx, host, work, false)
	if err != nil {
		return nil, err
	}
	if !queued {
		return nil, k.unavailable(ctx, host)
	}
	k.wakeHost(host)
	if !k.awaitHost(ctx, waiting, k.hostTimeout(kind)) {
		return nil, k.unavailable(context.WithoutCancel(ctx), host)
	}
	return waiting.result, nil
}

// Link queues work in host's inbox for a host-work kind that needs a connection: attach, gate_attach or gone. It queues the
// Work as CallHost does, and it registers a pending link for the Work's id, which the host dials at protocol.LinkPath
// followed by that id. It returns the connection once the host's upgrade arrives together with the Work's ok Result. It
// returns an error carrying the Result's code and detail when a failed Result arrives first, and an *UnavailableError when
// the Work is withdrawn, which includes the host not dialing within CallTimeout. A behind host is refused with a *BehindError,
// as CallHost refuses it.
func (k *Keeper) Link(ctx context.Context, host string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	kind, err := kindOf(work)
	if err != nil {
		return nil, nil, fmt.Errorf("link on %s: %w", host, err)
	}
	if !linkKind(kind) {
		return nil, nil, fmt.Errorf("link on %s: %s is not a link", host, kind)
	}
	waiting, queued, err := k.queueHost(ctx, host, work, true)
	if err != nil {
		return nil, nil, err
	}
	if !queued {
		return nil, nil, k.unavailable(ctx, host)
	}
	k.wakeHost(host)
	answered := k.awaitHost(ctx, waiting, k.hostTimeout(kind))
	k.mu.Lock()
	result, conn := waiting.result, waiting.conn
	k.mu.Unlock()
	if !answered {
		return nil, nil, errors.Join(k.unavailable(context.WithoutCancel(ctx), host), closeLink(conn))
	}
	if !result.GetOk() {
		failure := fmt.Errorf("link on %s: work %s failed with code %q: %s",
			host, result.GetId(), result.GetCode(), result.GetDetail())
		return nil, result, errors.Join(failure, closeLink(conn))
	}
	return conn, result, nil
}

// queueHost queues work on host's open Take as a host-work item, under the next id 'h' followed by a number, and registers
// its waiter. It queues nothing and reports false when host holds no open Take, and it queues nothing and fails with a
// *BehindError when host is behind. The Take is read and the item registered under k.mu, so the Take cannot send the item
// before its waiter is in place.
func (k *Keeper) queueHost(ctx context.Context, host string, work *fleetv1.Work, link bool) (*hostWait, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.checkBehind(ctx, host); err != nil {
		return nil, false, err
	}
	open := k.takes[host]
	if open == nil {
		return nil, false, nil
	}
	k.hostSeq++
	id := hostIDForm(k.hostSeq)
	waiting := &hostWait{
		id:   id,
		host: host,
		work: &fleetv1.Work{Id: id, Kind: work.GetKind()},
		take: open,
		link: link,
		wake: make(chan struct{}, 1),
	}
	k.hostWaits[id] = waiting
	k.hostQueue[host] = append(k.hostQueue[host], waiting)
	return waiting, true, nil
}

// awaitHost waits until the item of waiting is answered, and reports true then, with the item removed from the Keeper. It
// reports false when the item is withdrawn first: when ctx ends, when its Take ends or is replaced, or when timeout passes.
// A withdrawn item is removed too, so no Take sends it, and no Result or dial reaches it. An item that its Take already sent
// is withdrawn on the host too, by a withdraw Work that forgetHostLocked queues on that Take.
func (k *Keeper) awaitHost(ctx context.Context, waiting *hostWait, timeout <-chan time.Time) bool {
	for {
		if k.endHostWait(waiting, false) {
			return true
		}
		select {
		case <-waiting.wake:
		case <-ctx.Done():
			return k.endHostWait(waiting, true)
		case <-waiting.take.replaced:
			return k.endHostWait(waiting, true)
		case <-waiting.take.exited:
			return k.endHostWait(waiting, true)
		case <-timeout:
			return k.endHostWait(waiting, true)
		}
	}
}

// endHostWait reports whether waiting is answered, and removes the item from the Keeper when it is, or when withdraw is set,
// so that a withdrawn item is not sent by a Take and no later Result or dial reaches it.
func (k *Keeper) endHostWait(waiting *hostWait, withdraw bool) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	answered := waiting.answered()
	if answered || withdraw {
		k.forgetHostLocked(waiting, withdraw && !answered)
	}
	return answered
}

// forgetHostLocked removes waiting from the Keeper: from the items that wait for a Result or a dial, and from its host's
// queue, when no Take has sent it yet. When withdrawn is set and a Take has sent waiting, the host still runs it, so it is
// withdrawn on the host too: queueWithdrawLocked queues a withdraw Work for it on that Take, when that Take is still the
// host's open Take. The caller holds k.mu.
func (k *Keeper) forgetHostLocked(waiting *hostWait, withdrawn bool) {
	delete(k.hostWaits, waiting.id)
	k.hostQueue[waiting.host] = slices.DeleteFunc(k.hostQueue[waiting.host], func(queued *hostWait) bool {
		return queued == waiting
	})
	if withdrawn && waiting.sent {
		k.queueWithdrawLocked(waiting)
	}
}

// queueWithdrawLocked queues on the open Take of waiting's host a withdraw Work that names waiting's id, under its own next
// id 'h' followed by a number, and wakes that Take to send it. It queues nothing when the Take that sent waiting is no longer
// the host's open Take, since that Take has ended or been replaced, and the host's stream has ended with it. The withdraw
// Work registers no waiter: nothing waits for the Result the host answers with, and the host sends none for a withdrawn run.
// The caller holds k.mu.
func (k *Keeper) queueWithdrawLocked(waiting *hostWait) {
	if k.takes[waiting.host] != waiting.take {
		return
	}
	k.hostSeq++
	id := hostIDForm(k.hostSeq)
	withdraw := &hostWait{
		id:   id,
		host: waiting.host,
		work: &fleetv1.Work{Id: id, Kind: &fleetv1.Work_Withdraw{Withdraw: &fleetv1.Withdraw{Work: waiting.id}}},
		take: waiting.take,
	}
	k.hostQueue[waiting.host] = append(k.hostQueue[waiting.host], withdraw)
	select {
	case waiting.take.wake <- struct{}{}:
	default:
	}
}

// sendHostWork sends each host-work item queued for host that open's Take sends, in the order they were queued, until none is
// left. It returns the error that send failed with.
func (k *Keeper) sendHostWork(
	ctx context.Context,
	host string,
	open *take,
	send func(*fleetv1.TakeResponse) error,
) error {
	for {
		work, ok := k.nextHostWork(ctx, host, open)
		if !ok {
			return nil
		}
		if err := send(&fleetv1.TakeResponse{Work: work}); err != nil {
			return fmt.Errorf("send work %s to %s: %w", work.GetId(), host, err)
		}
	}
}

// nextHostWork pops the first host-work item queued for host, under k.mu, marks it sent, and returns its Work. An item queued
// on an earlier Take is dropped rather than sent, since its caller withdraws it when that Take is replaced. It reports false
// when none is left, when open has ended, or when open's host is behind, which takes no host work until it reports the
// controller's protocol.
func (k *Keeper) nextHostWork(ctx context.Context, host string, open *take) (*fleetv1.Work, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for len(k.hostQueue[host]) > 0 && !open.ended(ctx) && !open.behind {
		next := k.hostQueue[host][0]
		k.hostQueue[host] = k.hostQueue[host][1:]
		if next.take == open {
			next.sent = true
			return next.work, true
		}
	}
	return nil, false
}

// settleHost hands the Result of a host-work item of host to the caller that waits on the item. A Result that names no item
// of host that a caller waits on, or an item that has its Result already, is logged and dropped.
func (k *Keeper) settleHost(ctx context.Context, host string, result *fleetv1.Result) {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.hostWaits[result.GetId()]
	if waiting == nil || waiting.host != host || waiting.result != nil {
		k.cfg.Logger.InfoContext(ctx, unknownResultMessage, "host", host, "id", result.GetId())
		return
	}
	waiting.result = result
	waiting.signal()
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
func (k *Keeper) linkPendingLocked(host, id string) *hostWait {
	waiting := k.hostWaits[id]
	if waiting == nil || waiting.host != host || !waiting.link || waiting.conn != nil {
		return nil
	}
	if waiting.result != nil && !waiting.result.GetOk() {
		return nil
	}
	return waiting
}

// deliverLink hands conn, the connection that host dialed for the link id, to the Link that waits for it. It reports false,
// and hands nothing, when no Link of host still waits for id.
func (k *Keeper) deliverLink(host, id string, conn net.Conn) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.linkPendingLocked(host, id)
	if waiting == nil {
		return false
	}
	waiting.conn = conn
	waiting.signal()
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
