package store

import (
	"context"
	"testing"
	"time"
)

func TestStepStoresItsHost(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	add := StepAdd{ID: "step-hosted", Agent: "implementer", Prompt: "do it", Host: "ctl"}
	if err := s.ApplyEngine(ctx, []EngineOp{add}, time.Unix(1700000600, 0)); err != nil {
		t.Fatalf("ApplyEngine add step: %v", err)
	}

	step, err := s.Step(ctx, "step-hosted")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if step.Host != "ctl" {
		t.Errorf("step host = %q, want %q", step.Host, "ctl")
	}
}
