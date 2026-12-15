package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
)

// CallTimeout is how long a Send waits for its host to answer, when the host holds a Take. A Send that waits this long
// answers queued, and its Work waits in the host's inbox to land. A Call waits for its host with no timer: it is answered
// when the host answers it, and only its asker's leaving withdraws it.
const CallTimeout = 15 * time.Second

// UnavailableError is the error a host-work wait answers with when its caller's ctx ends before the host answers. Host is the
// host's orrery name, and Heard is when the host was last heard from, or the zero time when it has never been heard.
type UnavailableError struct {
	Host  string
	Heard time.Time
}

// Error names the host and when it was last heard, or says that it has never been heard.
func (e *UnavailableError) Error() string {
	if e.Heard.IsZero() {
		return fmt.Sprintf("host %s is unavailable: it has never been heard", e.Host)
	}
	return fmt.Sprintf("host %s is unavailable: it was last heard at %s", e.Host, e.Heard.Format(time.RFC3339))
}

// Is reports whether target is holderhost.ErrUnreachable. An unavailable host is the unreachable host that a host op of a
// fleethost Host asks again after each retry wait, so the error matches it.
func (e *UnavailableError) Is(target error) bool {
	return target == holderhost.ErrUnreachable
}

// BehindError is the error of a host that is behind: its stored heartbeat reports Protocol, a fleet protocol other than
// ProtocolVersion, the one this controller speaks. A behind host takes only its UpdateOrrery until it updates. The error
// matches holderhost.ErrUnreachable, which a host op asks again after each retry wait.
type BehindError struct {
	Host     string
	Protocol uint32
}

// Error names the host, the protocol it speaks and the one the controller speaks.
func (e *BehindError) Error() string {
	return fmt.Sprintf("host %s is behind: it speaks fleet protocol %d and the controller speaks %d, "+
		"so it takes only its UpdateOrrery until it updates", e.Host, e.Protocol, ProtocolVersion)
}

// Is reports whether target is holderhost.ErrUnreachable.
func (e *BehindError) Is(target error) bool {
	return target == holderhost.ErrUnreachable
}

// ErrNoWatch is the error a PaneDelta answers with when it names no open watch: the watch it belongs to is not one the
// controller has open, so there is no stream to send it to.
var ErrNoWatch = errors.New("no open watch for the pane delta")

// detailCallerWent is the detail of the canceled Result that settles an item whose caller went before it settled.
const detailCallerWent = "the caller went before the item settled"

// waiter is the caller waiting on one item of a host's inbox, keyed by the item's store id. It is registered under Keeper.mu
// when the item is queued, and removed when the item settles: by its Result, which sets result, or by its cancel, which leaves
// result nil. done is closed when a Result settles it.
//
// A watch's waiter also takes the deltas its host reports for the watch. watch is set for it, and Report appends each delta to
// pending under Keeper.mu and signals arrived, without blocking, so Report never waits on the caller, which passes the deltas
// on from its own goroutine.
type waiter struct {
	host    string
	result  *fleetv1.Result
	done    chan struct{}
	watch   bool
	pending []*fleetv1.PaneDelta
	arrived chan struct{}
}

// newWaiter returns the waiter of an item of host that has not settled.
func newWaiter(host string) *waiter {
	return &waiter{host: host, done: make(chan struct{})}
}

// newWatchWaiter returns the waiter of a watch of host, which takes the deltas the host reports for it.
func newWatchWaiter(host string) *waiter {
	waiting := newWaiter(host)
	waiting.watch = true
	waiting.arrived = make(chan struct{}, 1)
	return waiting
}

// Call runs work on host and answers with the Result the host gives it. The item is queued whether or not host holds an
// open Take, and whether or not it is behind. It waits for the host however long that takes: a Take that ends or is
// replaced leaves it unsettled for the next Take to send, and no timer ends the wait. Only the asker's ctx ending withdraws
// it. Then the item is cancelled as host work is, and Call answers with the ctx's error.
//
// Under the start context (see internal/startctx) Call answers at once with a *StartAwaitError that names host and the Work's kind,
// and it queues nothing. It calls Config.StartAwait once for the refusal.
func (k *Keeper) Call(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	if startctx.Starting(ctx) {
		return nil, k.refuseStart(host, workKindName(work))
	}
	// Conversation images are bounded, rooted host reads. Keep their bytes
	// off the persistent pane queue and leave other file operations private.
	file := work.GetFile().GetFile()
	if file.GetOperation() == fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED && file.GetMaxBytes() != 0 {
		return k.CallHost(ctx, host, work)
	}
	kind, body, err := encodeWork(work)
	if err != nil {
		return nil, fmt.Errorf("call on %s: %w", host, err)
	}
	if !callKind(kind) {
		return nil, fmt.Errorf("call on %s: %s is not a call", host, kindName(kind))
	}
	waiting := newWaiter(host)
	id, _, err := k.queuePane(ctx, host, kind, body, waiting)
	if err != nil {
		return nil, err
	}
	return k.awaitCall(ctx, host, id, waiting)
}

