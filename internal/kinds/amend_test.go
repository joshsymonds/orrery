package kinds

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// An amendment's green and its reproduction describe the old stored base.
// Neither can substitute for the merge's own test output.
func TestTakeMainReproducesAmendedItem(t *testing.T) {
	t.Parallel()
	epic := reproEpic()
	epic.Requirements = epic.Requirements[:1]
	epic.Amendments = []store.EvidenceAmendment{{
		Seq: 1, Requirement: "R1", Item: epic.Requirements[0].Item, State: store.AmendmentApplied,
		StoredBase: epic.StoredBase, GreenRun: "green", ReproCheck: "prior",
	}}
	node := takeNode(testRev, withPlanner(takeMerge))
	node.Run.RefsChecked = true
	prior := reproRan("unused", "prior-overlay", 1)
	prior.ID = "prior"
	rows := Rows{Epic: epic, Checks: append(gatesPassed(), prior)}
	for _, verdict := range []string{evidence.VerdictHolds, evidence.VerdictFails, evidence.VerdictUndetermined, ""} {
		rows.Evidence = []store.EvidenceRun{{
			ID: "green", Item: "R1", Revision: epic.StoredBase, State: runEnded, Phase: evidence.PhaseGreen,
			Verdict: verdict, Passed: verdict == evidence.VerdictHolds,
		}}
		want := Action{Kind: ActRepro, IDs: []string{workID("repro R1")}, Items: []string{"R1"}}
		if got := (TakeMain{}).Decide(node, rows); !reflect.DeepEqual(got, want) {
			t.Errorf("prior verdict %q: got %+v, want %+v", verdict, got, want)
		}
	}
}

// TestPlanDoesNotCompleteWhileAnAmendmentIsUnderWay checks that a plan whose last turn completed waits while an
// amend_evidence action is pending or an amendment is checking or capturing, and completes once every amendment has
// settled, applied or refused.
func TestPlanDoesNotCompleteWhileAnAmendmentIsUnderWay(t *testing.T) {
	t.Parallel()
	complete := []store.EpicTurn{{Seq: 3, State: "succeeded", Outcome: "complete"}}
	withAmendments := func(states ...string) Rows {
		rows := planRows(complete, nil, 0)
		for i, state := range states {
			rows.Epic.Amendments = append(
				rows.Epic.Amendments,
				store.EvidenceAmendment{Seq: int64(i + 1), State: state},
			)
		}
		return rows
	}
	pendingAction := planRows(complete, nil, 0)
	pendingAction.AmendActions = 1
	cases := []struct {
		name string
		rows Rows
		want Action
	}{
		{"a pending amend_evidence action holds the plan", pendingAction, Action{Kind: ActRun}},
		{"a checking amendment holds the plan", withAmendments(store.AmendmentChecking), Action{Kind: ActRun}},
		{
			"a capturing amendment holds the plan",
			withAmendments(store.AmendmentRefused, store.AmendmentCapturing), Action{Kind: ActRun},
		},
		{
			"settled amendments let the plan complete",
			withAmendments(store.AmendmentApplied, store.AmendmentRefused),
			Action{Kind: ActEnd, Outcome: "complete"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := (Plan{}).Decide(planNode(2), tc.rows); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Decide = %+v, want %+v", got, tc.want)
			}
		})
	}
}
