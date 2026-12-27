package clientsend_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/clientsend/clientsendtest"
	"github.com/joshsymonds/orrery/internal/enginehost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

const (
	alice         = "alice"
	bob           = "bob"
	devA          = "dev-a"
	devB          = "dev-b"
	devC          = "dev-c"
	session1      = "s1"
	sessionTarget = "session:s1"
	host1         = "h1"
	paneTarget    = "pane:h1/%1"
	restartedWhy  = "orreryd restarted while it was being applied and it was not applied again"
)

// fixedNow is the fake clock's time, at which every change is stored.
func fixedNow() time.Time {
	return time.Unix(1_700_000_000, 0)
}

// tellingStore reports each message whose change is told to told, so a test waits on that signal and not on a timer.
type tellingStore struct {
	*clientsendtest.Store
	told chan<- string
}

// ToldClientMessage marks the change of the message id told, and reports it.
func (s tellingStore) ToldClientMessage(ctx context.Context, id string) error {
	if err := s.Store.ToldClientMessage(ctx, id); err != nil {
		return fmt.Errorf("tell message %s: %w", id, err)
	}
	s.told <- id
	return nil
}

// idGuard refuses a message whose id a pending message of another device holds, with store.ErrClientMessageTaken, as
// the store refuses an id stored under another device, and stores it otherwise.
type idGuard struct {
	clientsend.Store
}

// StoreClientMessage refuses msg with store.ErrClientMessageTaken when another device's pending message holds its id,
// and stores it otherwise.
func (g idGuard) StoreClientMessage(
	ctx context.Context,
	msg store.ClientMessage,
) (store.ClientMessage, bool, error) {
	pending, err := g.Store.PendingClientMessages(ctx)
	if err != nil {
		return store.ClientMessage{}, false, fmt.Errorf("list pending messages: %w", err)
	}
	for _, row := range pending {
		if row.ID == msg.ID && row.Device != msg.Device {
			return store.ClientMessage{}, false, store.ErrClientMessageTaken
		}
	}
	return g.Store.StoreClientMessage(ctx, msg)
}

// seqGuard refuses a message whose device_seq a pending message of its device holds, as the store's UNIQUE (device,
// device_seq) refuses it.
type seqGuard struct {
	clientsend.Store
}

// StoreClientMessage refuses msg with store.ErrClientMessageTaken when another pending message holds its device_seq,
// and stores it otherwise.
func (g seqGuard) StoreClientMessage(
	ctx context.Context,
	msg store.ClientMessage,
) (store.ClientMessage, bool, error) {
	pending, err := g.Store.PendingClientMessages(ctx)
	if err != nil {
		return store.ClientMessage{}, false, fmt.Errorf("list pending messages: %w", err)
	}
	for _, row := range pending {
		if row.Device == msg.Device && row.DeviceSeq == msg.DeviceSeq && row.ID != msg.ID {
			return store.ClientMessage{}, false, store.ErrClientMessageTaken
		}
	}
	return g.Store.StoreClientMessage(ctx, msg)
}

// env is the fakes a Sender is built over: a counting Store, a held-back Carrier, a registry with three devices and a
// fake queue.
type env struct {
	store    *clientsendtest.Store
	carrier  *clientsendtest.Carrier
	registry *clientinboxtest.Registry
	queue    *clientinboxtest.Queue
	told     chan string
}

// newEnv returns an env whose registry knows two of alice's devices, devA and devB, and one of bob's, devC.
func newEnv() *env {
	registry := clientinboxtest.NewRegistry()
	registry.SetDevice(&orreryv1.Device{Id: devA, User: alice})
	registry.SetDevice(&orreryv1.Device{Id: devB, User: alice})
	registry.SetDevice(&orreryv1.Device{Id: devC, User: bob})
	return &env{
		store:    clientsendtest.NewStore(),
		carrier:  clientsendtest.NewCarrier(),
		registry: registry,
		queue:    clientinboxtest.NewQueue(),
		told:     make(chan string, 64),
	}
}

