package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The synthetic values of the send tests: the device and its login, the controller's name, a second host that no node
// serves, the pane of that host, the epic the answer goes to, the ids of the three messages and the stamp of the epic.
const (
	sendLogin       = "send-owner"
	sendDevice      = "send-device"
	sendHost        = "send-host"
	sendPaneHost    = "send-pane-host"
	sendPane        = "%7"
	sendRepo        = "/work/send-repo"
	sendEpic        = "send-repo-0a1b2c3/answer-test"
	sendStamp       = 1700000300
	sayMessageID    = "send-say"
	epicMessageID   = "send-epic-answer"
	paneMessageID   = "send-pane"
	sendStateSent   = "sent"
	sendDelivered   = "delivered"
	sendStartPrompt = "send start"
	sendSignals     = 4
	sendHistoryMax  = 1000
)

// sendFixture is what the runs of a send test share: the store's path and getenv, the device registry and queue, the
// channel the Keeper signals each SendMessage on, and the relay that settles pane messages.
type sendFixture struct {
	path     string
	getenv   func(string) string
	registry *clientinboxtest.Registry
	queue    *clientinboxtest.Queue
	sent     chan struct{}
	settled  *clientSettledRelay
}

// newSendFixture returns the fixture of a send test over the store at path, with the test's device registered to its
// login.
func newSendFixture(path string, getenv func(string) string) sendFixture {
	registry := clientinboxtest.NewRegistry()
	// A web device, whose client name the pane sends record: a pane send names its client, which may not be empty.
	registry.SetDevice(&orreryv1.Device{Id: sendDevice, User: sendLogin, Kind: orreryv1.DeviceKind_DEVICE_KIND_WEB})
	return sendFixture{
		path:     path,
		getenv:   getenv,
		registry: registry,
		queue:    clientinboxtest.NewQueue(),
		sent:     make(chan struct{}, sendSignals),
		settled:  &clientSettledRelay{},
	}
}

// sendKeeper is the Keeper a send test gives the host: the fleetctl Keeper, which signals on sent each SendMessage it
// answers, so a test waits for the carry of a pane message rather than for time to pass.
type sendKeeper struct {
	*fleetctl.Keeper
	sent chan<- struct{}
}

// SendMessage queues the pane message's Work through the Keeper, then signals on sent.
func (k sendKeeper) SendMessage(
	ctx context.Context, message, client, host string, work *fleetv1.Work,
) (int64, bool, error) {
	id, open, err := k.Keeper.SendMessage(ctx, message, client, host, work)
	k.sent <- struct{}{}
	return id, open, err
}

// startSendHost starts a --sessions host over st for one run of a send test, and returns it with the stop that ends it,
// once. Its node runs on the controller's name, sendHost, and answers the sessions' work. The Keeper also lists
// sendPaneHost with no node, so the pane messages to it stay queued. The stop ends the host before the node, since the
// host's shutdown calls the node.
func startSendHost(t *testing.T, st *store.Store, fx sendFixture) (*sessionHost, func()) {
	t.Helper()
	opts := options{
		socket:           filepath.Join(filepath.Dir(fx.path), "orreryd.sock"),
		claude:           eventWakeClaude(t),
		sessionShell:     eventWakeShell(t),
		callerEventTimer: neverFiringTimer,
		clients:          fx.registry,
		clientQueue:      fx.queue,
		clientSettled:    fx.settled,
	}
	keeper := newTestKeeper(st, []string{sendHost, sendPaneHost}, routingNow, idleClock{}.After)
	reportHeartbeat(t, keeper, sendHost)
	stopNode := runAgentOn(t, keeper, sendHost,
		newNodeAgent(t, opts.sessionShell, opts.claude, opts.holderScope, fx.getenv))
	opts.fleet = &enginehost.Fleet{
		Router: &recordingRouter{}, Keeper: sendKeeper{Keeper: keeper, sent: fx.sent}, Work: keeper,
	}
	host, err := startSessions(t.Context(), opts, sendHost, st, nil, slog.New(slog.DiscardHandler), fx.getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	stop := sync.OnceFunc(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
		stopNode()
	})
	t.Cleanup(stop)
	return host, stop
}

