package store

import (
	"context"
	"errors"
	"testing"
)

// TestStepPurposeStoresWithTheStepAndListsIt checks that a step added with a purpose reads it back from its row and
// from its listing, and that a step added with none reads an empty purpose.
func TestStepPurposeStoresWithTheStepAndListsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	purposed := stepAddOf("s1")
	purposed.Epic = "repo/epic"
	purposed.Purpose = "Review the diff of T3."
	bare := stepAddOf("s2")
	bare.Epic = "repo/epic"
	if err := s.ApplyEngine(ctx, []EngineOp{purposed, bare}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	for id, want := range map[string]string{"s1": "Review the diff of T3.", "s2": ""} {
		row, err := s.Step(ctx, id)
		if err != nil {
			t.Fatalf("Step %s: %v", id, err)
		}
		if row.Purpose != want {
			t.Errorf("step %s row purpose = %q, want %q", id, row.Purpose, want)
		}
	}

	listings, err := s.StepListings(ctx, "repo/epic", "")
	if err != nil {
		t.Fatalf("StepListings: %v", err)
	}
	got := map[string]string{}
	for _, listing := range listings {
		got[listing.ID] = listing.Purpose
	}
	if got["s1"] != "Review the diff of T3." || got["s2"] != "" || len(got) != 2 {
		t.Errorf("listing purposes = %v, want s1 with its purpose and s2 with none", got)
	}
}

// TestStepPurposeWritesOnlyWhileEmpty checks that SetStepPurpose stores a purpose while the stored one is empty, and
// that a second write leaves the first purpose as it is.
func TestStepPurposeWritesOnlyWhileEmpty(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{stepAddOf("s1")}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	if err := s.SetStepPurpose(ctx, "s1", "Review the diff."); err != nil {
		t.Fatalf("SetStepPurpose first: %v", err)
	}
	if err := s.SetStepPurpose(ctx, "s1", "Something else."); err != nil {
		t.Fatalf("SetStepPurpose second: %v", err)
	}
	row, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if row.Purpose != "Review the diff." {
		t.Errorf("purpose = %q, want the first write %q", row.Purpose, "Review the diff.")
	}
}

// TestStepPurposeUnknownStepIsErrNoStep checks that a purpose for a step no row holds is refused with ErrNoStep.
func TestStepPurposeUnknownStepIsErrNoStep(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	err := s.SetStepPurpose(context.Background(), "missing", "Review the diff.")
	if !errors.Is(err, ErrNoStep) {
		t.Fatalf("SetStepPurpose on an unknown step = %v, want ErrNoStep", err)
	}
}