// Send queues work in host's inbox and answers with the item's id. The item is queued whether or not host holds an open
// Take, and whether or not it is behind. When host holds an open Take, Send waits up to CallTimeout for the host to answer
// the Work with a Result, which it answers with and leaves queued false. When it holds none, or the host does not answer in
// time, Send answers queued true with no result: the Work waits in the host's inbox to land, and no timer or caller withdraws
// it. If the Work later lands with a failed Result, Config.Undelivered receives it.
func (k *Keeper) Send(
	ctx context.Context,
	host string,
	work *fleetv1.Work,
) (id string, queued bool, result *fleetv1.Result, err error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return "", false, nil, fmt.Errorf("send to %s: %w", host, err)
	}
	if !sendKind(kind) {
		return "", false, nil, fmt.Errorf("send to %s: %s is not a send", host, kindName(kind))
	}
	waiting := newWaiter(host)
	itemID, open, err := k.queuePane(ctx, host, kind, body, waiting)
	if err != nil {
		return "", false, nil, err
	}
	if open {
		timeout := k.cfg.After(CallTimeout)
		select {
		case <-waiting.done:
		case <-ctx.Done():
		case <-timeout:
		}
	}
	result = k.endSendWait(itemID, waiting)
	return strconv.FormatInt(itemID, 10), result == nil, result, nil
}

// SendMessage queues work, a send_text or send_keys Work for host, as the Work of the client message message, which client
// sent. It answers with the id of the item it queued and whether host holds an open Take as it queues. It does not wait for
// host: the Result of the item reaches Config.PaneResult when host reports it, and a failed Result also reaches
// Config.Undelivered. A message whose work is already set queues nothing, and answers with the item that is its work, however
// often it is sent.
func (k *Keeper) SendMessage(
	ctx context.Context,
	message, client, host string,
	work *fleetv1.Work,
) (int64, bool, error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return 0, false, fmt.Errorf("send message %s to %s: %w", message, host, err)
	}
	if !messageSendKind(kind) {
		return 0, false, fmt.Errorf("send message %s to %s: %s is not a pane send", message, host, kindName(kind))
	}
	var send *store.MessageSend
	if kind == fleetv1.WorkKind_WORK_KIND_SEND_TEXT {
		text := work.GetSendText()
		send = &store.MessageSend{Pane: text.GetPane(), Text: text.GetText(), Client: client}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	id, queued, err := k.cfg.Store.QueueMessageWork(ctx, message, host, kind, body, k.cfg.Now(), send)
	if err != nil {
		return 0, false, fmt.Errorf("send message %s to %s: %w", message, host, err)
	}
	if queued {
		k.callQueued(host, id)
		k.signalTakeLocked(host)
	}
	return id, k.takes[host] != nil, nil
}

// OpenTake reports whether host holds an open Take. It takes only the Keeper's lock and does no I/O.
func (k *Keeper) OpenTake(host string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.takes[host] != nil
}

// messageSendKind reports whether kind is the kind of a Work a SendMessage queues: a send_text or a send_keys.
func messageSendKind(kind fleetv1.WorkKind) bool {
	return kind == fleetv1.WorkKind_WORK_KIND_SEND_TEXT || kind == fleetv1.WorkKind_WORK_KIND_SEND_KEYS
}

// WatchFailedError is what Watch answers with when the host settles the watch with a failed Result: the host's stream
// failed, and Result carries the code it failed with and its detail.
type WatchFailedError struct {
	Host   string
	Result *fleetv1.Result
}

// Error names the host and gives the Result's code and detail.
func (e *WatchFailedError) Error() string {
	return fmt.Sprintf("watch on %s failed: %s: %s", e.Host, e.Result.GetResultCode(), e.Result.GetDetail())
}

// Watch streams the deltas of req for a pane on host to send, one delta at a time, in the order the host reported them. The
// watch is queued whether or not host holds an open Take, and whether or not it is behind. It holds the watch open until ctx
// ends, the host's stream ends, or send fails, and answers with send's error when send fails. When the host's stream ends
// with a failed Result, it answers, once the deltas before the Result have passed, with a *WatchFailedError that carries
// the Result. A delta the host reports is buffered for the watch and Report does not wait on send.
func (k *Keeper) Watch(
	ctx context.Context,
	host string,
	req *orreryv1.WatchConversationRequest,
	send func(*orreryv1.WatchConversationResponse) error,
) error {
	kind, body, err := encodeWork(&fleetv1.Work{Kind: &fleetv1.Work_WatchConversation{WatchConversation: req}})
	if err != nil {
		return fmt.Errorf("watch on %s: %w", host, err)
	}
	waiting := newWatchWaiter(host)
	id, _, err := k.queuePane(ctx, host, kind, body, waiting)
	if err != nil {
		return err
	}
	return k.pushDeltas(ctx, host, id, waiting, send)
}