// startSendSession starts a session on host with a first prompt of its own, which carries no prompt id, so the
// session's prompts are that one and then the say a session message sends.
func startSendSession(t *testing.T, host *sessionHost) string {
	t.Helper()
	id, err := host.manager.Start(t.Context(), enginehost.StartRequest{Dir: t.TempDir(), Prompt: sendStartPrompt})
	if err != nil {
		t.Fatalf("start session: %v", err)
	}
	return id
}

// createSendEpic stores the epic the epic answer goes to. Its phase is stopped, so the flow does not drive it.
func createSendEpic(t *testing.T, st *store.Store) {
	t.Helper()
	created := time.Unix(sendStamp, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: sendEpic, Repository: sendRepo, Title: "Synthetic send title", Phase: store.PhaseStopped,
		Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
}

// sayClientMessage returns a say to session, the first message of the test, with device sequence number 1.
func sayClientMessage(session string) *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: sayMessageID, DeviceSeq: 1, Body: &orreryv1.ClientMessage_Say{
		Say: &orreryv1.SayRequest{Id: session, Text: "send say"},
	}}
}

// epicClientMessage returns a note answering sendEpic, with device sequence number 2.
func epicClientMessage() *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: epicMessageID, DeviceSeq: 2, Body: &orreryv1.ClientMessage_EpicAnswer{
		EpicAnswer: &orreryv1.EpicsAnswerRequest{EpicId: sendEpic, Text: "send note"},
	}}
}

// paneClientMessage returns a send text to sendPane of sendPaneHost, with device sequence number 3.
func paneClientMessage() *orreryv1.ClientMessage {
	return &orreryv1.ClientMessage{Id: paneMessageID, DeviceSeq: 3, Body: &orreryv1.ClientMessage_SendText{
		SendText: &orreryv1.SendTextRequest{Host: sendPaneHost, Pane: sendPane, Text: "send text"},
	}}
}

// sendMessage sends msg as the test's device through handlers, and returns the receipt the send answers.
func sendMessage(
	t *testing.T, handlers *clientinbox.SessionsSide, msg *orreryv1.ClientMessage,
) *orreryv1.MessageReceipt {
	t.Helper()
	resp, err := handlers.Send(t.Context(), connect.NewRequest(&enginev1.InboxSendRequest{
		Login: sendLogin, Device: sendDevice, Request: &orreryv1.InboxSendRequest{Message: msg},
	}))
	if err != nil {
		t.Fatalf("send %s: %v", msg.GetId(), err)
	}
	return resp.Msg.GetResponse().GetReceipt()
}

// storedReceipt returns the receipt the client sender of host stores for the message id.
func storedReceipt(t *testing.T, host *sessionHost, id string) *orreryv1.MessageReceipt {
	t.Helper()
	receipt, err := host.clientSender.Receipt(t.Context(), id)
	if err != nil {
		t.Fatalf("stored receipt of %s: %v", id, err)
	}
	return receipt
}

// sendAgain sends msg again through host, and checks that the receipt it answers is the stored receipt of its id. The
// stored receipt is read before and after the send, and the answer must be one of the two, since a carry may change the
// stored state between the reads.
func sendAgain(t *testing.T, host *sessionHost, msg *orreryv1.ClientMessage) {
	t.Helper()
	before := storedReceipt(t, host, msg.GetId())
	got := sendMessage(t, host.clientHandlers.Sessions(), msg)
	after := storedReceipt(t, host, msg.GetId())
	if !proto.Equal(got, before) && !proto.Equal(got, after) {
		t.Fatalf("send %s again answered %v, want the stored receipt %v or %v", msg.GetId(), got, before, after)
	}
}

