package store

import (
	"context"
	"testing"
)

// TestFreezeGapReviewKeepsPhase checks that FreezeGapReview freezes the review at the revision of the running review run
// at path and attempt, and leaves the epic's phase as it was, accepted, since a gap round's review does not move the epic
// into reviewing. A repeat with another revision changes nothing, so the review keeps its first frozen revision. Setting
// the phase to reviewing breaks it.
func TestFreezeGapReviewKeepsPhase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openIntegrateStore(t)
	startIntegrateRuns(t, s, NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review", Attempt: 1})

	if err := s.FreezeGapReview(ctx, integrateEpic, "review", 1, "rev-7", integrateEndedAt()); err != nil {
		t.Fatalf("FreezeGapReview: %v", err)
	}
	requireIntegrateRun(t, s, "review", NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review",
		State: NodeRunning, Started: integrateStartedAt(), Attempt: 1, Revision: "rev-7"})
	requireReview(t, s, Review{Frozen: "rev-7"})

	if err := s.FreezeGapReview(ctx, integrateEpic, "review", 1, "rev-8", integrateEndedAt()); err != nil {
		t.Fatalf("repeat FreezeGapReview: %v", err)
	}
	requireIntegrateRun(t, s, "review", NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review",
		State: NodeRunning, Started: integrateStartedAt(), Attempt: 1, Revision: "rev-7"})
	requireReview(t, s, Review{Frozen: "rev-7"})
	if row := integrateEpicRow(t, s); row.Phase != "accepted" {
		t.Errorf("phase of epic %s after FreezeGapReview = %q, want accepted", integrateEpic, row.Phase)
	}
}

// TestEndGapReviewKeepsPhase checks that EndGapReview ends the frozen review run at its attempt as passed with its
// output, stores the verdicts and the ledger, and leaves the epic's phase as it was, accepted, since a gap round's review
// does not move the epic into correcting. A repeat stores none of its other verdicts or findings and keeps the first
// output. Setting the phase to correcting breaks it.
func TestEndGapReviewKeepsPhase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openIntegrateStore(t)
	startIntegrateRuns(t, s, NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review", Attempt: 1})
	if err := s.FreezeGapReview(ctx, integrateEpic, "review", 1, "rev-7", integrateEndedAt()); err != nil {
		t.Fatalf("FreezeGapReview: %v", err)
	}

	if err := s.EndGapReview(ctx, integrateEpic, "review", 1, "review output",
		[]ReviewVerdict{
			{Position: 1, Reviewer: "conformance", Step: "id-rev-1", Verdict: "holds"},
			{Position: 2, Reviewer: "security", Step: "id-rev-2", Verdict: "fails", Reason: "one finding"},
		},
		[]LedgerFinding{
			{ID: "security-1", Position: 1, Reviewer: "security", Finding: "f-1", Claim: "claim one",
				Citation: "cite one", Location: "a.go:1", Evidence: "evidence one", VerifyBy: "run one",
				Step: "id-ver-1", Result: "confirmed", Reason: "reproduced"},
		},
		integrateEndedAt()); err != nil {
		t.Fatalf("EndGapReview: %v", err)
	}
	requireIntegrateRun(t, s, "review", NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review",
		State: NodeEnded, Outcome: "passed", Started: integrateStartedAt(), Ended: integrateEndedAt(), Attempt: 1,
		Revision: "rev-7", Output: "review output"})
	requireReview(t, s, Review{
		Frozen: "rev-7",
		Verdicts: []ReviewVerdict{
			{Position: 1, Reviewer: "conformance", Step: "id-rev-1", Verdict: "holds"},
			{Position: 2, Reviewer: "security", Step: "id-rev-2", Verdict: "fails", Reason: "one finding"},
		},
		Ledger: []LedgerFinding{
			{ID: "security-1", Position: 1, Reviewer: "security", Finding: "f-1", Claim: "claim one",
				Citation: "cite one", Location: "a.go:1", Evidence: "evidence one", VerifyBy: "run one",
				Step: "id-ver-1", Result: "confirmed", Reason: "reproduced"},
		},
	})

	if err := s.EndGapReview(ctx, integrateEpic, "review", 1, "other output",
		[]ReviewVerdict{{Position: 3, Reviewer: "performance", Step: "id-rev-3", Verdict: "holds"}},
		[]LedgerFinding{{ID: "performance-1", Position: 2, Reviewer: "performance", Finding: "f-2", Claim: "claim two",
			Step: "id-ver-2", Result: "confirmed", Reason: "reproduced"}},
		integrateEndedAt()); err != nil {
		t.Fatalf("repeat EndGapReview: %v", err)
	}
	requireIntegrateRun(t, s, "review", NodeRun{Path: "review", ID: "id-review", Node: "review", Kind: "review",
		State: NodeEnded, Outcome: "passed", Started: integrateStartedAt(), Ended: integrateEndedAt(), Attempt: 1,
		Revision: "rev-7", Output: "review output"})
	requireReview(t, s, Review{
		Frozen: "rev-7",
		Verdicts: []ReviewVerdict{
			{Position: 1, Reviewer: "conformance", Step: "id-rev-1", Verdict: "holds"},
			{Position: 2, Reviewer: "security", Step: "id-rev-2", Verdict: "fails", Reason: "one finding"},
		},
		Ledger: []LedgerFinding{
			{ID: "security-1", Position: 1, Reviewer: "security", Finding: "f-1", Claim: "claim one",
				Citation: "cite one", Location: "a.go:1", Evidence: "evidence one", VerifyBy: "run one",
				Step: "id-ver-1", Result: "confirmed", Reason: "reproduced"},
		},
	})
	if row := integrateEpicRow(t, s); row.Phase != "accepted" {
		t.Errorf("phase of epic %s after EndGapReview = %q, want accepted", integrateEpic, row.Phase)
	}
}
