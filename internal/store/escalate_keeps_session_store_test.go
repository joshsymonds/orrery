package store

import (
	"context"
	"testing"
)

// TestEscalateKeepsSessionStoreKeepsTheHeldEvidence checks that a step held by an escalation keeps its session: the
// StepLoop that holds it reads back on the StepRow as held, with the watch evidence it was written with, and the step
// has no end.
func TestEscalateKeepsSessionStoreKeepsTheHeldEvidence(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s1")}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}

	const evidence = "watch: the turn repeats the same failing check"
	if err := s.ApplyEngine(ctx, []EngineOp{
		StepLoop{ID: "s1", Held: true, Escalated: evidence},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine hold: %v", err)
	}

	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if !got.LoopHeld {
		t.Fatalf("held step: LoopHeld is false, want true")
	}
	if got.LoopEscalated != evidence {
		t.Fatalf("held step: LoopEscalated = %q, want %q", got.LoopEscalated, evidence)
	}
	if got.End != "" {
		t.Fatalf("held step: End = %q, want no end", got.End)
	}
}
