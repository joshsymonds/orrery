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
	"github.com/joshsymonds/orrery/internal/store"
)

// CallTimeout is how long a Call or a Send waits for its host to answer. A Call that waits this long fails with an
// UnavailableError; a Send that waits this long answers queued, and its Work waits in the host's inbox to land.
const CallTimeout = 15 * time.Second

// UnavailableError is the error a Call answers with when its host is not connected or does not answer within
// CallTimeout. Host is the host's orrery name, and Heard is when the host was last heard from, or the zero time when it
// has never been heard. Cause, when it is not nil, is why a connected host cannot answer, such as the *BehindError of a host
// that is behind. Keeper.Call answers with a *UnavailableError.
type UnavailableError struct {
	Host  string
	Heard time.Time
	Cause error
}

// Error names the host and when it was last heard, or says that it has never been heard. With a Cause it is the Cause's
// message.
func (e *UnavailableError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	if e.Heard.IsZero() {
		return fmt.Sprintf("host %s is unavailable: it has never been heard", e.Host)
	}
	return fmt.Sprintf("host %s is unavailable: it was last heard at %s", e.Host, e.Heard.Format(time.RFC3339))
}

// Unwrap returns the Cause, so that errors.As finds it.
func (e *UnavailableError) Unwrap() error {
	return e.Cause
}

// Is reports whether target is holderhost.ErrUnreachable. An unavailable host is the unreachable host that a host op of a
// fleethost Host asks again after each retry wait, so the error matches it.
func (e *UnavailableError) Is(target error) bool {
	return target == holderhost.ErrUnreachable
}

// BehindError is the error of a host that is behind: its stored heartbeat reports Protocol, a fleet protocol other than
// ProtocolVersion, the one this controller speaks. A behind host takes only its UpdateOrrery until it updates, so work for it
// waits rather than fails. The error matches holderhost.ErrUnreachable, which a host op asks again after each retry wait, and
// a caller tells it from a host that does not answer by its type.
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

// kindWatch is the kind of the inbox item that asks a host to stream the deltas of one pane's conversation.
const kindWatch = fleetv1.WorkKind_WORK_KIND_WATCH_CONVERSATION

// codeUnavailable is the Connect code the Result of a withdrawn item carries.
const codeUnavailable = "unavailable"

// The reasons an item is withdrawn, which the Result of the withdrawn item names.
const (
	detailCallerWent = "the caller went before the item settled"
	detailTakeEnded  = "the host's take ended before the item settled"
	detailTimedOut   = "the host did not answer within CallTimeout"
	detailStreamLost = "the caller's stream failed before the watch ended"
	detailUnwaited   = "no caller waits on the item through the host's open take"
)

// waiter is the caller waiting on one item of a host's inbox. It is registered under Keeper.mu when the item is queued,
// and removed when the item settles: by its Result, which sets result, or by withdrawal, which leaves result nil. done is
// closed when that happens. take is the open Take the item was queued to, for a call or a watch. deltas carries each
// delta of a watch to the watch's caller, and is nil for a call or a send.
type waiter struct {
	host   string
	take   *take
	result *fleetv1.Result
	done   chan struct{}
	deltas chan *orreryv1.WatchConversationResponse
}

// newWaiter returns the waiter of an item of host that has not settled.
func newWaiter(host string) *waiter {
	return &waiter{host: host, done: make(chan struct{})}
}

// Call runs work on host and answers with the Result the host gives it. It waits up to CallTimeout for the host to
// answer; when the host is not connected or does not answer in time, it fails with an *UnavailableError that names
// the host and when it was last heard. A behind host fails it with an *UnavailableError whose Cause is its *BehindError,
// and queues nothing.
func (k *Keeper) Call(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	kind, body, err := encodeWork(work)
	if err != nil {
		return nil, fmt.Errorf("call on %s: %w", host, err)
	}
	if !callKind(kind) {
		return nil, fmt.Errorf("call on %s: %s is not a call", host, kindName(kind))
	}
	waiting := newWaiter(host)
	id, queued, err := k.queueOpen(ctx, host, kind, body, waiting)
	if err != nil {
		return nil, err
	}
	if !queued {
		return nil, k.unavailable(ctx, host)
	}
	k.wakeHost(host)
	result := k.awaitCall(ctx, id, waiting)
	if result == nil {
		return nil, k.unavailable(context.WithoutCancel(ctx), host)
	}
	return result, nil
}

// Send queues work in host's inbox and answers with the item's id. It waits up to CallTimeout for the host to answer
// the Work with a Result, which it answers with and leaves queued false. When the host is not connected or does not
// answer in time, Send answers queued true with no result: the Work was accepted and waits in the host's inbox to land.
// If the Work later lands with a failed Result, Config.Undelivered receives it. A behind host fails the Send with an
// *UnavailableError whose Cause is its *BehindError, and queues nothing.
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
	itemID, open, err := k.queueAny(ctx, host, kind, body, waiting)
	if err != nil {
		return "", false, nil, err
	}
	id = strconv.FormatInt(itemID, 10)
	if !open {
		return id, true, nil, nil
	}
	k.wakeHost(host)
	timeout := k.cfg.After(CallTimeout)
	select {
	case <-waiting.done:
	case <-ctx.Done():
	case <-timeout:
	}
	result = k.endSendWait(itemID, waiting)
	return id, result == nil, result, nil
}