// sender returns a Sender over the env's fakes, which the test closes when it ends.
func (e *env) sender(t *testing.T) *clientsend.Sender {
	t.Helper()
	return e.senderOver(t, tellingStore{Store: e.store, told: e.told})
}

// senderOver returns a Sender over st and the env's other fakes, which the test closes when it ends.
func (e *env) senderOver(t *testing.T, st clientsend.Store) *clientsend.Sender {
	t.Helper()
	s := clientsend.New(clientsend.Config{
		Store:    st,
		Registry: e.registry,
		Queue:    e.queue,
		Carrier:  e.carrier,
		Now:      fixedNow,
	})
	t.Cleanup(s.Close)
	return s
}

// aliceOn returns the caller of a request from alice's device.
func aliceOn(device string) clientinbox.Caller {
	return clientinbox.Caller{Login: alice, Device: device}
}

// say returns a say to session1, with id, sent as device_seq seq.
func say(id string, seq int64) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{
		Id:        id,
		DeviceSeq: seq,
		Body:      &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{Id: session1, Text: "hello"}},
	}
}

// send sends msg from c through s, and returns its receipt. It fails the test when the send is refused.
func send(
	t *testing.T,
	s *clientsend.Sender,
	c clientinbox.Caller,
	msg *orreryv1.ClientMessage,
) *orreryv1.MessageReceipt {
	t.Helper()
	resp, err := s.Part()(t.Context(), c, &orreryv1.InboxSendRequest{Message: msg})
	if err != nil {
		t.Fatalf("Send %s = %v, want an answer", msg.GetId(), err)
	}
	return resp.GetReceipt()
}

// sendErr sends msg from c through s, and returns the error the send is refused with.
func sendErr(
	t *testing.T,
	s *clientsend.Sender,
	c clientinbox.Caller,
	msg *orreryv1.ClientMessage,
) error {
	t.Helper()
	_, err := s.Part()(t.Context(), c, &orreryv1.InboxSendRequest{Message: msg})
	return err
}

// storedRow returns a client message of devA, as device_seq seq, of kind to target, stored as sent and told.
func storedRow(id string, seq int64, kind clientsend.Kind, target string) store.ClientMessage {
	return store.ClientMessage{
		ID:        id,
		Device:    devA,
		DeviceSeq: seq,
		Kind:      string(kind),
		Target:    target,
		Received:  fixedNow().Unix(),
		State:     "sent",
		StateAt:   fixedNow().Unix(),
		Told:      true,
	}
}

// carriesOf returns how many times the Carrier has carried the message id out.
func carriesOf(c *clientsendtest.Carrier, id string) int {
	n := 0
	for _, msg := range c.Calls() {
		if msg.ID == id {
			n++
		}
	}
	return n
}

// queuedOf renders the items queued so far as "device kind item", in queue order.
func queuedOf(q *clientinboxtest.Queue) []string {
	items := q.Items()
	out := make([]string, 0, len(items))
	for _, queued := range items {
		out = append(out, fmt.Sprintf("%s %s %s", queued.Item.Device, queued.Item.Kind, queued.Item.Item))
	}
	return out
}

func TestSendAnswersWhenStored(t *testing.T) {
	e := newEnv()
	e.carrier.SetQueued(sessionTarget, true)
	s := e.sender(t)

	receipt := send(t, s, aliceOn(devA), say("m1", 1))
	want := &orreryv1.MessageReceipt{
		Id:     "m1",
		State:  orreryv1.ReceiptState_RECEIPT_STATE_SENT,
		At:     fixedNow().Unix(),
		Queued: true,
	}
	if !proto.Equal(receipt, want) {
		t.Fatalf("Send answered %v, want %v", receipt, want)
	}
	if got := e.store.Writes("StoreClientMessage"); got != 1 {
		t.Fatalf("Send made %d store writes, want 1", got)
	}
	// The carry is out and held back: it waits on the test, and the answer did not.
	<-e.carrier.Entered("m1")
	if got := e.store.Writes("StoreClientMessage"); got != 1 {
		t.Fatalf("store writes while the carry is held = %d, want 1", got)
	}
}

