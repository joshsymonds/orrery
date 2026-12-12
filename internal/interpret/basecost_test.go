package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestReviewersHaveNoRepository_EpicStageRunnerGivesOnlyGateOutputReviewersTheRuns: the runner's start of each epic-stage
// review unit gives a reviewer that sets gate_output, under any name, the Done gate checks at the frozen revision and the
// epic's cost checks at its base as its base run, and gives a reviewer that does not set gate_output neither.
func TestReviewersHaveNoRepository_EpicStageRunnerGivesOnlyGateOutputReviewersTheRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	budget := rvReviewer("budget_watch", true, true, reviewers.StageEpic)
	budget.GateOutput = true
	epic := store.ChangeRow{
		ID: runEpic, Repository: runRepo, Base: runBase, Title: "Run the workflow", Phase: runPhase,
		Created: runClock(), Changed: runClock(), DoneGates: []string{"lint"},
		Reviewers: []reviewers.Reviewer{budget, rvReviewer("alpha", true, true, reviewers.StageEpic)},
	}
	if err := s.CreateEpic(ctx, epic); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	integrate := reviewWorkStartRun(t, s, "integrate")
	if err := s.PrepareNode(ctx, runEpic, integrate.Path, integrate.Attempt, reviewWorkFrozen, ""); err != nil {
		t.Fatalf("PrepareNode: %v", err)
	}
	const (
		lintID  = "done-lint-check"
		lintOut = "lint: 3 files\n"
		costID  = "cost-base-check"
		costOut = "cost: 4 units\n"
	)
	if err := s.AddNodeCheck(ctx, store.NodeCheck{
		ID: lintID, Epic: runEpic, Path: integrate.Path, Revision: reviewWorkFrozen, Argv: []string{"make", "lint"},
	}, runClock()); err != nil {
		t.Fatalf("AddNodeCheck lint: %v", err)
	}
	if err := s.EndNodeCheck(ctx, lintID, store.NodeCheckEnd{Stdout: lintOut}, runClock()); err != nil {
		t.Fatalf("EndNodeCheck lint: %v", err)
	}
	if err := s.AddNodeCheck(ctx, store.NodeCheck{
		ID: costID, Epic: runEpic, Path: "cost", Revision: runBase, Argv: []string{"just", "cost"},
	}, runClock()); err != nil {
		t.Fatalf("AddNodeCheck cost: %v", err)
	}
	if err := s.EndNodeCheck(ctx, costID, store.NodeCheckEnd{Stdout: costOut}, runClock()); err != nil {
		t.Fatalf("EndNodeCheck cost: %v", err)
	}

	run := reviewWorkFrozenRun(t, s)
	fake := &reviewWorkReviewers{}
	steps := &reviewWorkSteps{fakeSteps: fakeSteps{store: s}}
	runner := reviewWorkRunner(s, steps, fake, reviewWorkGetenv(t))
	budgetID := workID(t, s, "review", "reviewer 1")
	alphaID := workID(t, s, "review", "reviewer 2")
	act := Action{
		Kind: ActWork, Work: kinds.ActStart, Path: "review", NodeKind: reviewNodeKind, Run: run,
		IDs: []string{budgetID, alphaID},
		Units: []kinds.Unit{
			{ID: budgetID, Part: "reviewer 1", Reviewer: "budget_watch"},
			{ID: alphaID, Part: "reviewer 2", Reviewer: "alpha"},
		},
	}
	if err := runner.work(ctx, epic, act, runClock()); err != nil {
		t.Fatalf("work: %v", err)
	}

	if len(fake.calls) != 2 {
		t.Fatalf("reviewer starts = %+v, want 2", fake.calls)
	}
	gated := fake.calls[0]
	if gated.name != "budget_watch" || len(gated.doneGates) != 1 || gated.doneGates[0].ID != lintID ||
		gated.doneGates[0].Stdout != lintOut {
		t.Errorf("budget_watch Done gate checks = %+v, want the check %s with stdout %q",
			gated.doneGates, lintID, lintOut)
	}
	if len(gated.baseRun) != 1 || gated.baseRun[0].ID != costID || gated.baseRun[0].Stdout != costOut {
		t.Errorf("budget_watch base run = %+v, want the check %s with stdout %q", gated.baseRun, costID, costOut)
	}
	plain := fake.calls[1]
	if plain.name != "alpha" || plain.doneGates != nil || plain.baseRun != nil {
		t.Errorf("alpha Done gate checks %+v and base run %+v, want none", plain.doneGates, plain.baseRun)
	}
}
