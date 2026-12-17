package interpret

import (
	"context"
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// costFlow is a flow of one cost node at base.
const costFlow = `name: nodes
nodes:
  - id: cost
    kind: cost
    at: base
`

// createCostEpic stores the test epic on repo at base, accepted and pinned to costFlow, with the reviewers revs. Its
// Done gates are tests, then lint, so the first Done gate is tests, which is not the first gate the epic holds.
func createCostEpic(t *testing.T, s *store.Store, repo, base string, revs []reviewers.Reviewer) {
	t.Helper()
	pinned, err := workflow.Load("nodes", func(string) ([]byte, bool, error) { return []byte(costFlow), true, nil })
	if err != nil {
		t.Fatalf("Load nodes: %v", err)
	}
	if err = s.CreateEpic(context.Background(), store.ChangeRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Measure the cost", Phase: runPhase, Created: runClock(),
		Changed: runClock(), DoneGates: []string{"tests", "lint"}, Reviewers: revs,
		Gates: []store.EpicGate{
			{
				Name: "lint", Argv: []string{"./bin/lint"}, Limit: 60,
				Needs: []store.EpicGateNeed{{Pool: "lint", Count: 2}},
			},
			{
				Name: "tests", Argv: []string{"./bin/tests", "-v"}, Limit: 120,
				Needs: []store.EpicGateNeed{{Pool: "tests", Count: 1}},
			},
		},
		Workflow: store.EpicWorkflow{
			Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
		},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
}

// gateOutputReviewer is an enabled reviewer of stage given the gate output its stage keeps.
func gateOutputReviewer(name, stage string) reviewers.Reviewer {
	return reviewers.Reviewer{Name: name, Enabled: true, Stage: []string{stage}, GateOutput: true}
}

// endCost ends the running check of the built-in epic's cost run with exit 0, the check of the epic's first Done gate. A
// cost run passes whatever its check exits, so the plan that waits on it starts once this check has ended.
func endCost(t *testing.T, s *store.Store) {
	t.Helper()
	nodeEndCheck(t, s, workID(t, s, "cost", "check"), 0, "")
}

// TestCostCheckRunsFirstDoneGate: a pass over an epic whose workflow is a cost node at base starts that node's check
// with the argv, limit and needs of the epic's first Done gate, at the base the run is prepared at.
func TestCostCheckRunsFirstDoneGate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	s := openRunStore(t)
	createCostEpic(t, s, repo, base, []reviewers.Reviewer{gateOutputReviewer("budget", reviewers.StageEpic)})
	fakes := newNodeFakes(s)
	runNodes(s, fakes).passSettled(ctx)

	want := []store.NodeCheck{{
		MeasureBase: true, ID: workID(t, s, "cost", "check"), Epic: runEpic, Path: "cost", Revision: base,
		Argv: []string{"./bin/tests", "-v"}, Limit: 120, Needs: []store.EpicGateNeed{{Pool: "tests", Count: 1}},
		Gate: "tests",
	}}
	if !reflect.DeepEqual(fakes.checks.calls, want) {
		t.Errorf("check calls = %+v, want %+v", fakes.checks.calls, want)
	}
}

// TestReviewersHaveNoRepository_BaseGateRunsForAGateOutputReviewerAtAnyStage: a reviewer given gate output at the task
// stage starts the base run of the first Done gate, as one at the epic stage does, and a reviewer of another stage that
// is not given gate output does not stop it.
func TestReviewersHaveNoRepository_BaseGateRunsForAGateOutputReviewerAtAnyStage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := nodeRepo(t)
	s := openRunStore(t)
	createCostEpic(t, s, repo, base, []reviewers.Reviewer{
		{Name: "correctness", Enabled: true, Stage: []string{reviewers.StageEpic}},
		gateOutputReviewer("budget", reviewers.StageTask),
	})
	fakes := newNodeFakes(s)
	runNodes(s, fakes).passSettled(ctx)

	want := []store.NodeCheck{{
		MeasureBase: true, ID: workID(t, s, "cost", "check"), Epic: runEpic, Path: "cost", Revision: base,
		Argv: []string{"./bin/tests", "-v"}, Limit: 120, Needs: []store.EpicGateNeed{{Pool: "tests", Count: 1}},
		Gate: "tests",
	}}
	if !reflect.DeepEqual(fakes.checks.calls, want) {
		t.Errorf("check calls = %+v, want %+v", fakes.checks.calls, want)
	}
}

// TestReviewersHaveNoRepository_BaseGateRecordsNotRunWithoutGateOutput: an epic none of whose enabled reviewers sets
// gate_output records the cost check as not run, starts no gate and ends its node passed. So does an epic with no
// reviewers, and one whose only reviewer sets gate_output but is disabled.
func TestReviewersHaveNoRepository_BaseGateRecordsNotRunWithoutGateOutput(t *testing.T) {
	t.Parallel()
	disabled := gateOutputReviewer("budget", reviewers.StageEpic)
	disabled.Enabled = false
	for _, tc := range []struct {
		name string
		revs []reviewers.Reviewer
	}{
		{name: "no reviewers"},
		{name: "a reviewer without gate output", revs: []reviewers.Reviewer{
			{Name: "correctness", Enabled: true, Stage: []string{reviewers.StageEpic}},
		}},
		{name: "a disabled reviewer with gate output", revs: []reviewers.Reviewer{disabled}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo, base := nodeRepo(t)
			s := openRunStore(t)
			createCostEpic(t, s, repo, base, tc.revs)
			fakes := newNodeFakes(s)
			runNodes(s, fakes).passSettled(ctx)

			want := []store.NodeCheck{{
				MeasureBase: true, ID: workID(t, s, "cost", "check"), Epic: runEpic, Path: "cost", Revision: base,
				NotRun: "no reviewer of the epic reads gate output",
			}}
			if !reflect.DeepEqual(fakes.checks.calls, want) {
				t.Errorf("check calls = %+v, want %+v", fakes.checks.calls, want)
			}
			if run := runAt(t, s, "cost"); run.State != store.NodeEnded || run.Outcome != "passed" {
				t.Errorf("node cost = %+v, want ended passed", run)
			}
		})
	}
}