func TestSendOrderPerTarget(t *testing.T) {
	e := newEnv()
	s := e.sender(t)
	send(t, s, aliceOn(devA), say("m1", 1))
	send(t, s, aliceOn(devA), say("m2", 2))

	<-e.carrier.Entered("m1")
	if got := len(e.carrier.Calls()); got != 1 {
		t.Fatalf("carries while m1 is held = %d, want 1: m2 waits for m1", got)
	}
	e.carrier.Release("m1")
	<-e.carrier.Entered("m2")
	e.carrier.Release("m2")
	s.Close()

	calls := e.carrier.Calls()
	order := make([]string, 0, len(calls))
	for _, msg := range calls {
		order = append(order, msg.ID)
	}
	if want := []string{"m1", "m2"}; !slices.Equal(order, want) {
		t.Fatalf("carried in order %v, want %v", order, want)
	}
}

func TestSendReceiptReachesSender(t *testing.T) {
	e := newEnv()
	e.carrier.SetOutcome("m1", clientsend.Outcome{
		State:  orreryv1.ReceiptState_RECEIPT_STATE_FAILED,
		Code:   "unavailable",
		Reason: "the host went away",
	})
	e.carrier.SetOutcome("m2", clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED})
	s := e.sender(t)
	send(t, s, aliceOn(devA), say("m1", 1))
	send(t, s, aliceOn(devB), say("m2", 1))

	e.carrier.Release("m1")
	e.carrier.Release("m2")
	for range 2 {
		<-e.told
	}

	got := queuedOf(e.queue)
	slices.Sort(got)
	if want := []string{"dev-a receipt m1", "dev-b receipt m2"}; !slices.Equal(got, want) {
		t.Fatalf("queued %v, want each receipt to its sending device alone: %v", got, want)
	}
	receipt, err := s.Receipt(t.Context(), "m1")
	if err != nil {
		t.Fatalf("Receipt(m1) = %v", err)
	}
	if receipt.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED || receipt.GetCode() != "unavailable" {
		t.Fatalf("Receipt(m1) = %v, want failed with code unavailable", receipt)
	}
}

func TestSendSurvivesRestart(t *testing.T) {
	e := newEnv()
	if _, _, err := e.store.StoreClientMessage(
		t.Context(),
		storedRow("m1", 1, clientsend.KindSay, sessionTarget),
	); err != nil {
		t.Fatalf("store m1 before the restart = %v", err)
	}
	s := e.sender(t)
	if got := len(e.carrier.Calls()); got != 0 {
		t.Fatalf("carries before Start = %d, want 0", got)
	}
	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("Start = %v", err)
	}
	<-e.carrier.Entered("m1")
	e.carrier.Release("m1")
	s.Close()
	if got := carriesOf(e.carrier, "m1"); got != 1 {
		t.Fatalf("carries of m1 after Start = %d, want 1", got)
	}
}

// kindCase names one of the four kinds, and set sets the body of a message of that kind.
type kindCase struct {
	name string
	set  func(*orreryv1.ClientMessage)
}

// fourKinds sets the body of a message of each of the four kinds.
func fourKinds() []kindCase {
	return []kindCase{
		{"say", func(m *orreryv1.ClientMessage) {
			m.Body = &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{Id: session1, Text: "hello"}}
		}},
		{"answer", func(m *orreryv1.ClientMessage) {
			m.Body = &orreryv1.ClientMessage_Answer{Answer: &orreryv1.AnswerRequest{
				Id: session1, RequestId: "r1", Answer: "yes",
			}}
		}},
		{"send_text", func(m *orreryv1.ClientMessage) {
			m.Body = &orreryv1.ClientMessage_SendText{SendText: &orreryv1.SendTextRequest{
				Pane: "%1", Text: "ls", Host: host1,
			}}
		}},
		{"send_keys", func(m *orreryv1.ClientMessage) {
			m.Body = &orreryv1.ClientMessage_SendKeys{SendKeys: &orreryv1.SendKeysRequest{
				Pane: "%1", Keys: []string{"Enter"}, Host: host1,
			}}
		}},
	}
}