// awaitSettled waits until the stored state of the message id is no longer sent, and returns that state.
func awaitSettled(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	waittest.Until(t, nil, fmt.Sprintf("message %s is settled", id), func() bool {
		msg, err := st.ClientMessage(t.Context(), id)
		return err == nil && msg.State != sendStateSent
	})
	msg, err := st.ClientMessage(t.Context(), id)
	if err != nil {
		t.Fatalf("read message %s: %v", id, err)
	}
	return msg.State
}

// sayPrompts returns the prompt ids of the engine_prompt events that session holds in the store at path, in event
// order.
func sayPrompts(t *testing.T, path, session string) []string {
	t.Helper()
	history, err := store.NewReader(path).EngineHistory(t.Context(), session, 0, sendHistoryMax)
	if err != nil {
		t.Fatalf("history of session %s: %v", session, err)
	}
	var ids []string
	for _, event := range history.Events {
		if event.Kind != store.EventEnginePrompt {
			continue
		}
		var prompt struct {
			PromptID string `json:"promptId"`
		}
		if err := json.Unmarshal([]byte(event.Payload), &prompt); err != nil {
			t.Fatalf("engine_prompt payload %q: %v", event.Payload, err)
		}
		ids = append(ids, prompt.PromptID)
	}
	return ids
}

// paneWorks returns the host Works that the store holds for the sends to sendPaneHost.
func paneWorks(t *testing.T, st *store.Store) []store.InboxItem {
	t.Helper()
	items, err := st.InboxItemsOfKind(t.Context(), sendPaneHost, fleetv1.WorkKind_WORK_KIND_SEND_TEXT)
	if err != nil {
		t.Fatalf("host work of %s: %v", sendPaneHost, err)
	}
	return items
}

// requireOneWork checks that the store holds the one Work of the pane message, and that the message names it.
func requireOneWork(t *testing.T, st *store.Store) int64 {
	t.Helper()
	items := paneWorks(t, st)
	if len(items) != 1 {
		t.Fatalf("host work of %s holds %d send texts, want the one pane message's", sendPaneHost, len(items))
	}
	msg, err := st.ClientMessage(t.Context(), paneMessageID)
	if err != nil {
		t.Fatalf("read the pane message: %v", err)
	}
	if msg.Work != items[0].ID {
		t.Fatalf("pane message names work %d, want its work %d", msg.Work, items[0].ID)
	}
	return items[0].ID
}