// Watch streams the deltas of req for a pane on host to send, one delta at a time, in the order the host reads them.
// It holds the watch open until ctx ends, the host's stream ends, or send fails, and answers with send's error when
// send fails. A behind host fails the watch with an *UnavailableError whose Cause is its *BehindError, and queues nothing.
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
	waiting := newWaiter(host)
	waiting.deltas = make(chan *orreryv1.WatchConversationResponse)
	id, queued, err := k.queueOpen(ctx, host, kind, body, waiting)
	if err != nil {
		return err
	}
	if !queued {
		return k.unavailable(ctx, host)
	}
	k.wakeHost(host)
	return k.pushDeltas(ctx, host, id, waiting, send)
}

// awaitCall waits until the item id that waiting waits on is settled, and returns its Result. It returns nil when the
// item was withdrawn: when ctx ends, when its Take ends or is replaced, or when CallTimeout passes first.
func (k *Keeper) awaitCall(ctx context.Context, id int64, waiting *waiter) *fleetv1.Result {
	host := waiting.host
	timeout := k.cfg.After(CallTimeout)
	select {
	case <-waiting.done:
	case <-ctx.Done():
		k.withdraw(ctx, host, id, detailCallerWent)
	case <-waiting.take.replaced:
		k.withdraw(ctx, host, id, detailTakeEnded)
	case <-waiting.take.exited:
		k.withdraw(ctx, host, id, detailTakeEnded)
	case <-timeout:
		k.withdraw(ctx, host, id, detailTimedOut)
	}
	return k.resultOf(waiting)
}