// kindMessage returns the message of case c with id, sent as device_seq seq.
func kindMessage(c kindCase, id string, seq int64) *orreryv1.ClientMessage {
	msg := &orreryv1.ClientMessage{Id: id, DeviceSeq: seq}
	c.set(msg)
	return msg
}

func TestSendDedupesByID(t *testing.T) {
	e := newEnv()
	s := e.sender(t)
	for i, c := range fourKinds() {
		id := fmt.Sprintf("m-%d", i)
		e.carrier.SetOutcome(id, clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED})
		msg := kindMessage(c, id, int64(i+1))

		first := send(t, s, aliceOn(devA), msg)
		<-e.carrier.Entered(id)
		if repeat := send(t, s, aliceOn(devA), msg); !proto.Equal(repeat, first) {
			t.Fatalf("%s: repeat before delivery answered %v, want the stored %v", c.name, repeat, first)
		}
		e.carrier.Release(id)
		<-e.told
		if after := send(t, s, aliceOn(devA), msg); after.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
			t.Fatalf("%s: repeat after delivery answered %v, want delivered", c.name, after)
		}
	}
	s.Close()

	restarted := e.sender(t)
	if err := restarted.Start(t.Context()); err != nil {
		t.Fatalf("Start after the restart = %v", err)
	}
	for i, c := range fourKinds() {
		id := fmt.Sprintf("m-%d", i)
		again := send(t, restarted, aliceOn(devA), kindMessage(c, id, int64(i+1)))
		if again.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
			t.Fatalf("%s: repeat after a restart answered %v, want delivered", c.name, again)
		}
		if got := carriesOf(e.carrier, id); got != 1 {
			t.Fatalf("%s: carries of %s = %d, want 1", c.name, id, got)
		}
	}
}

func TestSendRefusesWithoutStoring(t *testing.T) {
	tests := []struct {
		name   string
		caller clientinbox.Caller
		msg    *orreryv1.ClientMessage
		code   connect.Code
		words  string
	}{
		{
			name:   "unregistered device",
			caller: aliceOn("dev-x"),
			msg:    say("m1", 1),
			code:   connect.CodeFailedPrecondition,
			words:  "Devices.Register",
		},
		{
			name:   "device of another login",
			caller: clientinbox.Caller{Login: alice, Device: devC},
			msg:    say("m1", 1),
			code:   connect.CodePermissionDenied,
		},
		{
			name:   "message with no body",
			caller: aliceOn(devA),
			msg:    &orreryv1.ClientMessage{Id: "m1", DeviceSeq: 1},
			code:   connect.CodeInvalidArgument,
		},
		{
			name:   "empty id",
			caller: aliceOn(devA),
			msg:    say("", 1),
			code:   connect.CodeInvalidArgument,
		},
		{
			name:   "device_seq below 1",
			caller: aliceOn(devA),
			msg:    say("m1", 0),
			code:   connect.CodeInvalidArgument,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv()
			s := e.sender(t)
			err := sendErr(t, s, tc.caller, tc.msg)
			if err == nil {
				t.Fatal("Send = nil, want a refusal")
			}
			if got := connect.CodeOf(err); got != tc.code {
				t.Fatalf("Send refused with %v, want %v", got, tc.code)
			}
			if tc.words != "" && !strings.Contains(err.Error(), tc.words) {
				t.Fatalf("Send refused with %q, want words %q", err, tc.words)
			}
			if got := e.store.Writes("StoreClientMessage"); got != 0 {
				t.Fatalf("refused Send made %d store writes, want 0", got)
			}
		})
	}
}

