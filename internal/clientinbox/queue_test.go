package clientinbox_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	inboxLogin  = "owner@example.com"
	inboxOther  = "other@example.com"
	inboxDevice = "phone-1"
	// streamBuffer is the most responses a takeStream or a watchedClock holds before its sender waits for a test.
	streamBuffer = 1000
)

// watchedClock is the fake Clock, with each timer it arms reported on armed once the fake has registered it. A test
// that reads armed knows its stream is waiting, so it can advance the time and know the timer will fire.
type watchedClock struct {
	*clientinboxtest.Clock
	armed chan time.Duration
}

// NewTimer arms the fake's timer for d, and then reports d on armed.
func (c *watchedClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	ch, stop := c.Clock.NewTimer(d)
	c.armed <- d
	return ch, stop
}

// inboxFixture is a DeviceQueue over a store, with its fake registry, its counting store and its fake clock.
type inboxFixture struct {
	queue    *clientinbox.DeviceQueue
	counting *clientinboxtest.CountingStore
	registry *clientinboxtest.Registry
	clock    *watchedClock
}

// inboxItem is one item the tests queue for inboxDevice: its kind and the id of what it is about.
type inboxItem struct {
	kind clientinbox.ItemKind
	id   string
}

// takeStream is a Take running on its own goroutine. Each response it sends is received from sends, and its error is
// received from done once it returns.
type takeStream struct {
	sends  chan *orreryv1.InboxTakeResponse
	done   chan error
	cancel context.CancelFunc
}

// openInboxStore opens the store file at path, which it seeds, and closes the store when the test ends.
func openInboxStore(t *testing.T, path string) *store.Store {
	t.Helper()
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	})
	return st
}

// newInboxFixture returns a DeviceQueue over st that renders with renderers. It registers inboxDevice for inboxLogin in
// st and in a fake registry, which is the registry and the stream tracker of the queue.
func newInboxFixture(t *testing.T, st *store.Store, renderers clientinbox.Renderers) *inboxFixture {
	t.Helper()
	clock := &watchedClock{
		Clock: clientinboxtest.NewClock(time.Unix(1_000, 0)),
		armed: make(chan time.Duration, streamBuffer),
	}
	if _, err := st.RegisterDevice(t.Context(), inboxDevice, inboxLogin, "web", "laptop", clock.Now()); err != nil {
		t.Fatalf("RegisterDevice: %v", err)
	}
	registry := clientinboxtest.NewRegistry()
	registry.SetDevice(&orreryv1.Device{Id: inboxDevice, User: inboxLogin})
	counting := clientinboxtest.NewCountingStore(st)
	queue := clientinbox.NewQueue(counting, registry, registry, clock, renderers)
	return &inboxFixture{queue: queue, counting: counting, registry: registry, clock: clock}
}

// drainArms empties the armed channel. The fixture's streams must have ended, so the next arm is the next stream's.
func (fx *inboxFixture) drainArms() {
	for {
		select {
		case <-fx.clock.armed:
		default:
			return
		}
	}
}

// inboxRenderers renders each kind as the response a test reads: an alert, a cleared alert or a receipt, each naming
// the item it is about.
func inboxRenderers() clientinbox.Renderers {
	return clientinbox.Renderers{
		clientinbox.ItemAlert: func(_ context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
			return &orreryv1.InboxTakeResponse{
				Item: &orreryv1.InboxTakeResponse_Alert{Alert: &orreryv1.Alert{Id: item.Item}},
			}, nil
		},
		clientinbox.ItemCleared: func(_ context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
			return &orreryv1.InboxTakeResponse{
				Item: &orreryv1.InboxTakeResponse_Cleared{Cleared: &orreryv1.AlertCleared{Id: item.Item}},
			}, nil
		},
		clientinbox.ItemReceipt: func(_ context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
			return &orreryv1.InboxTakeResponse{
				Item: &orreryv1.InboxTakeResponse_Receipt{Receipt: &orreryv1.MessageReceipt{Id: item.Item}},
			}, nil
		},
	}
}

// goneRenderers is inboxRenderers, except that an alert whose id is "gone" reports ErrItemGone.
func goneRenderers() clientinbox.Renderers {
	renderers := inboxRenderers()
	alert := renderers[clientinbox.ItemAlert]
	renderers[clientinbox.ItemAlert] = func(ctx context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		if item.Item == "gone" {
			return nil, clientinbox.ErrItemGone
		}
		return alert(ctx, item)
	}
	return renderers
}