// pushDeltas passes each delta of the watch id of host to send, in the order the host reports them, until the watch
// ends: its Result settles it, its Take ends or is replaced, ctx ends, or send fails. Then the item is withdrawn if it is
// still unsettled, so when pushDeltas returns, the watch's done is closed and no delta is taken for it.
func (k *Keeper) pushDeltas(
	ctx context.Context,
	host string,
	id int64,
	waiting *waiter,
	send func(*orreryv1.WatchConversationResponse) error,
) error {
	for {
		select {
		case <-waiting.done:
			return nil
		case <-ctx.Done():
			k.withdraw(ctx, host, id, detailCallerWent)
			return nil
		case <-waiting.take.replaced:
			k.withdraw(ctx, host, id, detailTakeEnded)
			return nil
		case <-waiting.take.exited:
			k.withdraw(ctx, host, id, detailTakeEnded)
			return nil
		case delta := <-waiting.deltas:
			if err := send(delta); err != nil {
				k.withdraw(ctx, host, id, detailStreamLost)
				return fmt.Errorf("send a delta of watch %d to %s: %w", id, host, err)
			}
		}
	}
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

// queueOpen queues body of kind in host's inbox and registers waiting as the waiter of the item, when host holds an open
// Take. When it holds none, it queues nothing and reports false. The Take is read, and the item queued and registered,
// under k.mu, so no Take can send the item before it is registered.
func (k *Keeper) queueOpen(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
	waiting *waiter,
) (int64, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.refuseBehind(ctx, host); err != nil {
		return 0, false, err
	}
	open := k.takes[host]
	if open == nil {
		return 0, false, nil
	}
	id, err := k.enqueueLocked(ctx, host, kind, body, waiting, open)
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

// queueAny queues body of kind in host's inbox whether or not host holds an open Take. When it does, waiting is registered
// as the waiter of the item. When it holds none, the item has no waiter, so its failed Result goes to Config.Undelivered.
// It reports whether host held an open Take.
func (k *Keeper) queueAny(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
	waiting *waiter,
) (int64, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.refuseBehind(ctx, host); err != nil {
		return 0, false, err
	}
	open := k.takes[host]
	id, err := k.enqueueLocked(ctx, host, kind, body, waiting, open)
	if err != nil {
		return 0, false, err
	}
	return id, open != nil, nil
}

// refuseBehind returns the *UnavailableError a pane answers with when host is behind, whose Cause is the *BehindError. It
// returns nil when host is not behind, or the error that reading its stored heartbeat failed with. A pane answer for a
// behind host queues nothing. The caller holds k.mu.
func (k *Keeper) refuseBehind(ctx context.Context, host string) error {
	err := k.checkBehind(ctx, host)
	var behind *BehindError
	if errors.As(err, &behind) {
		return &UnavailableError{Host: host, Cause: behind}
	}
	return err
}

// enqueueLocked queues body of kind in host's inbox. When open is not nil, waiting is registered as the waiter of the item,
// with open as its Take. The caller holds k.mu.
func (k *Keeper) enqueueLocked(
	ctx context.Context,
	host string,
	kind fleetv1.WorkKind,
	body []byte,
	waiting *waiter,
	open *take,
) (int64, error) {
	id, err := k.cfg.Store.QueueWork(ctx, host, kind, store.WorkOwner{}, body, k.cfg.Now())
	if err != nil {
		return 0, fmt.Errorf("queue %s for %s: %w", kindName(kind), host, err)
	}
	if open != nil {
		waiting.take = open
		k.waiters[id] = waiting
	}
	return id, nil
}

// finishLocked ends the wait of waiting on item id, which the Result settles, or which is withdrawn when result is nil. It
// does nothing when waiting no longer waits on id. The caller holds k.mu.
func (k *Keeper) finishLocked(id int64, waiting *waiter, result *fleetv1.Result) {
	if k.waiters[id] != waiting {
		return
	}
	delete(k.waiters, id)
	waiting.result = result
	close(waiting.done)
}

// resultOf returns the Result that settled the item waiting waits on, or nil when the item was withdrawn.
func (k *Keeper) resultOf(waiting *waiter) *fleetv1.Result {
	k.mu.Lock()
	defer k.mu.Unlock()
	return waiting.result
}

// withdraw withdraws item id of host, for reason, unless a Result has settled it first. A store refusal is logged. The
// wait of the caller ends either way, and the item stays unsettled with no caller, so the next Take that reads it
// withdraws it again rather than sending it.
func (k *Keeper) withdraw(ctx context.Context, host string, id int64, reason string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := k.withdrawLocked(context.WithoutCancel(ctx), host, id, reason); err != nil {
		k.cfg.Logger.ErrorContext(ctx, "fleetctl: withdraw work", "host", host, "id", id, "error", err)
	}
}

// withdrawLocked settles item id of host with a failed Result that names reason, so no Take sends it again, and ends the
// wait of its caller, if one still waits, with no Result. The caller holds k.mu.
func (k *Keeper) withdrawLocked(ctx context.Context, host string, id int64, reason string) error {
	if waiting := k.waiters[id]; waiting != nil {
		k.finishLocked(id, waiting, nil)
	}
	body, err := proto.Marshal(&fleetv1.Result{Id: strconv.FormatInt(id, 10), Detail: reason, Code: codeUnavailable})
	if err != nil {
		return fmt.Errorf("marshal the withdrawal of work %d of %s: %w", id, host, err)
	}
	if _, err = k.cfg.Store.SettleWork(ctx, host, id, body, k.cfg.Now()); err != nil {
		return fmt.Errorf("withdraw work %d of %s: %w", id, host, err)
	}
	return nil
}

// waitedOn reports whether item id of host, an item of a call or a watch, still has a caller waiting on it through open,
// the Take that would send it. When none does, it withdraws the item, so no Take sends it, and reports false.
func (k *Keeper) waitedOn(ctx context.Context, host string, id int64, open *take) (bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if waiting := k.waiters[id]; waiting != nil && waiting.take == open {
		return true, nil
	}
	return false, k.withdrawLocked(ctx, host, id, detailUnwaited)
}

// openWatch returns the waiter of the open watch id of host, or nil when host has no open watch with that id.
func (k *Keeper) openWatch(host string, id int64) *waiter {
	k.mu.Lock()
	defer k.mu.Unlock()
	waiting := k.waiters[id]
	if waiting == nil || waiting.host != host || waiting.deltas == nil {
		return nil
	}
	return waiting
}

// unavailable returns the *UnavailableError of host, which names when the controller last heard from it, or the error
// that reading that failed with.
func (k *Keeper) unavailable(ctx context.Context, host string) error {
	report, reported, err := k.cfg.Store.HostReport(ctx, host)
	if err != nil {
		return fmt.Errorf("read when %s was last heard: %w", host, err)
	}
	failure := &UnavailableError{Host: host}
	if reported {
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

// kindOf returns the name of the kind of work, as kindName gives it. It fails when work has no kind.
func kindOf(work *fleetv1.Work) (string, error) {
	kind, err := workKindOf(work)
	if err != nil {
		return "", err
	}
	return kindName(kind), nil
}

// callKind reports whether kind is the kind of a Work a Call runs.
func callKind(kind fleetv1.WorkKind) bool {
	switch kind {
	case fleetv1.WorkKind_WORK_KIND_SCREEN, fleetv1.WorkKind_WORK_KIND_CONVERSATION, fleetv1.WorkKind_WORK_KIND_OLDER,
		fleetv1.WorkKind_WORK_KIND_PULL_QUEUED, fleetv1.WorkKind_WORK_KIND_CHECK_FOLDER:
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

// needsCaller reports whether an item of kind is sent only while a caller waits for it: a call's or a watch's.
func needsCaller(kind fleetv1.WorkKind) bool {
	return callKind(kind) || kind == kindWatch
}