func TestSendRefusesIDHeldByAnotherDevice(t *testing.T) {
	e := newEnv()
	s := e.senderOver(t, idGuard{Store: tellingStore{Store: e.store, told: e.told}})
	send(t, s, aliceOn(devA), say("m1", 1))
	<-e.carrier.Entered("m1")

	err := sendErr(t, s, aliceOn(devB), say("m1", 1))
	if err == nil || connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("Send of m1 from another device = %v, want already_exists", err)
	}
	row, readErr := e.store.ClientMessage(t.Context(), "m1")
	if readErr != nil {
		t.Fatalf("read m1 = %v", readErr)
	}
	if row.Device != devA {
		t.Fatalf("m1 is held by %s, want %s", row.Device, devA)
	}
	if got := len(e.carrier.Calls()); got != 1 {
		t.Fatalf("carries after the refused Send = %d, want 1: the refused message is carried by nothing", got)
	}
}

func TestSendRefusesSeqHeldByAnotherMessage(t *testing.T) {
	e := newEnv()
	s := e.senderOver(t, seqGuard{Store: tellingStore{Store: e.store, told: e.told}})
	send(t, s, aliceOn(devA), say("m1", 1))
	<-e.carrier.Entered("m1")

	err := sendErr(t, s, aliceOn(devA), say("m2", 1))
	if err == nil || connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("Send of m2 with m1's device_seq = %v, want already_exists", err)
	}
	if got := e.store.Writes("StoreClientMessage"); got != 1 {
		t.Fatalf("store writes = %d, want 1: the refused m2 stores nothing", got)
	}
	if got := len(e.carrier.Calls()); got != 1 {
		t.Fatalf("carries after the refused Send = %d, want 1: the refused message is carried by nothing", got)
	}
}

// requireAlreadyExists fails the test unless err is already_exists, and its reason names the message id and the
// device_seq of the refused message.
func requireAlreadyExists(t *testing.T, err error, id string, seq int64) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("Send of %s = %v, want already_exists", id, err)
	}
	if words := fmt.Sprintf("%s with device_seq %d", id, seq); !strings.Contains(err.Error(), words) {
		t.Fatalf("Send of %s refused with %q, want its reason to name %q", id, err, words)
	}
}

// storedCount returns how many client messages the store holds.
func storedCount(t *testing.T, e *env) int {
	t.Helper()
	stored, err := e.store.PendingClientMessages(t.Context())
	if err != nil {
		t.Fatalf("list stored messages = %v", err)
	}
	return len(stored)
}

func TestSendTakenAnswersAlreadyExists(t *testing.T) {
	t.Run("id", func(t *testing.T) {
		e := newEnv()
		s := e.sender(t)
		send(t, s, aliceOn(devA), say("m1", 1))
		<-e.carrier.Entered("m1")

		err := sendErr(t, s, aliceOn(devB), say("m1", 1))
		requireAlreadyExists(t, err, "m1", 1)
		if got := storedCount(t, e); got != 1 {
			t.Fatalf("stored messages = %d, want 1: the refused Send of m1 stores nothing", got)
		}
	})
	t.Run("device_seq", func(t *testing.T) {
		e := newEnv()
		s := e.sender(t)
		send(t, s, aliceOn(devA), say("m1", 1))
		<-e.carrier.Entered("m1")

		err := sendErr(t, s, aliceOn(devA), say("m2", 1))
		requireAlreadyExists(t, err, "m2", 1)
		if got := storedCount(t, e); got != 1 {
			t.Fatalf("stored messages = %d, want 1: the refused Send of m2 stores nothing", got)
		}
	})
}

type receiptQueue = clientinboxtest.Queue

type heldReceiptQueue struct {
	*receiptQueue
	entered chan struct{}
	release chan struct{}
}

func (q heldReceiptQueue) Queue(
	ctx context.Context,
	device string,
	kind clientinbox.ItemKind,
	item string,
) (int64, error) {
	close(q.entered)
	<-q.release
	return q.receiptQueue.Queue(ctx, device, kind, item)
}