// awaitCall waits until the item id that waiting waits on is settled by its Result, and returns that Result. When ctx ends
// first, the item is cancelled, and the Result that settled it first is returned instead when one did.
func (k *Keeper) awaitCall(ctx context.Context, host string, id int64, waiting *waiter) (*fleetv1.Result, error) {
	select {
	case <-waiting.done:
		return waiting.result, nil
	case <-ctx.Done():
	}
	if result := k.cancelCaller(ctx, host, id, waiting); result != nil {
		return result, nil
	}
	return nil, fmt.Errorf("call on %s: the caller went before the host answered: %w", host, ctx.Err())
}

// pushDeltas passes the deltas of the watch id of host to send, in the order Report buffered them. The watch ends when its
// Result settles it, once the deltas buffered before the Result have passed. It also ends when ctx ends, or when send fails,
// and then the watch is cancelled, as a call is when its caller goes. It returns send's error when send fails, a
// *WatchFailedError when the settling Result failed, and nil otherwise.
func (k *Keeper) pushDeltas(
	ctx context.Context,
	host string,
	id int64,
	waiting *waiter,
	send func(*orreryv1.WatchConversationResponse) error,
) error {
	var run deltaRun
	for {
		ended := false
		select {
		case <-waiting.done:
			ended = true
		case <-ctx.Done():
			k.cancelCaller(ctx, host, id, waiting)
			return nil
		case <-waiting.arrived:
		}
		for _, pushed := range k.takeDeltas(waiting) {
			if !run.take(pushed.GetSeq()) {
				continue
			}
			if err := send(pushed.GetDelta()); err != nil {
				k.cancelCaller(ctx, host, id, waiting)
				return fmt.Errorf("send a delta of watch %d to %s: %w", id, host, err)
			}
		}
		if ended {
			if result := waiting.result; result != nil && !result.GetOk() {
				return &WatchFailedError{Host: host, Result: result}
			}
			return nil
		}
	}
}

// deltaRun tells which deltas of one watch pass to its caller. A host numbers the deltas of each run of a watch from 1, so a
// delta whose seq is at most the last seq passed in the run has passed already and is dropped, and a seq of 1 after a higher
// one starts a new run. A delta whose seq is 0 was not numbered at all, as a host that predates the numbering sends them, so it
// always passes, since dropping it would lose the delta.
type deltaRun struct {
	last uint64
}

// take reports whether the delta of seq passes, and records seq as the run's last one when it does.
func (r *deltaRun) take(seq uint64) bool {
	if seq == 0 {
		return true
	}
	newRun := seq == 1 && r.last > 1
	if !newRun && seq <= r.last {
		return false
	}
	r.last = seq
	return true
}

// takeDeltas returns the deltas buffered for the watch waiting waits on, in the order Report buffered them, and empties the
// buffer.
func (k *Keeper) takeDeltas(waiting *waiter) []*fleetv1.PaneDelta {
	k.mu.Lock()
	defer k.mu.Unlock()
	deltas := waiting.pending
	waiting.pending = nil
	return deltas
}

// bufferDelta appends delta to the deltas buffered for the open watch id of host, and signals its caller, without waiting for
// the caller. It reports false, and buffers nothing, when host has no open watch with that id.
func (k *Keeper) bufferDelta(host string, id int64, delta *fleetv1.PaneDelta) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.waiters[id]
	if waiting == nil || waiting.host != host || !waiting.watch {
		return false
	}
	waiting.pending = append(waiting.pending, delta)
	select {
	case waiting.arrived <- struct{}{}:
	default:
	}
	return true
}

// endSendWait ends the wait of waiting on item id, and returns the Result that settled the item. It returns nil when no
// Result has, and then the item is left queued with no caller, so a failed Result of it goes to Config.Undelivered.
func (k *Keeper) endSendWait(id int64, waiting *waiter) *fleetv1.Result {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.waiters[id] == waiting {
		delete(k.waiters, id)
		return nil
	}
	return waiting.result
}

