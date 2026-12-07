package store

import (
	"context"
	"testing"
)

// TestRecordDecisionAppendsOrrerydDecision checks that RecordDecision appends the decision to the epic's decisions with
// the text it is given, made by orreryd with no session.
func TestRecordDecisionAppendsOrrerydDecision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))
	decision := TaskDecision{ID: "T1-run-1", Text: "the ruling on run grant-7: it goes on"}
	if err := s.RecordDecision(ctx, claimEpic, decision, completedAt()); err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}

	got := decisionNamed(t, s, claimEpic, "T1-run-1")
	if got.Text != decision.Text || got.Maker != (Maker{By: MakerOrreryd}) {
		t.Errorf("decision = %+v, want the text it was given, made by orreryd", got)
	}
}