func TestSendDuringOtherTargetSettlement(t *testing.T) {
	e := newEnv()
	row := storedRow("m1", 1, clientsend.KindSendText, paneTarget)
	row.Work = 9
	row.Queued = true
	if _, _, err := e.store.StoreClientMessage(t.Context(), row); err != nil {
		t.Fatalf("store m1: %v", err)
	}
	q := heldReceiptQueue{e.queue, make(chan struct{}), make(chan struct{})}
	s := clientsend.New(clientsend.Config{
		Store: e.store, Registry: e.registry, Queue: q, Carrier: e.carrier, Now: fixedNow,
	})
	defer s.Close()
	settled := make(chan error, 1)
	go func() {
		settled <- s.Settled(t.Context(), row.Work, clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED})
	}()
	<-q.entered

	accepted := make(chan error, 1)
	go func() {
		resp, err := s.Part()(t.Context(), aliceOn(devA), &orreryv1.InboxSendRequest{Message: say("m2", 2)})
		if err == nil && resp.GetReceipt().GetState() != orreryv1.ReceiptState_RECEIPT_STATE_SENT {
			err = fmt.Errorf("got receipt %v, want sent", resp.GetReceipt())
		}
		accepted <- err
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case err := <-accepted:
		if err != nil {
			t.Errorf("Send m2: %v", err)
		}
	case <-guard:
		t.Error("Send to a session waited for a pane receipt to queue")
	}
	close(q.release)
	if err := <-settled; err != nil {
		t.Fatalf("Settled: %v", err)
	}
	// The id still identifies the original pane message even if the retry names a session.
	retry := send(t, s, aliceOn(devA), say(row.ID, 1))
	if retry.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED || !retry.GetQueued() {
		t.Fatalf("retry answered %v, want the original queued, delivered receipt", retry)
	}
	if got := queuedOf(e.queue); !slices.Equal(got, []string{"dev-a receipt m1"}) {
		t.Fatalf("queued %v, want only the pane receipt", got)
	}
}

func TestSendSettlesWork(t *testing.T) {
	e := newEnv()
	s := e.sender(t)
	row := storedRow("m1", 1, clientsend.KindSendText, paneTarget)
	row.Work = 9
	row.Queued = true
	if _, _, err := e.store.StoreClientMessage(t.Context(), row); err != nil {
		t.Fatalf("store m1 = %v", err)
	}

	if err := s.Settled(t.Context(), 9, clientsend.Outcome{
		State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED,
	}); err != nil {
		t.Fatalf("Settled = %v", err)
	}
	receipt, err := s.Receipt(t.Context(), "m1")
	if err != nil {
		t.Fatalf("Receipt(m1) = %v", err)
	}
	want := &orreryv1.MessageReceipt{
		Id:     "m1",
		State:  orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED,
		At:     fixedNow().Unix(),
		Queued: true,
	}
	if !proto.Equal(receipt, want) {
		t.Fatalf("Receipt(m1) = %v, want %v", receipt, want)
	}
	if got := queuedOf(e.queue); !slices.Equal(got, []string{"dev-a receipt m1"}) {
		t.Fatalf("queued %v, want the receipt to dev-a", got)
	}

	// A later outcome of the same Work changes nothing: the message has already changed.
	if err := s.Settled(t.Context(), 9, clientsend.Outcome{
		State:  orreryv1.ReceiptState_RECEIPT_STATE_FAILED,
		Code:   "internal",
		Reason: "late",
	}); err != nil {
		t.Fatalf("second Settled = %v", err)
	}
	if got := queuedOf(e.queue); len(got) != 1 {
		t.Fatalf("queued %v after the second outcome, want one receipt", got)
	}
}

func TestSendStartResumes(t *testing.T) {
	e := newEnv()
	begun := storedRow("m-begun", 1, clientsend.KindAnswer, sessionTarget)
	begun.Begun = true
	untold := storedRow("m-untold", 2, clientsend.KindSay, sessionTarget)
	untold.State = "delivered"
	untold.Told = false
	for _, row := range []store.ClientMessage{begun, untold} {
		if _, _, err := e.store.StoreClientMessage(t.Context(), row); err != nil {
			t.Fatalf("store %s = %v", row.ID, err)
		}
	}
	s := e.sender(t)

	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("Start = %v", err)
	}
	want := []string{"dev-a receipt m-untold", "dev-a receipt m-begun"}
	if got := queuedOf(e.queue); !slices.Equal(got, want) {
		t.Fatalf("queued %v, want %v: the untold receipt, then the begun message's", got, want)
	}
	receipt, err := s.Receipt(t.Context(), "m-begun")
	if err != nil {
		t.Fatalf("Receipt(m-begun) = %v", err)
	}
	if receipt.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED ||
		receipt.GetCode() != "aborted" || receipt.GetReason() != restartedWhy {
		t.Fatalf("Receipt(m-begun) = %v, want failed as aborted for the restart", receipt)
	}
	if got := len(e.carrier.Calls()); got != 0 {
		t.Fatalf("Start carried %d messages, want 0", got)
	}
}

