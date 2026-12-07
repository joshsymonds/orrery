package kinds

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingFinding is a cost ruling's ledger finding, run_cost-1: confirmed and unverified, since the cost reviewer has verify
// off.
func rulingFinding() store.LedgerFinding {
	return store.LedgerFinding{
		ID: "run_cost-1", Position: 1, Reviewer: runcost.ReviewerName,
		Claim: "TestSlow adds 20.0 s over its history", Citation: "p/slow_test.go:12", Location: "p",
		Evidence: "the candidate run took 30.0 s", Result: reviewResultConfirmed, Unverified: true,
		Reason: "unverified: reviewer run_cost has verify off",
	}
}

// TestRunCostReviewerOpenRulingIsNoGap: a cost ruling gives no gap, whether it is still open after the rounds or its
// closure is undetermined, while a finding of any other reviewer that is open is a gap.
func TestRunCostReviewerOpenRulingIsNoGap(t *testing.T) {
	t.Parallel()
	open := rulingFinding()
	undetermined := rulingFinding()
	undetermined.Closures = []store.Closure{{
		Finding: undetermined.ID, Round: 1, Step: "close-1", Result: reviewResultUndetermined,
		Reason: "the closure could not read the durations",
	}}
	other := rulingFinding()
	other.ID, other.Reviewer, other.Unverified = "security-1", "security", false
	tests := []struct {
		name   string
		review store.Review
		want   []Gap
	}{
		{
			name: "open after the rounds",
			review: store.Review{
				Frozen: "rev-1",
				Ledger: []store.LedgerFinding{open},
				Rounds: []store.ReviewRound{{Round: 1, Outcome: "failed"}},
			},
		},
		{
			name: "closure undetermined",
			review: store.Review{
				Frozen: "rev-1",
				Ledger: []store.LedgerFinding{undetermined},
				Rounds: []store.ReviewRound{{Round: 1, Outcome: "failed"}},
			},
		},
		{
			name: "another reviewer's open finding is a gap",
			review: store.Review{
				Frozen: "rev-1",
				Ledger: []store.LedgerFinding{other},
				Rounds: []store.ReviewRound{{Round: 1, Outcome: "failed"}},
			},
			want: []Gap{{Key: "open:security-1", Reason: "security-1: open after 1 rounds"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := GapList(tt.review, nil)
			if len(tt.want) == 0 && len(got) != 0 {
				t.Errorf("GapList() = %+v, want no gap", got)
			}
			if len(tt.want) > 0 && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("GapList() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestRunCostReviewerLedgerCauseOffersNoTask: the ledger cause of a round lists an open cost ruling's line with the offer
// to plan a task that cuts the added time or to plan none, and it adds that offer to no other finding's line.
func TestRunCostReviewerLedgerCauseOffersNoTask(t *testing.T) {
	t.Parallel()
	ruling := rulingFinding()
	security := rulingFinding()
	security.ID, security.Reviewer, security.Unverified = "security-1", "security", false
	security.Reason = "a reason"
	review := store.Review{Frozen: "rev-1", Ledger: []store.LedgerFinding{ruling, security}}

	got := LedgerCause(review, 1)
	const offer = "; a cost ruling: plan a task that cuts the added time, or plan none and the epic releases with this " +
		"ruling recorded"
	want := strings.Join([]string{
		"ledger round 1: open findings to correct",
		"run_cost-1 (run_cost): claim: TestSlow adds 20.0 s over its history; citation: p/slow_test.go:12; " +
			"location: p; evidence: the candidate run took 30.0 s; reason: unverified: reviewer run_cost has verify off" +
			offer,
		"security-1 (security): claim: TestSlow adds 20.0 s over its history; citation: p/slow_test.go:12; " +
			"location: p; evidence: the candidate run took 30.0 s; reason: a reason",
	}, "\n")
	if got != want {
		t.Errorf("LedgerCause() =\n%s\nwant\n%s", got, want)
	}
}

// TestRunCostReviewerOpenRulingIsRecordedInTheCleanOutput: an epic that ends clean with a cost ruling still open names it
// in its output, under the line that says the rulings are released open, and its phase is clean.
func TestRunCostReviewerOpenRulingIsRecordedInTheCleanOutput(t *testing.T) {
	t.Parallel()
	review := store.Review{
		Frozen: "rev-1", Ledger: []store.LedgerFinding{rulingFinding()}, Rounds: []store.ReviewRound{{Round: 1}},
	}

	got := Conclude{}.Decide(Node{}, concludeRows(review))
	want := Action{
		Kind: ActEnd, Outcome: outcomePassed, Phase: phaseClean,
		Output: "epic epic-1 ended clean at base-1\nCost rulings released open:\n" +
			"- run_cost-1: TestSlow adds 20.0 s over its history",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Decide() = %+v, want %+v", got, want)
	}
}
