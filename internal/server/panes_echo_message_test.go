package server_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/conversation"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/server"
)

const (
	// echoMessageID is the id of the message the message test's phone send carries.
	echoMessageID = "synthetic client message id"
	// echoTerminalText is the text of a prompt the message test types in the terminal, with no send behind it.
	echoTerminalText = "synthetic terminal prompt"
)

// messageItem is an item a read must return in the message test: its text and the message id it carries.
type messageItem struct {
	text, message string
}

// assertMessageItems fails the test unless items hold the wants, in order, each with its text and its message id.
func assertMessageItems(t *testing.T, items []*orreryv1.ConversationItem, want ...messageItem) {
	t.Helper()
	got := make([]messageItem, 0, len(items))
	for _, item := range items {
		got = append(got, messageItem{text: item.GetText(), message: item.GetMessage()})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("items = %+v, want %+v", got, want)
	}
}

// messageSends returns the Sends reader of a node in the message test: it returns the sends it is given whose time is
// in [from, to], as the store's pane sends are read.
func messageSends(
	sends ...conversation.Send,
) func(ctx context.Context, pane string, from, to int64) ([]conversation.Send, error) {
	return func(_ context.Context, _ string, from, to int64) ([]conversation.Send, error) {
		var out []conversation.Send
		for _, send := range sends {
			if send.At >= from && send.At <= to {
				out = append(out, send)
			}
		}
		return out, nil
	}
}

// TestPanePromptItemCarriesMessage checks that a pane's prompt item echoing a send carries the id of the send's
// message, on WatchConversation and on Older, and that a prompt typed in the terminal, with no send behind it, carries
// none.
func TestPanePromptItemCarriesMessage(t *testing.T) {
	t.Parallel()
	tmux := newTmuxServer(t)
	path, starts := echoTranscript(t,
		echoPrompt(echoPhoneText, echoSendAt+5),
		echoReply(echoReplyOne, echoSendAt+6),
		echoPrompt(echoTerminalText, echoSendAt+9),
		echoReply(echoReplyTwo, echoSendAt+10),
	)
	pane := conversationPane(t, tmux, liveOptions(path))
	node := panesClient(t, hostPanesMux(server.HostPanesConfig{
		Tmux: tmux, Host: echoHost, NewTimer: echoNoTimer,
		Sends: messageSends(conversation.Send{
			Text: echoPhoneText, Client: sendClient, At: echoSendAt, Message: echoMessageID,
		}),
	}))

	t.Run("WatchConversation", func(t *testing.T) {
		t.Parallel()
		stream := openConversation(t, node, &orreryv1.WatchConversationRequest{Pane: pane})
		first := stream.next(t)
		if !first.GetReset_() {
			t.Fatal("first delta is not a reset, want the reset that holds the whole conversation")
		}
		assertMessageItems(t, first.GetItems(),
			messageItem{echoPhoneText, echoMessageID},
			messageItem{echoReplyOne, ""},
			messageItem{echoTerminalText, ""},
			messageItem{echoReplyTwo, ""},
		)
	})

	t.Run("Older", func(t *testing.T) {
		t.Parallel()
		older, err := node.Older(t.Context(), connect.NewRequest(&orreryv1.OlderRequest{
			Pane: pane, Transcript: filepath.Base(path), Before: starts[3], Limit: 5,
		}))
		if err != nil {
			t.Fatalf("Panes.Older: %v", err)
		}
		assertMessageItems(t, older.Msg.GetItems(),
			messageItem{echoPhoneText, echoMessageID},
			messageItem{echoReplyOne, ""},
			messageItem{echoTerminalText, ""},
		)
	})
}