func TestSendStartSettlesStoredResult(t *testing.T) {
	e := newEnv()
	okResult, err := proto.Marshal(&fleetv1.Result{Ok: true})
	if err != nil {
		t.Fatalf("marshal the ok result = %v", err)
	}
	failedResult, err := proto.Marshal(&fleetv1.Result{
		ResultCode: fleetv1.ResultCode_RESULT_CODE_UNAVAILABLE,
		Detail:     "the host went away",
	})
	if err != nil {
		t.Fatalf("marshal the failed result = %v", err)
	}
	okRow := storedRow("m-ok", 1, clientsend.KindSendText, paneTarget)
	okRow.Work = 5
	okRow.Result = okResult
	failedRow := storedRow("m-failed", 2, clientsend.KindSendText, paneTarget)
	failedRow.Work = 6
	failedRow.Result = failedResult
	for _, row := range []store.ClientMessage{okRow, failedRow} {
		if _, _, err := e.store.StoreClientMessage(t.Context(), row); err != nil {
			t.Fatalf("store %s = %v", row.ID, err)
		}
	}
	s := e.sender(t)

	if err := s.Start(t.Context()); err != nil {
		t.Fatalf("Start = %v", err)
	}
	want := []string{"dev-a receipt m-ok", "dev-a receipt m-failed"}
	if got := queuedOf(e.queue); !slices.Equal(got, want) {
		t.Fatalf("queued %v, want %v", got, want)
	}
	okReceipt, err := s.Receipt(t.Context(), "m-ok")
	if err != nil {
		t.Fatalf("Receipt(m-ok) = %v", err)
	}
	if okReceipt.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED {
		t.Fatalf("Receipt(m-ok) = %v, want delivered", okReceipt)
	}
	failedReceipt, err := s.Receipt(t.Context(), "m-failed")
	if err != nil {
		t.Fatalf("Receipt(m-failed) = %v", err)
	}
	if failedReceipt.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED ||
		failedReceipt.GetCode() != "unavailable" || failedReceipt.GetReason() != "the host went away" {
		t.Fatalf("Receipt(m-failed) = %v, want failed as unavailable with the detail", failedReceipt)
	}
	if got := len(e.carrier.Calls()); got != 0 {
		t.Fatalf("Start carried %d messages, want 0: a stored Result settles without a carry", got)
	}
}

