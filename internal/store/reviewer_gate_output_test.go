package store

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/reviewers"
)

// TestReviewersHaveNoRepository_StoreKeepsGateOutput checks that an epic reads back each of its reviewers with the
// gate_output it was created with: one that sets it and one that does not.
func TestReviewersHaveNoRepository_StoreKeepsGateOutput(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const id = "orrery-1a2b3c4/epic-gate-output"
	row := fullEpic(id)
	row.Reviewers = []reviewers.Reviewer{
		{
			Name: "gated", Enabled: true, Stage: []string{"epic"}, Must: []string{"Reads the gate output"},
			Prompt: "Review the gate output", Model: "synthetic-model", Limit: 60, Verify: true, GateOutput: true,
		},
		{
			Name: "ungated", Enabled: true, Stage: []string{"epic"}, Must: []string{"Reads the diff"},
			Prompt: "Review the diff", Model: "synthetic-model", Limit: 60, Verify: true, GateOutput: false,
		},
	}
	createEpic(t, s, row)

	got, err := s.Epic(ctx, id)
	if err != nil {
		t.Fatalf("Epic: %v", err)
	}
	if len(got.Reviewers) != len(row.Reviewers) {
		t.Fatalf("Reviewers = %d, want %d", len(got.Reviewers), len(row.Reviewers))
	}
	for i, rev := range got.Reviewers {
		if rev.Name != row.Reviewers[i].Name {
			t.Errorf("reviewer %d Name = %q, want %q", i, rev.Name, row.Reviewers[i].Name)
		}
		if rev.GateOutput != row.Reviewers[i].GateOutput {
			t.Errorf("reviewer %s GateOutput = %t, want %t", rev.Name, rev.GateOutput, row.Reviewers[i].GateOutput)
		}
	}
}