// failingRenderers is inboxRenderers, except that an alert's renderer fails, which ends the stream.
func failingRenderers() clientinbox.Renderers {
	renderers := inboxRenderers()
	renderers[clientinbox.ItemAlert] = func(context.Context, clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		return nil, errors.New("renderer broke")
	}
	return renderers
}

// queueInboxItems queues each of items for inboxDevice in order, and fails the test unless the sequence numbers the
// queue gives them rise from 1.
func queueInboxItems(t *testing.T, queue *clientinbox.DeviceQueue, items []inboxItem) {
	t.Helper()
	for i, item := range items {
		seq, err := queue.Queue(t.Context(), inboxDevice, item.kind, item.id)
		if err != nil {
			t.Fatalf("Queue %s %s: %v", item.kind, item.id, err)
		}
		if want := int64(i) + 1; seq != want {
			t.Fatalf("Queue %s %s = seq %d, want %d", item.kind, item.id, seq, want)
		}
	}
}

// responseItem returns the kind and the id of the item resp carries.
func responseItem(resp *orreryv1.InboxTakeResponse) (clientinbox.ItemKind, string) {
	switch {
	case resp.GetAlert() != nil:
		return clientinbox.ItemAlert, resp.GetAlert().GetId()
	case resp.GetCleared() != nil:
		return clientinbox.ItemCleared, resp.GetCleared().GetId()
	case resp.GetReceipt() != nil:
		return clientinbox.ItemReceipt, resp.GetReceipt().GetId()
	default:
		return "", ""
	}
}

// wantResponse fails the test unless resp is item with sequence number seq.
func wantResponse(t *testing.T, resp *orreryv1.InboxTakeResponse, seq int64, item inboxItem) {
	t.Helper()
	kind, id := responseItem(resp)
	if resp.GetSeq() != seq || kind != item.kind || id != item.id {
		t.Fatalf("response = seq %d %s %s, want seq %d %s %s",
			resp.GetSeq(), kind, id, seq, item.kind, item.id)
	}
}

// requireCode fails the test unless err is a connect error with code.
func requireCode(t *testing.T, err error, code connect.Code) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != code {
		t.Fatalf("err = %v, want a %v error", err, code)
	}
}

// noSendFor returns a send that fails the test when it is called, for a Take that must send nothing.
func noSendFor(t *testing.T) func(*orreryv1.InboxTakeResponse) error {
	t.Helper()
	return func(resp *orreryv1.InboxTakeResponse) error {
		t.Errorf("Take sent %v, want nothing", resp)
		return nil
	}
}

// startTake runs Take for caller from the start of the device's items, on its own goroutine, and returns the stream.
func startTake(t *testing.T, queue *clientinbox.DeviceQueue, caller clientinbox.Caller) *takeStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	stream := &takeStream{
		sends:  make(chan *orreryv1.InboxTakeResponse, streamBuffer),
		done:   make(chan error, 1),
		cancel: cancel,
	}
	send := func(resp *orreryv1.InboxTakeResponse) error {
		select {
		case stream.sends <- resp:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("send stopped: %w", ctx.Err())
		}
	}
	go func() {
		stream.done <- queue.Take(ctx, caller, &orreryv1.InboxTakeRequest{}, send)
	}()
	return stream
}

// receive returns the next response the stream sends. It fails the test when the stream returns first.
func (s *takeStream) receive(t *testing.T) *orreryv1.InboxTakeResponse {
	t.Helper()
	select {
	case resp := <-s.sends:
		return resp
	case err := <-s.done:
		t.Fatalf("Take returned %v before it sent the next response", err)
		return nil
	}
}

// stop drops the stream by canceling its context, and fails the test unless Take returns the cancellation.
func (s *takeStream) stop(t *testing.T) {
	t.Helper()
	s.cancel()
	if err := <-s.done; !errors.Is(err, context.Canceled) {
		t.Errorf("Take returned %v after its stream was dropped, want context.Canceled", err)
	}
}