func TestSendStartSettlesWithLiveCodes(t *testing.T) {
	tests := []struct {
		name string
		code fleetv1.ResultCode
		want string
	}{
		{"interrupted", fleetv1.ResultCode_RESULT_CODE_INTERRUPTED, "aborted"},
		{"failed_precondition", fleetv1.ResultCode_RESULT_CODE_FAILED_PRECONDITION, "failed_precondition"},
		{"unspecified", fleetv1.ResultCode_RESULT_CODE_UNSPECIFIED, "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			const detail = "the host refused the send"
			result := &fleetv1.Result{ResultCode: tc.code, Detail: detail}
			raw, err := proto.Marshal(result)
			if err != nil {
				t.Fatalf("marshal the result = %v", err)
			}
			e := newEnv()
			row := storedRow("m1", 1, clientsend.KindSendText, paneTarget)
			row.Work = 5
			row.Result = raw
			if _, _, err := e.store.StoreClientMessage(t.Context(), row); err != nil {
				t.Fatalf("store m1 = %v", err)
			}
			s := e.sender(t)

			if err := s.Start(t.Context()); err != nil {
				t.Fatalf("Start = %v", err)
			}
			receipt, err := s.Receipt(t.Context(), "m1")
			if err != nil {
				t.Fatalf("Receipt(m1) = %v", err)
			}
			if receipt.GetState() != orreryv1.ReceiptState_RECEIPT_STATE_FAILED ||
				receipt.GetCode() != tc.want || receipt.GetReason() != detail {
				t.Fatalf("Receipt(m1) = %v, want failed as %s with the detail", receipt, tc.want)
			}
			live := enginehost.ResultOutcome(result)
			if receipt.GetCode() != live.Code || receipt.GetReason() != live.Reason {
				t.Fatalf("restart settled m1 as %q %q, the live carry settles it as %q %q",
					receipt.GetCode(), receipt.GetReason(), live.Code, live.Reason)
			}
			if got := len(e.carrier.Calls()); got != 0 {
				t.Fatalf("Start carried %d messages, want 0: a stored Result settles without a carry", got)
			}
		})
	}
}

func TestSendServiceReconnect(t *testing.T) {
	e := newEnv()
	s := clientsend.New(clientsend.Config{
		Store:     tellingStore{Store: e.store, told: e.told},
		Registry:  e.registry,
		Queue:     e.queue,
		Carrier:   e.carrier,
		Now:       fixedNow,
		OwnerPeer: func(context.Context) bool { return true },
	})
	t.Cleanup(s.Close)
	m := say("book", 1)
	m.GetSay().Id = protocol.ServiceID("scheduler")
	e.carrier.SetOutcome(m.Id, clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED})
	send(t, s, aliceOn(devA), m)
	<-e.carrier.Entered(m.Id)
	e.carrier.Release(m.Id)
	<-e.told
	m.Composed++
	m.DeviceSeq++
	if retry := send(
		t,
		s,
		aliceOn(devA),
		m,
	); retry.State != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED ||
		carriesOf(e.carrier, m.Id) != 1 {
		t.Fatal(retry)
	}
	m.GetSay().Text = "different"
	if connect.CodeOf(sendErr(t, s, aliceOn(devA), m)) != connect.CodeAlreadyExists {
		t.Fatal("message body changed")
	}
}

type priorSessionStore struct {
	tellingStore
	id string
}

func (s priorSessionStore) EngineSession(_ context.Context, id string) (store.EngineRow, error) {
	if id != s.id {
		return store.EngineRow{}, store.ErrNoEngineSession
	}
	return store.EngineRow{ID: id, Kind: store.KindEngine}, nil
}

func TestSendPriorServicePrefix(t *testing.T) {
	e := newEnv()
	st := priorSessionStore{tellingStore: tellingStore{Store: e.store, told: e.told}, id: protocol.ServiceID("prior")}
	s := clientsend.New(
		clientsend.Config{Store: st, Registry: e.registry, Queue: e.queue, Carrier: e.carrier, Now: fixedNow},
	)
	t.Cleanup(s.Close)
	m := say("ordinary", 1)
	m.GetSay().Id = protocol.ServiceID("scheduler")
	if err := sendErr(t, s, aliceOn(devA), m); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("unowned service send: %v", err)
	}
	m.GetSay().Id = st.id
	e.carrier.SetOutcome(m.Id, clientsend.Outcome{State: orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED})
	send(t, s, aliceOn(devA), m)
	<-e.carrier.Entered(m.Id)
	e.carrier.Release(m.Id)
	<-e.told
	row, err := st.ClientMessage(t.Context(), m.Id)
	if err != nil || row.Kind != string(clientsend.KindSay) {
		t.Fatalf("ordinary send kind = %q, %v", row.Kind, err)
	}
	if retry := send(
		t,
		s,
		aliceOn(devA),
		m,
	); retry.State != orreryv1.ReceiptState_RECEIPT_STATE_DELIVERED ||
		carriesOf(e.carrier, m.Id) != 1 {
		t.Fatal(retry)
	}
}
