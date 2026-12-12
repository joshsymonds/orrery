package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// gapRerunRound is the gap round the cases of TestGapRerunParts ask about.
const gapRerunRound = 2

// rerunTurn returns a gap turn of gap in round, recorded at the base "old".
func rerunTurn(gap string, round int64) store.GapTurn {
	return store.GapTurn{Gap: gap, Turn: round, Base: "old"}
}

// rerunRows returns the rows of an epic whose one task, of turn 1, is planned by a plan run of turn 1, whose stored base is
// "new", with the review ledger and the gap turns given.
func rerunRows(ledger []store.LedgerFinding, turns ...store.GapTurn) Rows {
	return Rows{
		Epic:     store.ChangeRow{Tasks: []store.ChangeTask{{Seq: 1, Turn: 1}}, StoredBase: "new"},
		GapTurns: turns,
		Review:   store.Review{Ledger: ledger},
	}
}

// TestGapRerunParts: a gap round reruns the review part each of its gaps maps to, in gap turn order with no part twice.
// A round that planned no task or left the stored base where its gap turns recorded it reruns nothing.
func TestGapRerunParts(t *testing.T) {
	t.Parallel()
	ledger := []store.LedgerFinding{
		{ID: "security-1", Reviewer: "security"},
		{ID: "parsimony-1", Reviewer: "parsimony"},
	}
	tests := []struct {
		name string
		rows Rows
		plan store.NodeRun
		want []GapRerun
	}{
		{
			name: "reviewer gap",
			rows: rerunRows(nil, rerunTurn("closure:security-1:1", 1), rerunTurn("reviewer:parsimony", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunReviewer, Reviewer: "parsimony"}},
		},
		{
			name: "verify gap maps to its finding's reviewer",
			rows: rerunRows(ledger, rerunTurn("verify:parsimony-1", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunReviewer, Reviewer: "parsimony"}},
		},
		{
			name: "closure gap",
			rows: rerunRows(ledger, rerunTurn("closure:security-1:2", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunClosure}},
		},
		{
			name: "open gap",
			rows: rerunRows(ledger, rerunTurn("open:security-1", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunClosure}},
		},
		{
			name: "review gap",
			rows: rerunRows(nil, rerunTurn("review", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunReview}},
		},
		{
			name: "task gap gives nothing",
			rows: rerunRows(nil, rerunTurn("task:T1", gapRerunRound)),
			plan: store.NodeRun{Path: "plan"},
		},
		{
			name: "duplicate parts once",
			rows: rerunRows(ledger,
				rerunTurn("reviewer:parsimony", gapRerunRound),
				rerunTurn("verify:parsimony-1", gapRerunRound),
				rerunTurn("closure:parsimony-1:1", gapRerunRound),
				rerunTurn("open:parsimony-1", gapRerunRound),
			),
			plan: store.NodeRun{Path: "plan"},
			want: []GapRerun{{Part: GapRerunReviewer, Reviewer: "parsimony"}, {Part: GapRerunClosure}},
		},
		{
			name: "no task planned gives nil",
			rows: rerunRows(ledger, rerunTurn("review", gapRerunRound)),
			plan: store.NodeRun{Path: "plan", Mark: 1},
		},
		{
			name: "stored base unmoved gives nil",
			rows: rerunRows(ledger, store.GapTurn{Gap: "review", Turn: gapRerunRound, Base: "new"}),
			plan: store.NodeRun{Path: "plan"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := GapRerunParts(tc.rows, tc.plan, gapRerunRound); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GapRerunParts() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