// queuePane queues body of kind in host's inbox and registers waiting as the waiter of the item, under k.mu, so a Take that
// sends the item finds its waiter in place. The item waits for a Take that may send it: a host with no Take, or one that is
// behind, holds it until one may. It reports whether host holds an open Take, and signals that Take.
func (k *Keeper) queuePane(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
	waiting *waiter,
) (int64, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	id, err := k.cfg.Store.QueueWork(ctx, host, kind, store.WorkOwner{}, body, k.cfg.Now())
	if err != nil {
		return 0, false, fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	k.callQueued(host, id)
	k.waiters[id] = waiting
	k.signalTakeLocked(host)
	return id, k.takes[host] != nil, nil
}

// finishLocked ends the wait of waiting on item id with the Result that settles it. It does nothing when waiting no longer
// waits on id. The caller holds k.mu.
func (k *Keeper) finishLocked(id int64, waiting *waiter, result *fleetv1.Result) {
	if k.waiters[id] != waiting {
		return
	}
	delete(k.waiters, id)
	waiting.result = result
	close(waiting.done)
}

// cancelCaller cancels item id of host, whose caller stopped waiting for it, as cancelHost cancels host work. It returns the
// Result that settled the item first, or nil when none did. An item the cancel settles is passed on as notify passes an
// orphan, and a failure to pass it on is logged.
func (k *Keeper) cancelCaller(ctx context.Context, host string, id int64, waiting *waiter) *fleetv1.Result {
	bg := context.WithoutCancel(ctx)
	result, orphans := k.cancelHost(bg, host, id, waiting)
	if err := k.notify(host, orphans); err != nil {
		k.cfg.Logger.ErrorContext(bg, "fleetctl: notify a canceled item", "host", host, "id", id, "error", err)
	}
	return result
}

// unanswered distinguishes a caller ending its wait from a stale host report.
func (k *Keeper) unanswered(ctx context.Context, host string, cause error) error {
	report, reported, err := k.cfg.Store.HostReport(ctx, host)
	if err != nil {
		return fmt.Errorf("read when %s was last heard: %w", host, err)
	}
	failure := &UnavailableError{Host: host}
	if reported {
		if Online(report.Heard, k.cfg.Now()) {
			return fmt.Errorf(
				"host %s reported at %s but the work outcome is unconfirmed: %w",
				host,
				report.Heard.Format(time.RFC3339),
				cause,
			)
		}
		failure.Heard = report.Heard
	}
	return failure
}

// encodeWork returns the inbox kind that work is queued under, and the marshaled work the inbox stores.
func encodeWork(work *fleetv1.Work) (fleetv1.WorkKind, []byte, error) {
	kind, err := workKindOf(work)
	if err != nil {
		return fleetv1.WorkKind_WORK_KIND_UNSPECIFIED, nil, err
	}
	body, err := proto.Marshal(work)
	if err != nil {
		return fleetv1.WorkKind_WORK_KIND_UNSPECIFIED, nil, fmt.Errorf("marshal %s work: %w", kindName(kind), err)
	}
	return kind, body, nil
}

// workKindOf returns the kind of work, which is the number of the field of its oneof kind that work sets: a WorkKind
// takes the number of the field it names. It fails when work has no kind.
func workKindOf(work *fleetv1.Work) (fleetv1.WorkKind, error) {
	msg := work.ProtoReflect()
	field := msg.WhichOneof(msg.Descriptor().Oneofs().ByName("kind"))
	if field == nil {
		return fleetv1.WorkKind_WORK_KIND_UNSPECIFIED, errors.New("work carries no kind")
	}
	return fleetv1.WorkKind(field.Number()), nil
}

// kindName returns the name of kind, the name of the Work's oneof field that kind is the number of. It is how a kind
// is named in messages and by the host-work code.
func kindName(kind fleetv1.WorkKind) string {
	return strings.ToLower(strings.TrimPrefix(kind.String(), "WORK_KIND_"))
}

// callKind reports whether kind is the kind of a Work a Call runs.
func callKind(kind fleetv1.WorkKind) bool {
	switch kind {
	case fleetv1.WorkKind_WORK_KIND_SCREEN, fleetv1.WorkKind_WORK_KIND_CONVERSATION, fleetv1.WorkKind_WORK_KIND_OLDER,
		fleetv1.WorkKind_WORK_KIND_PULL_QUEUED, fleetv1.WorkKind_WORK_KIND_CHECK_FOLDER,
		fleetv1.WorkKind_WORK_KIND_OPEN_PANE:
		return true
	default:
		return false
	}
}

// sendKind reports whether kind is the kind of a Work a Send queues.
func sendKind(kind fleetv1.WorkKind) bool {
	switch kind {
	case fleetv1.WorkKind_WORK_KIND_SEND_TEXT, fleetv1.WorkKind_WORK_KIND_SEND_KEYS,
		fleetv1.WorkKind_WORK_KIND_MARK_SEEN, fleetv1.WorkKind_WORK_KIND_RENAME:
		return true
	default:
		return false
	}
}
