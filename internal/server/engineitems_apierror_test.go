package server_test

import (
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// rateLimitText is the text Claude Code gives the block of a message the API refused for the account's rate limit.
const rateLimitText = "API Error: Request rejected (429) · This request would exceed your account's rate limit."

// writeAPIErrorLines writes eventEngine's conversation after addEngine: the owner's prompt, the Agent call
// subAgentParent, a sub-agent's text block whose message the API refused, and the conversation's own reply refused the
// same way. It returns the items the conversation shows, oldest first.
func writeAPIErrorLines(t *testing.T, s *store.Store) []*orreryv1.ConversationItem {
	t.Helper()
	applyEngineOps(t, s,
		store.EnginePrompt{ID: eventEngine, Text: "survey the build"},
		store.EngineBlock{
			ID: eventEngine, Kind: "tool_call", Role: "assistant", MessageID: "msg-1", ToolUseID: subAgentParent,
			Name: "Agent", Input: `{"description":"survey the build"}`,
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "text", Role: "assistant", MessageID: "msg-2", ParentToolUseID: subAgentParent,
			Text: rateLimitText, APIError: "rate_limit",
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "text", Role: "assistant", MessageID: "msg-3", Text: rateLimitText,
			APIError: "rate_limit",
		},
	)
	return []*orreryv1.ConversationItem{
		{Kind: "prompt", Time: eventAt, Text: "survey the build"},
		{Kind: "tool", Time: eventAt, Tool: "Agent", Input: "survey the build", Id: subAgentParent},
		{Kind: "reply", Time: eventAt, Text: rateLimitText},
	}
}

// TestAPIErrorBlocksStreamTheirConversation checks that a conversation holding blocks whose message carries an API
// error, as a rate-limited sub-agent's does, still streams: its reset holds the conversation's items.
func TestAPIErrorBlocksStreamTheirConversation(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	want := writeAPIErrorLines(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	reset := openSessionStream(t, client, sessionReq(eventEngine, 0, 30)).next(t)
	if !reset.GetReset_() || !sameItems(reset.GetItems(), want) {
		t.Fatalf("reset items = %v, want %v", reset.GetItems(), want)
	}
}

// TestAPIErrorBlocksPageOlder checks that Sessions.Older reads a page holding blocks whose message carries an API error.
func TestAPIErrorBlocksPageOlder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	want := writeAPIErrorLines(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	resp, err := client.Older(t.Context(), connect.NewRequest(&orreryv1.SessionsOlderRequest{
		Id: eventEngine, Before: 1000,
	}))
	if err != nil {
		t.Fatalf("Older: %v", err)
	}
	if !sameItems(resp.Msg.GetItems(), want) || resp.Msg.GetMore() {
		t.Fatalf("page items = %v, want %v with no more", resp.Msg.GetItems(), want)
	}
}
