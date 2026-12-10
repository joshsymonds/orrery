package server_test

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientinbox/clientinboxtest"
	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/clientsend/clientsendtest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The prompt ids the say test records on eventEngine. messagePrompt is the id of a say the device sends to eventEngine.
// sayPrompt is a Control.Say prompt id that no client message holds. elsewherePrompt is the id of a say the device sends
// to elsewhereEngine, which is no message of eventEngine. sayDevice is the registered device that sends the says.
const (
	messagePrompt   = "msg-say-1"
	sayPrompt       = "say-prompt-1"
	elsewherePrompt = "msg-elsewhere-1"
	elsewhereEngine = "engine-2"
	sayDevice       = "device-1"
)

// saySender returns a clientsend.Sender over s, whose registry knows sayDevice as allowedLogin's, and which closes at
// cleanup. Its Carrier holds each carry until the sender closes, so the says are stored and never carried.
func saySender(t *testing.T, s *store.Store) *clientsend.Sender {
	t.Helper()
	registry := clientinboxtest.NewRegistry()
	registry.SetDevice(&orreryv1.Device{Id: sayDevice, User: allowedLogin})
	sender := clientsend.New(clientsend.Config{
		Store:    s,
		Registry: registry,
		Queue:    clientinboxtest.NewQueue(),
		Carrier:  clientsendtest.NewCarrier(),
		Now:      func() time.Time { return time.Unix(eventAt, 0) },
	})
	t.Cleanup(sender.Close)
	return sender
}

// sendSay sends a say with id to session from sayDevice, as device_seq seq, through the sender's Inbox.Send part. It
// fails the test when the send is refused.
func sendSay(t *testing.T, sender *clientsend.Sender, id, session string, seq int64) {
	t.Helper()
	msg := &orreryv1.ClientMessage{
		Id:        id,
		DeviceSeq: seq,
		Body:      &orreryv1.ClientMessage_Say{Say: &orreryv1.SayRequest{Id: session, Text: "hello"}},
	}
	caller := clientinbox.Caller{Login: allowedLogin, Device: sayDevice}
	if _, err := sender.Part()(t.Context(), caller, &orreryv1.InboxSendRequest{Message: msg}); err != nil {
		t.Fatalf("Send %s to %s: %v", id, session, err)
	}
}

// TestSessionSayPromptCarriesMessage sends a say to eventEngine and a say to elsewhereEngine through the client inbox,
// then records three owner prompts on eventEngine: one under the id of the say to eventEngine, one under a Control.Say
// prompt id that no client message holds, and one under the id of the say to elsewhereEngine. WatchConversation and
// Older both show the first prompt item with its id as its message, and the other two prompt items with an empty
// message.
func TestSessionSayPromptCarriesMessage(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	sender := saySender(t, s)
	sendSay(t, sender, messagePrompt, eventEngine, 1)
	sendSay(t, sender, elsewherePrompt, elsewhereEngine, 2)
	prompt := func(text, promptID string) store.EngineOp {
		return store.EnginePrompt{ID: eventEngine, Text: text, PromptID: promptID, Sender: store.PromptSenderOwner}
	}
	applyEngineOps(t, s,
		prompt("fix the bug", messagePrompt),
		prompt("check it", sayPrompt),
		prompt("elsewhere", elsewherePrompt),
	)
	want := []*orreryv1.ConversationItem{
		{
			Kind: "prompt", Time: eventAt, Text: "fix the bug", Sender: store.PromptSenderOwner,
			PromptId: messagePrompt, Message: messagePrompt,
		},
		// The Control.Say prompt, which no client message made, carries no message.
		{Kind: "prompt", Time: eventAt, Text: "check it", Sender: store.PromptSenderOwner, PromptId: sayPrompt},
		// The say to another session is no message of eventEngine, so its prompt carries no message either.
		{Kind: "prompt", Time: eventAt, Text: "elsewhere", Sender: store.PromptSenderOwner, PromptId: elsewherePrompt},
	}
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	t.Run("WatchConversation", func(t *testing.T) {
		t.Parallel()
		stream := openSessionStream(t, client, sessionReq(eventEngine, 0, 10))
		if got := stream.next(t).GetItems(); !sameItems(got, want) {
			t.Fatalf("WatchConversation items = %v, want %v", got, want)
		}
	})

	t.Run("Older", func(t *testing.T) {
		t.Parallel()
		resp, err := client.Older(t.Context(), connect.NewRequest(&orreryv1.SessionsOlderRequest{
			Id: eventEngine, Before: math.MaxInt64, Limit: 10,
		}))
		if err != nil {
			t.Fatalf("Older: %v", err)
		}
		if got := resp.Msg.GetItems(); !sameItems(got, want) {
			t.Fatalf("Older items = %v, want %v", got, want)
		}
	})
}
