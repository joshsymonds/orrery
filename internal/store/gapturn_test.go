package store

import (
	"context"
	"testing"
)

// TestEndReviewRerunEndsRunAndReplacesVerdictGapTurn: on a review that ended with test_parsimony's gap verdict and floor's
// holding verdict and finding, a rerun run of test_parsimony ends passed with the verdict and findings it settled. The
// review then holds test_parsimony's new verdict, and floor's verdict and finding are unchanged. Naming a reviewer the
// review holds no verdict by is an error, and that rerun stays running.
func TestEndReviewRerunEndsRunAndReplacesVerdictGapTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openIntegrateStore(t)
	reviewendStartFrozen(t, s)
	floorVerdict := ReviewVerdict{Position: 1, Reviewer: "floor", Step: "id-rev-1", Verdict: "holds", Reason: "fine"}
	floorOne := LedgerFinding{ID: "floor-1", Position: 1, Reviewer: "floor", Finding: "f-1", Claim: "claim one",
		Citation: "cite one", Location: "a.go:1", Evidence: "evidence one", VerifyBy: "run one", Step: "id-ver-1",
		Result: "confirmed", Reason: "reproduced"}
	gapVerdict := ReviewVerdict{Position: 2, Reviewer: "test_parsimony", Step: "id-rev-2", Verdict: "gap",
		Reason: "reviewer 1 gave no verdict twice"}
	if err := s.EndReview(ctx, integrateEpic, "review", 1, "review output",
		[]ReviewVerdict{floorVerdict, gapVerdict}, []LedgerFinding{floorOne}, integrateEndedAt()); err != nil {
		t.Fatalf("EndReview: %v", err)
	}
	review := Review{
		Frozen:   "rev-7",
		Verdicts: []ReviewVerdict{floorVerdict, gapVerdict},
		Ledger:   []LedgerFinding{floorOne},
	}

	const rerun = "conclude/R2.1/rerun"
	startIntegrateRuns(t, s, NodeRun{Path: rerun, ID: "id-rerun", Node: "rerun", Kind: "rerun", Attempt: 1})
	holds := ReviewVerdict{Position: 2, Reviewer: "test_parsimony", Step: "id-rerun-1", Verdict: "holds"}
	if err := s.EndReviewRerun(
		ctx,
		integrateEpic,
		NodeEnd{Path: rerun, Outcome: "passed", Output: "test_parsimony: holds"},
		holds,
		nil,
		integrateEndedAt(),
	); err != nil {
		t.Fatalf("EndReviewRerun: %v", err)
	}
	requireIntegrateRun(t, s, rerun, NodeRun{Path: rerun, ID: "id-rerun", Node: "rerun", Kind: "rerun",
		State: NodeEnded, Outcome: "passed", Started: integrateStartedAt(), Ended: integrateEndedAt(), Attempt: 1,
		Output: "test_parsimony: holds"})
	review.Verdicts[1] = holds
	requireReview(t, s, review)

	const refused = "conclude/R2.2/rerun"
	startIntegrateRuns(t, s, NodeRun{Path: refused, ID: "id-refused", Node: "rerun", Kind: "rerun", Attempt: 1})
	err := s.EndReviewRerun(ctx, integrateEpic, NodeEnd{Path: refused, Outcome: "passed", Output: "security: holds"},
		ReviewVerdict{Position: 3, Reviewer: "security", Step: "id-refused-1", Verdict: "holds"}, nil,
		integrateEndedAt())
	if err == nil {
		t.Fatalf("EndReviewRerun naming security, which holds no verdict: no error, want one")
	}
	requireIntegrateRun(t, s, refused, NodeRun{Path: refused, ID: "id-refused", Node: "rerun", Kind: "rerun",
		State: NodeRunning, Started: integrateStartedAt(), Attempt: 1})
	requireReview(t, s, review)
}

// TestEndReviewRerunKeepsTheReviewOfALaterRerun: the end of an earlier rerun of test_parsimony, delivered again after a
// later rerun raised a finding whose closure is recorded, changes nothing. The later rerun's verdict, finding and closure
// stay, and both runs keep the ends they were given.
func TestEndReviewRerunKeepsTheReviewOfALaterRerun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openIntegrateStore(t)
	reviewendStartFrozen(t, s)
	const reviewer, finding = "test_parsimony", "test_parsimony-1"
	if err := s.EndReview(ctx, integrateEpic, "review", 1, "review output",
		[]ReviewVerdict{{Position: 1, Reviewer: reviewer, Step: "id-rev", Verdict: "gap"}}, nil,
		integrateEndedAt()); err != nil {
		t.Fatalf("EndReview: %v", err)
	}
	const earlierPath, laterPath = "conclude/R2.1/rerun", "conclude/R3.1/rerun"
	end := func(path, step, verdict string, findings ...LedgerFinding) {
		t.Helper()
		if err := s.EndReviewRerun(ctx, integrateEpic,
			NodeEnd{Path: path, Outcome: "passed", Output: reviewer + ": " + verdict},
			ReviewVerdict{Position: 1, Reviewer: reviewer, Step: step, Verdict: verdict}, findings,
			integrateEndedAt()); err != nil {
			t.Fatalf("EndReviewRerun of %s: %v", path, err)
		}
	}
	startIntegrateRuns(t, s, NodeRun{Path: earlierPath, ID: "id-earlier", Node: "rerun", Kind: "rerun", Attempt: 1})
	end(earlierPath, "id-earlier-1", "holds")
	startIntegrateRuns(t, s, NodeRun{Path: laterPath, ID: "id-later", Node: "rerun", Kind: "rerun", Attempt: 1})
	end(laterPath, "id-later-1", "fails", LedgerFinding{
		ID: finding, Position: 1, Reviewer: reviewer, Finding: "f-1", Claim: "the correction broke it",
		Step: "id-later-2", Result: "confirmed",
	})
	startIntegrateRuns(t, s, NodeRun{Path: "close", ID: "id-close", Node: "close", Kind: "closure", Attempt: 1})
	if err := s.EndClosure(ctx, integrateEpic, "close", 1, "failed", "still open",
		ReviewRound{Round: 1, Outcome: "failed"},
		[]Closure{{Finding: finding, Round: 1, Step: "id-close-1", Result: "open"}}, integrateEndedAt()); err != nil {
		t.Fatalf("EndClosure: %v", err)
	}
	review, err := s.EpicReview(ctx, integrateEpic)
	if err != nil {
		t.Fatalf("EpicReview: %v", err)
	}
	if len(review.Ledger) != 1 || len(review.Ledger[0].Closures) != 1 || review.Verdicts[0].Step != "id-later-1" {
		t.Fatalf("review before the late answer = %+v, want the later rerun's finding with one closure", review)
	}
	earlier, later := integrateRun(t, s, earlierPath), integrateRun(t, s, laterPath)

	end(earlierPath, "id-earlier-1", "holds")

	requireReview(t, s, review)
	requireIntegrateRun(t, s, earlierPath, earlier)
	requireIntegrateRun(t, s, laterPath, later)
}
