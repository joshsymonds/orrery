package store

import (
	"context"
	"reflect"
	"testing"
)

// TestStepAddStoresCheckoutBeforeState reads back the checkout head and hash a StepAdd carries, on GetStep's row.
func TestStepAddStoresCheckoutBeforeState(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	add := stepAddOf("s1")
	add.CheckoutHead = "3f9c2e1a0b7d4c5e6f8a9b0c1d2e3f4a5b6c7d8e"
	add.CheckoutHash = "sha256-checkout-tree"
	if err := s.ApplyEngine(ctx, []EngineOp{add}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if got.CheckoutHead != add.CheckoutHead || got.CheckoutHash != add.CheckoutHash {
		t.Fatalf("checkout of step s1 = (%q, %q), want (%q, %q)",
			got.CheckoutHead, got.CheckoutHash, add.CheckoutHead, add.CheckoutHash)
	}
}

// TestStepReturnStoresCheckTails reads back the stdout and stderr tails of a check a return carries, and reads back
// both empty for a check stored without them.
func TestStepReturnStoresCheckTails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s1")}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine StepAdd: %v", err)
	}
	ret := StepReturn{ID: "s1", Result: "done", Checks: []StepCheck{
		{Round: 0, Name: "lint", OK: false, Detail: "exit 1", Stdout: "vet: ok\n", Stderr: "main.go:3: boom\n"},
		{Round: 0, Name: "plain", OK: true, Detail: "ok"},
	}}
	if err := s.ApplyEngine(ctx, []EngineOp{ret}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine StepReturn: %v", err)
	}

	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	want := []StepCheck{
		{Round: 0, Name: "lint", OK: false, Detail: "exit 1", Stdout: "vet: ok\n", Stderr: "main.go:3: boom\n"},
		{Round: 0, Name: "plain", OK: true, Detail: "ok"},
	}
	if !reflect.DeepEqual(got.Checks, want) {
		t.Fatalf("Checks of step s1 = %+v, want %+v", got.Checks, want)
	}
}
