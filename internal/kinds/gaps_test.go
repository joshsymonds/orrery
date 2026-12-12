package kinds

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestGapListKeysEachGapSource(t *testing.T) {
	t.Parallel()
	undetermined := closureFinding(1, "undetermined")
	undetermined.Reason = "cannot tell"
	undeterminedClosure := closureFinding(2, "confirmed", store.Closure{
		Finding: "security-2", Round: 1, Step: "close-2", Result: "undetermined", Reason: "still unclear",
	})
	openEveryRound := closureFinding(3, "confirmed", store.Closure{Finding: "security-3", Round: 1, Result: "open"})
	review := store.Review{
		Verdicts: []store.ReviewVerdict{{
			Position: 1, Reviewer: "test_parsimony", Verdict: "gap", Reason: "gave no verdict",
		}},
		Ledger: []store.LedgerFinding{undetermined, undeterminedClosure, openEveryRound},
		Rounds: []store.ReviewRound{{Round: 1, Revision: testRev, Outcome: outcomeFailed}},
	}
	tasks := []store.ChangeTask{{
		Seq: 4, Status: taskGap, Requirements: []string{"R1"}, Build: store.TaskBuild{Failure: "boom"},
	}}

	got := GapList(review, tasks)
	gotKeys, gotReasons := make([]string, 0, len(got)), make([]string, 0, len(got))
	for _, gap := range got {
		gotKeys = append(gotKeys, gap.Key)
		gotReasons = append(gotReasons, gap.Reason)
	}
	wantKeys := []string{
		"review", "reviewer:test_parsimony", "verify:security-1", "closure:security-2:1", "open:security-3", "task:T4",
	}
	if !slices.Equal(gotKeys, wantKeys) {
		t.Errorf("GapList() keys = %q, want %q", gotKeys, wantKeys)
	}
	wantReasons := slices.Concat(Gaps(review), TaskGaps(tasks))
	if !slices.Equal(gotReasons, wantReasons) {
		t.Errorf("GapList() reasons = %q, want the lines Gaps and TaskGaps print, %q", gotReasons, wantReasons)
	}
}

func TestGapListGivesEachFindingTheGapOfItsLatestClosure(t *testing.T) {
	t.Parallel()
	undetermined := func(round int64, reason string) store.Closure {
		return store.Closure{Finding: "security-1", Round: round, Result: "undetermined", Reason: reason}
	}
	rounds := []store.ReviewRound{{Round: 1, Outcome: outcomeFailed}, {Round: 2, Outcome: outcomeFailed}}
	tests := []struct {
		name     string
		closures []store.Closure
		want     []Gap
	}{
		{
			name: "an undetermined closure a later round closed is no gap",
			closures: []store.Closure{
				undetermined(1, "cannot tell"),
				{Finding: "security-1", Round: 2, Result: "closed"},
			},
		},
		{
			name: "an undetermined closure a later round left open is the open gap alone",
			closures: []store.Closure{
				undetermined(1, "cannot tell"),
				{Finding: "security-1", Round: 2, Result: "open"},
			},
			want: []Gap{{Key: "open:security-1", Reason: "security-1: open after 2 rounds"}},
		},
		{
			name:     "a finding undetermined in two rounds is the gap of the later round alone",
			closures: []store.Closure{undetermined(1, "cannot tell"), undetermined(2, "still cannot tell")},
			want: []Gap{{
				Key: "closure:security-1:2", Reason: "security-1: closure undetermined in round 2: still cannot tell",
			}},
		},
		{
			name: "an open closure a later round left undetermined is the closure gap alone",
			closures: []store.Closure{
				{Finding: "security-1", Round: 1, Result: "open"},
				undetermined(2, "cannot tell"),
			},
			want: []Gap{{
				Key: "closure:security-1:2", Reason: "security-1: closure undetermined in round 2: cannot tell",
			}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			review := store.Review{
				Frozen: testRev, Ledger: []store.LedgerFinding{closureFinding(1, "confirmed", tc.closures...)},
				Rounds: rounds,
			}
			if got := GapList(review, nil); !slices.Equal(got, tc.want) {
				t.Errorf("GapList() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGapCauseHoldsReasonAndLedger(t *testing.T) {
	t.Parallel()
	confirmed := closureFinding(1, "confirmed",
		store.Closure{Finding: "security-1", Round: 1, Result: "closed", Reason: "closed by fix"})
	confirmed.Claim = "the claim"
	confirmed.Reason = "the claim holds"
	verdicts := []store.ReviewVerdict{
		{Position: 1, Reviewer: "security", Verdict: "holds"},
		{Position: 2, Reviewer: "test_parsimony", Verdict: "gap", Reason: "gave no verdict twice"},
	}

	tests := []struct {
		name   string
		review store.Review
		want   string
	}{
		{
			name: "a ledger holds each finding and its closures",
			review: store.Review{
				Frozen: testRev, Verdicts: verdicts, Ledger: []store.LedgerFinding{confirmed},
				Rounds: []store.ReviewRound{{Round: 1, Revision: testRev, Outcome: outcomePassed}},
			},
			want: "gap reviewer:test_parsimony: reviewer test_parsimony: gave no verdict twice\n" +
				"verdicts:\n" +
				"- security: holds\n" +
				"- test_parsimony: gap: gave no verdict twice\n" +
				"ledger:\n" +
				"- security-1 (security): confirmed: claim: the claim; reason: the claim holds\n" +
				"  closure round 1: closed: closed by fix",
		},
		{
			name:   "an empty ledger says so",
			review: store.Review{Frozen: testRev, Verdicts: verdicts},
			want: "gap reviewer:test_parsimony: reviewer test_parsimony: gave no verdict twice\n" +
				"verdicts:\n" +
				"- security: holds\n" +
				"- test_parsimony: gap: gave no verdict twice\n" +
				"ledger: empty",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gaps := GapList(tc.review, nil)
			if len(gaps) != 1 {
				t.Fatalf("GapList() = %+v, want the one reviewer gap", gaps)
			}
			if got := GapCause(gaps[0], tc.review); got != tc.want {
				t.Errorf("GapCause() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLedgerCauseListsReviewGaps(t *testing.T) {
	t.Parallel()
	gapOnly := store.Review{Frozen: testRev, Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: "test_parsimony", Verdict: "gap", Reason: "gave no verdict twice",
	}}}

	tests := []struct {
		name   string
		review store.Review
		round  int64
		want   string
	}{
		{
			name:   "round 1 with only a reviewer gap names the gap to reconcile",
			review: gapOnly,
			round:  1,
			want: "ledger round 1: no open findings; gaps to reconcile\n" +
				"gap reviewer:test_parsimony: reviewer test_parsimony: gave no verdict twice",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := LedgerCause(tc.review, tc.round); got != tc.want {
				t.Errorf("LedgerCause() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRoundHasWorkCountsReviewGaps(t *testing.T) {
	t.Parallel()
	gapOnly := store.Review{Frozen: testRev, Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: "test_parsimony", Verdict: "gap", Reason: "gave no verdict twice",
	}}}
	holdsOnly := store.Review{Frozen: testRev, Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: "security", Verdict: "holds",
	}}}

	tests := []struct {
		name   string
		review store.Review
		want   bool
	}{
		{name: "round 1 with only a reviewer gap has work", review: gapOnly, want: true},
		{name: "round 1 with no finding and no gap has no work", review: holdsOnly, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := RoundHasWork(tc.review, 1); got != tc.want {
				t.Errorf("RoundHasWork() = %t, want %t", got, tc.want)
			}
		})
	}
}
