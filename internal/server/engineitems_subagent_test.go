package server_test

import (
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// subAgentParent is the tool use id of the Agent call whose sub-agent lines the sub-agent tests write.
const subAgentParent = "toolu_agent"

// writeSubAgentLines writes eventEngine's conversation after addEngine: the owner's prompt, a reply, the Agent call
// subAgentParent, the sub-agent's lines, the Agent's result, and a reply after it. The sub-agent's lines are an Edit call
// toolu_inner and its result, which adds 3 lines and removes 1, and a text block and a thinking block that make no item.
// It returns the items the conversation shows, oldest first.
func writeSubAgentLines(t *testing.T, s *store.Store) []*orreryv1.ConversationItem {
	t.Helper()
	applyEngineOps(t, s,
		store.EnginePrompt{ID: eventEngine, Text: "survey the build"},
		store.EngineBlock{ID: eventEngine, Kind: "text", Role: "assistant", MessageID: "msg-1", Text: "Delegating."},
		store.EngineBlock{
			ID: eventEngine, Kind: "tool_call", Role: "assistant", MessageID: "msg-1", ToolUseID: subAgentParent,
			Name: "Agent", Input: `{"description":"survey the build"}`,
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "tool_call", Role: "assistant", MessageID: "msg-2", ParentToolUseID: subAgentParent,
			ToolUseID: "toolu_inner", Name: "Edit", Input: `{"file_path":"/x/a.go"}`,
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "thinking", Role: "assistant", MessageID: "msg-2", ParentToolUseID: subAgentParent,
			Text: "hmm",
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "text", Role: "assistant", MessageID: "msg-2", ParentToolUseID: subAgentParent,
			Text: "inner words",
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "tool_result", Role: "user", MessageID: "msg-3", ParentToolUseID: subAgentParent,
			ToolUseID: "toolu_inner", Content: "edited", Added: 3, Removed: 1,
		},
		store.EngineBlock{
			ID: eventEngine, Kind: "tool_result", Role: "user", MessageID: "msg-4", ToolUseID: subAgentParent,
			Content: "surveyed",
		},
		store.EngineBlock{ID: eventEngine, Kind: "text", Role: "assistant", MessageID: "msg-5", Text: "Done."},
	)
	return []*orreryv1.ConversationItem{
		{Kind: "prompt", Time: eventAt, Text: "survey the build"},
		{Kind: "reply", Time: eventAt, Text: "Delegating."},
		{Kind: "tool", Time: eventAt, Tool: "Agent", Input: "survey the build", Id: subAgentParent},
		{Kind: "tool", Time: eventAt, Tool: "Edit", Input: "/x/a.go", Id: "toolu_inner", Parent: subAgentParent},
		{
			Kind: "result", Time: eventAt, Id: "toolu_inner", Text: "edited", Added: 3, Removed: 1,
			Parent: subAgentParent,
		},
		{Kind: "result", Time: eventAt, Id: subAgentParent, Text: "surveyed"},
		{Kind: "reply", Time: eventAt, Text: "Done."},
	}
}

// TestSubAgentLinesStreamServesInnerToolLinesWithTheirParent checks that WatchConversation's reset delta holds the
// sub-agent's tool call and result with the Agent call's tool use id as their parent, holds no item for the sub-agent's
// text and thinking, and holds the conversation's own items with an empty parent.
func TestSubAgentLinesStreamServesInnerToolLinesWithTheirParent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	want := writeSubAgentLines(t, s)
	client := sessionsWatchClient(t, sessionsHandler(t, store.NewReader(path), nil, nil, 0))

	reset := openSessionStream(t, client, sessionReq(eventEngine, 0, 30)).next(t)
	if !reset.GetReset_() || !sameItems(reset.GetItems(), want) {
		t.Fatalf("reset items = %v, want %v", reset.GetItems(), want)
	}
}

// TestSubAgentLinesOlderServesInnerToolLinesWithTheirParent checks that Sessions.Older's page holds the same items as
// the stream's reset: the sub-agent's tool call and result with the Agent call's tool use id as their parent, no item for
// the sub-agent's text and thinking, and the conversation's own items with an empty parent.
func TestSubAgentLinesOlderServesInnerToolLinesWithTheirParent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openEventStore(t, path)
	addEngine(t, s)
	want := writeSubAgentLines(t, s)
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
