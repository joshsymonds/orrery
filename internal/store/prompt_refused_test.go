package store

import (
	"context"
	"testing"
)

// A session whose only block is the refusal of its prompt did no work.
func TestPromptRefusedStepWorkedFalseForRefusalOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineBlock{ID: "s1", Kind: "text", Role: "assistant", MessageID: "msg_refused", Text: "Prompt is too long",
			APIError: "invalid_request"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine refusal: %v", err)
	}

	worked, err := s.StepWorked(ctx, "s1")
	if err != nil {
		t.Fatalf("StepWorked: %v", err)
	}
	if worked {
		t.Fatal("StepWorked after the refusal only: got true, want false")
	}
}

// A tool call stored after the refusal makes the session worked.
func TestPromptRefusedStepWorkedTrueAfterToolCall(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineBlock{ID: "s1", Kind: "text", Role: "assistant", MessageID: "msg_refused", Text: "Prompt is too long",
			APIError: "invalid_request"},
		EngineBlock{ID: "s1", Kind: "tool_call", Role: "assistant", MessageID: "msg_tool", ToolUseID: "tu1",
			Name: "Bash", Input: `{"command":"go test ./..."}`},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine tool call: %v", err)
	}

	worked, err := s.StepWorked(ctx, "s1")
	if err != nil {
		t.Fatalf("StepWorked: %v", err)
	}
	if !worked {
		t.Fatal("StepWorked after a tool call: got false, want true")
	}
}

// A plain assistant text block without an API error makes the session worked, even after a refusal.
func TestPromptRefusedStepWorkedTrueAfterPlainAssistantText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineBlock{ID: "s1", Kind: "text", Role: "assistant", MessageID: "msg_refused", Text: "Prompt is too long",
			APIError: "invalid_request"},
		EngineBlock{ID: "s1", Kind: "text", Role: "assistant", MessageID: "msg_plain", Text: "I read the file"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine plain text: %v", err)
	}

	worked, err := s.StepWorked(ctx, "s1")
	if err != nil {
		t.Fatalf("StepWorked: %v", err)
	}
	if !worked {
		t.Fatal("StepWorked after a plain assistant text block: got false, want true")
	}
}