// TestSendDedupesByIDThroughOrreryd checks that Inbox.Send carries each client message out once, by its id, through
// the wiring of a --sessions orreryd. Through the handlers of the host, it sends a session message, an epic answer and
// a pane message from a registered device. Each is sent again right after it is sent, again once it is delivered, and
// again after orreryd restarts over the same state directory, and each repeat answers the stored receipt. The session
// holds exactly one engine_prompt event carrying the say's id, and the pane message makes one host Work however often
// it is sent. The test's Keeper has no PaneResult hook, so the pane message's Result is handed to the relay that the
// hook would call.
func TestSendDedupesByIDThroughOrreryd(t *testing.T) {
	t.Parallel()
	st, getenv, path := openEventWakeStore(t)
	fx := newSendFixture(path, getenv)
	host, stop := startSendHost(t, st, fx)
	session := startSendSession(t, host)
	createSendEpic(t, st)
	handlers := host.clientHandlers.Sessions()

	say := sayClientMessage(session)
	sendMessage(t, handlers, say)
	sendAgain(t, host, say)
	if state := awaitSettled(t, st, say.GetId()); state != sendDelivered {
		t.Fatalf("session message is %s, want delivered", state)
	}
	sendAgain(t, host, say)

	epic := epicClientMessage()
	sendMessage(t, handlers, epic)
	sendAgain(t, host, epic)
	if state := awaitSettled(t, st, epic.GetId()); state != sendDelivered {
		t.Fatalf("epic answer is %s, want delivered", state)
	}
	sendAgain(t, host, epic)

	pane := paneClientMessage()
	sendMessage(t, handlers, pane)
	// The pane message's Work is queued once SendMessage has answered, which the Keeper signals.
	<-fx.sent
	sendAgain(t, host, pane)
	requireOneWork(t, st)
	t.Logf("before the restart: say and epic answer delivered, pane message queued and sent")

	stop()
	st = reopenPaneStore(t, st, path)
	host, stop = startSendHost(t, st, fx)
	// The restart carries the pane message out again, since its Work has not settled. The Keeper answers with the Work
	// it queued.
	<-fx.sent
	t.Logf("after the restart: the pane message is carried again and answers its existing Work")

	sendAgain(t, host, say)
	sendAgain(t, host, epic)
	sendAgain(t, host, pane)
	workID := requireOneWork(t, st)

	// The host answers the pane message's Work ok, as the Keeper's PaneResult hook reports it to the relay.
	if err := fx.settled.settle(t.Context(), workID, &fleetv1.Result{Ok: true}); err != nil {
		t.Fatalf("settle the pane message: %v", err)
	}
	if state := awaitSettled(t, st, pane.GetId()); state != sendDelivered {
		t.Fatalf("pane message is %s, want delivered", state)
	}
	sendAgain(t, host, pane)
	t.Logf("after the pane message's Result: the pane message is delivered and answers its stored receipt")

	// The session's prompts are its first prompt, which carries no id, and the say, which carries its message's id.
	if got, want := sayPrompts(t, path, session), []string{"", say.GetId()}; !slices.Equal(got, want) {
		t.Fatalf("session engine prompt ids = %q, want %q", got, want)
	}
	requireOneWork(t, st)
	stop()
}

// TestClientSendWired checks that a --sessions orreryd with no store answers Inbox.Send, and the conversation acks of
// Inbox.Ack, on its session socket as unavailable: no store means no client sender and no client inbox handlers, so no
// part is set for either call.
func TestClientSendWired(t *testing.T) {
	t.Parallel()
	env := map[string]string{"XDG_STATE_HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir()}
	getenv := func(key string) string { return env[key] }
	opts := options{
		socket:       filepath.Join(t.TempDir(), "orreryd.sock"),
		claude:       eventWakeClaude(t),
		sessionShell: eventWakeShell(t),
	}
	host, err := startSessions(t.Context(), opts, sendHost, nil, nil, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})

	if host.clientSender != nil || host.clientHandlers != nil {
		t.Fatalf("with no store, client sender = %v and client handlers = %v, want neither", host.clientSender,
			host.clientHandlers)
	}
	_, inbox := inboxClients(t, protocol.SessionSocketPath(opts.socket))
	_, err = inbox.Send(t.Context(), connect.NewRequest(&enginev1.InboxSendRequest{
		Login: sendLogin, Device: sendDevice,
		Request: &orreryv1.InboxSendRequest{Message: sayClientMessage("")},
	}))
	requireUnavailable(t, "Inbox.Send", err)
	_, err = inbox.Ack(t.Context(), connect.NewRequest(&enginev1.InboxAckRequest{
		Login: sendLogin, Device: sendDevice,
		Request: &orreryv1.InboxAckRequest{Conversations: []*orreryv1.ConversationAck{
			{Session: "send-session", Transcript: "send-transcript", Seq: 1},
		}},
	}))
	requireUnavailable(t, "Inbox.Ack conversations", err)
}

// requireUnavailable checks that err is the unavailable answer a session socket with no client inbox gives.
func requireUnavailable(t *testing.T, what string, err error) {
	t.Helper()
	if code := connect.CodeOf(err); code != connect.CodeUnavailable {
		t.Fatalf("%s answered %v, want unavailable", what, err)
	}
}
