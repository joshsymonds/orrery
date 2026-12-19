package enginehost

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// Reproductions supply output for independent review. Even an amendment's
// reproduction ruling cannot change the state read from current evidence.
func TestRequirementClaimsIgnoreReproductionRulings(t *testing.T) {
	t.Parallel()
	item := evidence.Item{Kind: evidence.KindTest}
	flow := store.EpicFlow{
		Epic: store.ChangeRow{
			Base: "base", StoredBase: "tip",
			Requirements: []store.ChangeRequirement{{ID: "R1", Item: item}},
			Amendments: []store.EvidenceAmendment{{
				Requirement: "R1", State: store.AmendmentApplied, Item: item, StoredBase: "tip", ReproCheck: "repro",
			}},
		},
		Checks:   []store.NodeCheck{{ID: "repro", State: store.NodeEnded}},
		Evidence: []store.EvidenceRun{requirementClaimRun("R1", evidence.PhaseRed, true)},
	}
	for _, verdict := range []string{"", evidence.VerdictFails, evidence.VerdictHolds} {
		flow.Rulings = []store.ReproRuling{
			{Check: "repro", Step: "judge", Verdict: verdict, Reason: "test passed on base"},
		}
		req := &v1.EpicRequirement{Id: "R1"}
		epic := &v1.StoredEpic{Contract: &v1.EpicContract{Requirements: []*v1.EpicRequirement{req}}}
		requirementClaims(epic, flow)
		if req.GetState() != "red" || req.GetDisagreement() != "" {
			t.Errorf("ruling %q changed requirement: %v", verdict, req)
		}
	}
}

func TestEpicGetShowsTestChangesAndGuardRefusal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openPlannerStore(t)
	client := newEpicsClient(t, startEpicServer(t, st))
	createEpicOK(t, st, client, fullEpicRequest(stepGitTestRepo(t), epicServiceID))
	turn, err := st.ClaimTurn(ctx, epicServiceID, time.Unix(turnStarted, 0))
	if err != nil {
		t.Fatalf("ClaimTurn: %v", err)
	}
	plan := plannedReturn()
	plan.Tasks[0].Files = []string{"a.go", "a_test.go", "b_test.go"}
	plan.Tasks[0].TestChanges = []string{"b_test.go", "a_test.go"}
	if err = st.CompleteTurn(ctx, epicServiceID, turn.Seq, plan, time.Unix(turnCompleted, 0)); err != nil {
		t.Fatalf("CompleteTurn: %v", err)
	}
	refusal := "b_test.go: refused by the test rule of the guard"
	if err = st.SetTaskBuild(ctx, epicServiceID, 1, store.TaskBuild{}, store.TaskBuild{Guard: refusal}); err != nil {
		t.Fatalf("SetTaskBuild: %v", err)
	}

	epic := getEpicOK(t, client)
	t1 := taskWithID(t, epic, "T1")
	if got := t1.GetTestChanges(); !slices.Equal(got, []string{"b_test.go", "a_test.go"}) {
		t.Errorf("T1 test changes = %v, want [b_test.go a_test.go]", got)
	}
	if got := t1.GetGuard(); got != refusal {
		t.Errorf("T1 guard = %q, want %q", got, refusal)
	}
	t2 := taskWithID(t, epic, "T2")
	if got := t2.GetTestChanges(); len(got) != 0 {
		t.Errorf("T2 test changes = %v, want none", got)
	}
	if got := t2.GetGuard(); got != "" {
		t.Errorf("T2 guard = %q, want none", got)
	}
}