func TestDeviceInboxTakeInOrder(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	stream := startTake(t, fx.queue, caller)
	items := []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
		{kind: clientinbox.ItemCleared, id: "alert-0"},
	}
	for i, item := range items {
		seq, err := fx.queue.Queue(t.Context(), inboxDevice, item.kind, item.id)
		if err != nil {
			t.Fatalf("Queue %s %s: %v", item.kind, item.id, err)
		}
		wantResponse(t, stream.receive(t), seq, item)
		if want := int64(i) + 1; seq != want {
			t.Fatalf("Queue %s %s = seq %d, want %d", item.kind, item.id, seq, want)
		}
	}
	stream.stop(t)
}

func TestDeviceInboxTakeQueuedWhileAway(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	items := []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
	}
	queueInboxItems(t, fx.queue, items)
	if open := fx.registry.OpenStreams(inboxDevice); open != 0 {
		t.Fatalf("%d streams open before Take, want none", open)
	}
	stream := startTake(t, fx.queue, caller)
	for i, item := range items {
		wantResponse(t, stream.receive(t), int64(i)+1, item)
	}
	stream.stop(t)
}

func TestDeviceInboxTakeKeepalive(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	stream := startTake(t, fx.queue, caller)
	if d := <-fx.clock.armed; d != clientinbox.Keepalive {
		t.Fatalf("stream waited %v, want Keepalive %v", d, clientinbox.Keepalive)
	}
	if sent := len(stream.sends); sent != 0 {
		t.Fatalf("stream sent %d responses while quiet, want none", sent)
	}
	fx.clock.Advance(clientinbox.Keepalive)
	if resp := stream.receive(t); !resp.GetNone() {
		t.Fatalf("response = %v, want a keepalive", resp)
	}
	stream.stop(t)
}

func TestDeviceInboxTakePages(t *testing.T) {
	t.Parallel()
	const total = clientinbox.TakePage + 50
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	items := make([]inboxItem, 0, total)
	for i := range total {
		items = append(items, inboxItem{kind: clientinbox.ItemAlert, id: fmt.Sprintf("alert-%03d", i+1)})
	}
	queueInboxItems(t, fx.queue, items)
	stream := startTake(t, fx.queue, caller)
	// The stream buffers its sends in order and arms its wait only after the last item. So on an armed signal, exactly
	// the items the test has not received yet are buffered. A stream that waited after the first page would not match.
	armed := fx.clock.armed
	waited := false
	for i, item := range items {
		select {
		case resp := <-stream.sends:
			wantResponse(t, resp, int64(i)+1, item)
		case <-armed:
			if buffered := len(stream.sends); buffered != total-i {
				t.Fatalf("Take waited with %d items buffered after %d received, want %d", buffered, i, total-i)
			}
			waited, armed = true, nil
			wantResponse(t, <-stream.sends, int64(i)+1, item)
		}
	}
	if !waited {
		if d := <-fx.clock.armed; d != clientinbox.Keepalive {
			t.Fatalf("stream waited %v, want Keepalive %v", d, clientinbox.Keepalive)
		}
	}
	late := inboxItem{kind: clientinbox.ItemAlert, id: "alert-late"}
	seq, err := fx.queue.Queue(t.Context(), inboxDevice, late.kind, late.id)
	if err != nil || seq != total+1 {
		t.Fatalf("Queue late item = (%d, %v), want seq %d", seq, err, total+1)
	}
	wantResponse(t, stream.receive(t), seq, late)
	stream.stop(t)
}

func TestDeviceInboxRedeliversAfterDrop(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	items := []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
		{kind: clientinbox.ItemAlert, id: "alert-2"},
	}
	queueInboxItems(t, fx.queue, items)
	first := startTake(t, fx.queue, caller)
	for i, item := range items {
		wantResponse(t, first.receive(t), int64(i)+1, item)
	}
	if err := fx.queue.AckThrough(t.Context(), caller, 2); err != nil {
		t.Fatalf("AckThrough(2): %v", err)
	}
	first.stop(t)
	if open := fx.registry.OpenStreams(inboxDevice); open != 0 {
		t.Fatalf("%d streams open after the drop, want none", open)
	}

	fx.drainArms()
	second := startTake(t, fx.queue, caller)
	wantResponse(t, second.receive(t), 3, items[2])
	if d := <-fx.clock.armed; d != clientinbox.Keepalive {
		t.Fatalf("stream waited %v, want Keepalive %v", d, clientinbox.Keepalive)
	}
	if sent := len(second.sends); sent != 0 {
		t.Fatalf("redelivery sent %d more responses, want none: the acknowledged items were sent again", sent)
	}
	second.stop(t)
}

func TestDeviceInboxRedeliversAfterRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	first, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	fx := newInboxFixture(t, first, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	items := []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
		{kind: clientinbox.ItemAlert, id: "alert-2"},
	}
	queueInboxItems(t, fx.queue, items)
	stream := startTake(t, fx.queue, caller)
	for i, item := range items {
		wantResponse(t, stream.receive(t), int64(i)+1, item)
	}
	if err = fx.queue.AckThrough(t.Context(), caller, 2); err != nil {
		t.Fatalf("AckThrough(2): %v", err)
	}
	stream.stop(t)
	if err = first.Close(); err != nil {
		t.Fatalf("Close before the restart: %v", err)
	}

	second := openInboxStore(t, path)
	restarted := newInboxFixture(t, second, inboxRenderers())
	resumed := startTake(t, restarted.queue, caller)
	wantResponse(t, resumed.receive(t), 3, items[2])
	if d := <-restarted.clock.armed; d != clientinbox.Keepalive {
		t.Fatalf("stream waited %v, want Keepalive %v", d, clientinbox.Keepalive)
	}
	if sent := len(resumed.sends); sent != 0 {
		t.Fatalf("redelivery after restart sent %d more responses, want none", sent)
	}
	resumed.stop(t)
}

func TestDeviceInboxAckThrough(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	queueInboxItems(t, fx.queue, []inboxItem{
		{kind: clientinbox.ItemAlert, id: "alert-1"},
		{kind: clientinbox.ItemReceipt, id: "msg-1"},
		{kind: clientinbox.ItemAlert, id: "alert-2"},
	})
	var acks []clientinbox.Acked
	stop := fx.queue.Listen(func(acked clientinbox.Acked) { acks = append(acks, acked) })
	defer stop()

	if err := fx.queue.AckThrough(t.Context(), caller, 2); err != nil {
		t.Fatalf("AckThrough(2): %v", err)
	}
	want := []clientinbox.Acked{{
		Device:  inboxDevice,
		Through: 2,
		Items: []clientinbox.Item{
			{Device: inboxDevice, Kind: clientinbox.ItemAlert, Item: "alert-1"},
			{Device: inboxDevice, Kind: clientinbox.ItemReceipt, Item: "msg-1"},
		},
	}}
	if !reflect.DeepEqual(acks, want) {
		t.Fatalf("listener got %+v, want %+v", acks, want)
	}
	if got, wantWrites := fx.counting.Calls(), (clientinboxtest.WriteCalls{QueueDeviceItem: 3, AckDeviceItems: 1}); got != wantWrites {
		t.Fatalf("writes = %+v, want %+v: the acknowledgement is one write", got, wantWrites)
	}
}

func TestDeviceOfAnotherLoginTakeRefused(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	queueInboxItems(t, fx.queue, []inboxItem{{kind: clientinbox.ItemAlert, id: "alert-1"}})
	other := clientinbox.Caller{Login: inboxOther, Device: inboxDevice}

	requireCode(t, fx.queue.Take(t.Context(), other, &orreryv1.InboxTakeRequest{}, noSendFor(t)),
		connect.CodePermissionDenied)
	requireCode(t, fx.queue.AckThrough(t.Context(), other, 1), connect.CodePermissionDenied)
	if open := fx.registry.OpenStreams(inboxDevice); open != 0 {
		t.Fatalf("refused Take left %d streams open, want none", open)
	}
	if acks := fx.counting.Calls().AckDeviceItems; acks != 0 {
		t.Fatalf("refused AckThrough wrote %d acks, want none", acks)
	}

	owner := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	stream := startTake(t, fx.queue, owner)
	wantResponse(t, stream.receive(t), 1, inboxItem{kind: clientinbox.ItemAlert, id: "alert-1"})
	stream.stop(t)
}

