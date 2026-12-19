package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Only the reviewer requesting gate output receives the deciding integration check
// and the cost sample from the original base, even if that sample failed.
func TestReviewersHaveNoRepository_EpicStageRunnerGivesOnlyGateOutputReviewersTheRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	w := newIntegrateWorld(t)
	candidate := w.toGate()
	lintID := workID(t, w.s, integrateBatch, "done 1")
	const (
		lintOut = "lint: 3 files\n"
		costID  = "cost-base-check"
		costOut = "cost: 4 units\n"
	)
	if err := w.s.EndNodeCheck(ctx, lintID, store.NodeCheckEnd{Stdout: lintOut}, runClock()); err != nil {
		t.Fatal(err)
	}
	w.pass()
	epic := epicOf(t, w.s)
	if epic.StoredBase != candidate || epic.Base != w.base || candidate == w.base {
		t.Fatalf(
			"integration on %s left base %s and stored base %s, want candidate %s",
			w.base,
			epic.Base,
			epic.StoredBase,
			candidate,
		)
	}

	// Another measurement on the integrated revision must not replace the baseline.
	for _, sample := range []struct{ id, revision, stdout string }{
		{costID, w.base, costOut},
		{"other-cost-check", candidate, "wrong baseline"},
	} {
		if err := w.s.AddNodeCheck(ctx, store.NodeCheck{
			ID: sample.id, Epic: runEpic, Path: "cost", Revision: sample.revision, Argv: []string{"./bin/lint"},
		}, runClock()); err != nil {
			t.Fatal(err)
		}
		if err := w.s.EndNodeCheck(
			ctx,
			sample.id,
			store.NodeCheckEnd{Exit: 1, Stdout: sample.stdout},
			runClock(),
		); err != nil {
			t.Fatal(err)
		}
	}

	budget := rvReviewer("budget_watch", true, true, reviewers.StageEpic)
	budget.GateOutput = true
	epic.Reviewers = []reviewers.Reviewer{budget, rvReviewer("alpha", true, true, reviewers.StageEpic)}
	fake := &reviewWorkReviewers{}
	w.runner.reviewers = fake
	run := reviewWorkStartRun(t, w.s, reviewNodeKind)
	act := Action{Kind: ActWork, Work: kinds.ActPrepare, Path: run.Path, NodeKind: reviewNodeKind, Run: run}
	if err := w.runner.work(ctx, epic, act, runClock()); err != nil {
		t.Fatalf("prepare review: %v", err)
	}
	act.Run = runAt(t, w.s, run.Path)
	if act.Run.Revision != candidate {
		t.Fatalf("review froze at %s, want %s", act.Run.Revision, candidate)
	}
	act.Work = kinds.ActStart
	budgetID := workID(t, w.s, run.Path, "reviewer 1")
	alphaID := workID(t, w.s, run.Path, "reviewer 2")
	act.IDs = []string{budgetID, alphaID}
	act.Units = []kinds.Unit{
		{ID: budgetID, Part: "reviewer 1", Reviewer: "budget_watch"},
		{ID: alphaID, Part: "reviewer 2", Reviewer: "alpha"},
	}
	if err := w.runner.work(ctx, epic, act, runClock()); err != nil {
		t.Fatalf("start review: %v", err)
	}

	if len(fake.calls) != 2 {
		t.Fatalf("reviewer starts = %+v, want 2", fake.calls)
	}
	for _, call := range fake.calls {
		if call.base != w.base || call.revision != candidate {
			t.Errorf("%s reviewing %s..%s, want %s..%s", call.name, call.base, call.revision, w.base, candidate)
		}
	}
	gated := fake.calls[0]
	if gated.name != "budget_watch" || len(gated.doneGates) != 1 || gated.doneGates[0].ID != lintID ||
		gated.doneGates[0].Revision != candidate || gated.doneGates[0].Stdout != lintOut {
		t.Errorf("budget_watch Done gate checks = %+v, want the check %s with stdout %q",
			gated.doneGates, lintID, lintOut)
	}
	if len(gated.baseRun) != 1 || gated.baseRun[0].ID != costID || gated.baseRun[0].Revision != w.base ||
		gated.baseRun[0].Exit != 1 || gated.baseRun[0].Stdout != costOut {
		t.Errorf("budget_watch base run = %+v, want the check %s with stdout %q", gated.baseRun, costID, costOut)
	}
	plain := fake.calls[1]
	if plain.name != "alpha" || plain.doneGates != nil || plain.baseRun != nil {
		t.Errorf("alpha Done gate checks %+v and base run %+v, want none", plain.doneGates, plain.baseRun)
	}
}
