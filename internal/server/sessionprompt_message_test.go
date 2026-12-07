package server_test

import (
	"database/sql"
	"math"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The prompt ids the message test sends to eventEngine. messagePrompt is the id of a client message of kind say to
// eventEngine. sayPrompt is a prompt Control.Say sent under an id no client message holds. elsewherePrompt is the id of
// a client message of kind say to another session, which is no message of eventEngine.
const (
	messagePrompt   = "msg-say-1"
	sayPrompt       = "say-prompt-1"
	elsewherePrompt = "msg-elsewhere-1"
)

// clientMessage is one row of client_messages the message test writes: a message of kind to target, under id.
type clientMessage struct {
	id, kind, target string
}

// insertClientMessages writes the rows of messages to client_messages of the store file at path, through a connection
// of the test's own, as the client inbox writes them. Each row takes the next device seq from 1.
func insertClientMessages(t *testing.T, path string, messages ...clientMessage) {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store connection: %v", err)
		}
	})
	for n, m := range messages {
		query := `INSERT INTO client_messages (id, device, device_seq, kind, target, body, received, state, ` +
			`state_at, code, reason, work) VALUES (?, 'device-1', ?, ?, ?, x'', ?, 'sent', ?, '', '', NULL)`
		if _, err := db.ExecContext(t.Context(), query,
			m.id, n+1, m.kind, m.target, eventAt, eventAt,
		); err != nil {
			t.Fatalf("insert client message %s: %v", m.id, err)
		}
	}
}

// TestSessionPromptItemCarriesMessage sends eventEngine three prompts: one under the id of a client message of kind say
// to it, one under a Control.Say prompt id that no client message holds, and one under the id of a say to another
// session. WatchConversation and Older both show the prompt item of the client message with its id as its message, and
// the other two prompt items with an empty message.
func TestSessionPromptItemCarriesMessage(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	applyEngineOps(t, s,
		store.EnginePrompt{ID: eventEngine, Text: "fix the bug", PromptID: messagePrompt, Sender: store.PromptSenderOwner},
		store.EnginePrompt{ID: eventEngine, Text: "check it", PromptID: sayPrompt, Sender: store.PromptSenderOwner},
		store.EnginePrompt{
			ID: eventEngine, Text: "elsewhere", PromptID: elsewherePrompt, Sender: store.PromptSenderOwner,
		},
	)
	insertClientMessages(t, path,
		clientMessage{id: messagePrompt, kind: "say", target: eventEngine},
		clientMessage{id: elsewherePrompt, kind: "say", target: "engine-2"},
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