func TestDeviceInboxTakeUnknownDeviceNotFound(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, inboxRenderers())
	unknown := clientinbox.Caller{Login: inboxLogin, Device: "no-such-device"}

	requireCode(t, fx.queue.Take(t.Context(), unknown, &orreryv1.InboxTakeRequest{}, noSendFor(t)),
		connect.CodeNotFound)
	requireCode(t, fx.queue.AckThrough(t.Context(), unknown, 1), connect.CodeNotFound)
	if open := fx.registry.OpenStreams("no-such-device"); open != 0 {
		t.Fatalf("refused Take left %d streams open, want none", open)
	}
}

func TestDeviceInboxTakeSkipsGoneItem(t *testing.T) {
	t.Parallel()
	st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	fx := newInboxFixture(t, st, goneRenderers())
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	queueInboxItems(t, fx.queue, []inboxItem{
		{kind: clientinbox.ItemAlert, id: "gone"},
		{kind: clientinbox.ItemAlert, id: "here"},
	})
	stream := startTake(t, fx.queue, caller)
	wantResponse(t, stream.receive(t), 2, inboxItem{kind: clientinbox.ItemAlert, id: "here"})
	if settled := fx.counting.Calls().SettleDeviceItem; settled != 1 {
		t.Fatalf("settle writes = %d, want 1 for the gone item", settled)
	}
	stream.stop(t)
}

func TestDeviceInboxTakeRendererFailureEndsInternal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		renderers clientinbox.Renderers
		item      inboxItem
	}{
		{
			name:      "renderer error",
			renderers: failingRenderers(),
			item:      inboxItem{kind: clientinbox.ItemAlert, id: "alert-1"},
		},
		{
			name:      "no renderer",
			renderers: nil,
			item:      inboxItem{kind: clientinbox.ItemCleared, id: "alert-1"},
		},
	}
	caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
	for _, tc := range cases {
		st := openInboxStore(t, filepath.Join(t.TempDir(), "orrery.db"))
		fx := newInboxFixture(t, st, tc.renderers)
		queueInboxItems(t, fx.queue, []inboxItem{tc.item})
		err := fx.queue.Take(t.Context(), caller, &orreryv1.InboxTakeRequest{}, noSendFor(t))
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInternal ||
			!strings.Contains(connectErr.Message(), string(tc.item.kind)) {
			t.Fatalf("%s: Take = %v, want an Internal error naming %s", tc.name, err, tc.item.kind)
		}
	}
}

// A canceled PostgreSQL operation can surface a socket error instead of ctx.Err().
type droppedInbox struct {
	clientinbox.Store
	clientinbox.Registry
	drop    context.CancelFunc
	at      string
	failure error
}

func (r droppedInbox) User(context.Context, string) (string, error) {
	if r.at == "registry" {
		r.drop()
		return "", r.failure
	}
	return inboxLogin, nil
}

func (r droppedInbox) DeviceItems(context.Context, string, int64, int) ([]store.DeviceItem, error) {
	if r.at == "read" {
		r.drop()
		return nil, r.failure
	}
	return []store.DeviceItem{{Kind: string(clientinbox.ItemAlert), Device: inboxDevice, Item: "alert-1"}}, nil
}

func (r droppedInbox) render(context.Context, clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
	if r.at == "settle" {
		return nil, clientinbox.ErrItemGone
	}
	r.drop()
	return nil, r.failure
}

func (r droppedInbox) SettleDeviceItem(context.Context, string, string, string, time.Time) (bool, error) {
	r.drop()
	return false, r.failure
}

func TestDeviceInboxTakeInterruptedRead(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"registry", "read", "render", "settle"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			registry := clientinboxtest.NewRegistry()
			caller := clientinbox.Caller{Login: inboxLogin, Device: inboxDevice}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			src := droppedInbox{drop: cancel, at: at, failure: errors.New("socket write timeout")}
			render := inboxRenderers()
			render[clientinbox.ItemAlert] = src.render
			queue := clientinbox.NewQueue(src, src, registry, clientinboxtest.NewClock(time.Now()), render)
			if err := queue.Take(ctx, caller, nil, noSendFor(t)); !errors.Is(err, context.Canceled) {
				t.Fatalf("dropped stream: got %v, want cancellation", err)
			}
			err := queue.Take(t.Context(), caller, nil, noSendFor(t))
			if connect.CodeOf(err) != connect.CodeInternal || !errors.Is(err, src.failure) {
				t.Fatalf("live stream: got %v, want the operation error", err)
			}
		})
	}
}
