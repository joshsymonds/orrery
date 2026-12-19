package interpret

import (
	"encoding/json"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryKinds returns the kinds of the private ordinary delivery's integrate cases: its plan kind, the build kind and
// batch as the integrate kind.
func ordinaryKinds(batch kinds.Kind) map[string]kinds.Kind {
	return map[string]kinds.Kind{"plan": kinds.Plan{Ordinary: true}, "build": kinds.Build{}, "integrate": batch}
}

// plannedBatch returns the result of the batch at batchPath that composed T2 into c1 under the planner's selection of
// its one Done gate.
func plannedBatch(t *testing.T) string {
	t.Helper()
	verified := kinds.SettlePlannedVerification(
		"planner turn 1",
		`{"gates":[{"gate":"check","run":true,"reason":"Go changed"}],"requirements":[]}`,
		[]kinds.DoneGate{{Name: "check"}},
		kinds.VerifyScope{Items: []string{"R1"}, Floor: []string{"R1"}, Fallback: []string{"R1"}},
	)
	raw, err := json.Marshal(batchResult{
		Base: "main", Candidate: "c1", Composed: []batchCommit{{Task: 2, Commit: "c1"}},
		LeftOut: []batchLeftOut{}, Verification: &verified,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// closingBatch returns the rows of an epic whose planner turn 1 returned complete with T2 claiming R1, whose batch at
// batchPath composed T2 and is running before its advance, with outcome as turn 1's outcome.
func closingBatch(t *testing.T, outcome string) (store.NodeRun, kinds.Rows) {
	t.Helper()
	task := claimed(2, batchPath)
	task.Requirements = []string{"R1"}
	run := batchRun("c1")
	run.Result = plannedBatch(t)
	rows := rowsOf([]store.EpicTurn{turnAt(1, outcome)}, []store.ChangeTask{task}, runningPlan(0), run)
	rows.Epic.Requirements = []store.ChangeRequirement{itemRequirement("R1")}
	return run, rows
}

// TestDecideOrdinaryBatchClosesThePlanWithoutAPlannerTurn: the passed batch of a plan its planner declared complete
// advances with no trigger, so no planner turn is asked for; the legacy plan, and an ordinary plan whose planner
// declared more work, still wake the planner.
func TestDecideOrdinaryBatchClosesThePlanWithoutAPlannerTurn(t *testing.T) {
	t.Parallel()
	batch := batchNode()
	plan := Action{Kind: ActRun, Path: "plan", NodeKind: "plan"}
	advance := scripted{0: {Kind: kinds.ActAdvance, Output: "advanced"}}
	work := func(run store.NodeRun, trigger *store.NodeTrigger) Action {
		return Action{
			Kind: ActWork, Work: kinds.ActAdvance, Output: "advanced", Path: batchPath, NodeKind: "integrate",
			Def: batch, Run: run, Trigger: trigger,
		}
	}
	complete, completeRows := closingBatch(t, "complete")
	working, workingRows := closingBatch(t, "work")
	decideCases(t, []decideCase{
		{
			name: "ordinary plan declared complete closes on its batch",
			flow: planWithChecks(batch),
			rows: completeRows,
			reg:  ordinaryKinds(advance),
			want: []Action{plan, work(complete, nil)},
		},
		{
			name: "legacy plan declared complete still wakes the planner",
			flow: planWithChecks(batch),
			rows: completeRows,
			reg:  integrateKinds(advance),
			want: []Action{plan, work(complete, batchTrigger("passed", "advanced"))},
		},
		{
			name: "ordinary plan that declared more work wakes the planner",
			flow: planWithChecks(batch),
			rows: workingRows,
			reg:  ordinaryKinds(advance),
			want: []Action{plan, work(working, batchTrigger("passed", "advanced"))},
		},
	})
}

// TestDecideOrdinaryPlanEndsBuiltOnIntegratedWork: an ordinary plan ends built on its integrated, claimed work with no
// capture and no recapture, and parks with the planner woken when a Requirement has no integrated claim.
func TestDecideOrdinaryPlanEndsBuiltOnIntegratedWork(t *testing.T) {
	t.Parallel()
	run, rows := closingBatch(t, "complete")
	rows.Runs[1] = ended(run, "passed")
	unclaimed := rows
	unclaimed.Epic.Requirements = append(
		[]store.ChangeRequirement{}, itemRequirement("R1"), itemRequirement("R2"),
	)
	reason := "epic not built: R2 is claimed by no task a passed batch integrated"
	trigger := &store.NodeTrigger{
		ID: "workflow:" + store.NodeRunID(decideEpic, "plan", 0, "unbuilt after turn 1"), Cause: reason,
	}
	decideCases(t, []decideCase{
		{
			name: "integrated claims end the plan built with no capture",
			flow: planWithChecks(batchNode()),
			rows: rows,
			reg:  ordinaryKinds(kinds.Integrate{Ordinary: true}),
			want: []Action{{Kind: ActEnd, Ends: []store.NodeEnd{{Path: "plan", Outcome: "complete"}}, Built: true}},
		},
		{
			name: "an unclaimed Requirement parks the epic with no recapture",
			flow: planWithChecks(batchNode()),
			rows: unclaimed,
			reg:  ordinaryKinds(kinds.Integrate{Ordinary: true}),
			want: []Action{{Kind: ActParkEpic, Reason: reason, Trigger: trigger}},
		},
	})
}
