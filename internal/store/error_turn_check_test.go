package store

import (
	"context"
	"reflect"
	"testing"
)

func TestErrorTurnCheckReturnsTerminalReasonAndResult(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{
			ID: "s1", Subtype: "error_during_execution", IsError: true,
			TerminalReason: "example-terminal-reason", Result: "example result text",
		},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	turn, ok, err := s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn: %v", err)
	}
	want := StepTurnEnd{
		Seq: newestSeqOf(t, s, "s1", EventEngineTurnEnded), IsError: true,
		TerminalReason: "example-terminal-reason", Result: "example result text",
	}
	if !ok || !reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn: got %+v ok %v, want %+v ok true", turn, ok, want)
	}
}
