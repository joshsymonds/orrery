package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

func reviewFailureStore(t *testing.T) *store.Store {
	t.Helper()
	s := openRunStore(t)
	specialist := rvReviewer(testParsimony, true, true, reviewers.StageEpic)
	specialist.GateOutput = true
	if err := s.CreateEpic(t.Context(), store.ChangeRow{
		ID: runEpic, Repository: runRepo, Base: runBase, Title: "Review the integrated work", Phase: runPhase,
		Created: runClock(), Changed: runClock(), DoneGates: []string{"check"},
		Reviewers: []reviewers.Reviewer{specialist, rvReviewer("security", true, true, reviewers.StageEpic)},
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// An integration can become stale after freeze. The specialist cannot read a different revision's
// proof. Its blocked start must survive a restart while an independent reviewer is still working.
func TestReviewStartFailureReachesPlanner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := reviewFailureStore(t)
	steps := &reviewLoopSteps{store: s}
	runner := reviewWorkRunner(s, steps, NewEpicReviewers(), nil)
	epic := epicOf(t, s)
	flow := gapRoundFlow()
	runner.passFlowSettled(ctx, epic, flow)
	completeTurn(t, s, gapRoundPlanned())
	run := reviewWorkFrozenRun(t, s)
	runner.passFlowSettled(ctx, epic, flow)
	security := store.NodeWorkID(run.ID, run.Attempt, "reviewer 2")
	if len(steps.calls) != 1 || steps.calls[0].ID != security {
		t.Fatalf("starts = %+v, want only the independent security review", steps.calls)
	}
	if len(gapTurnPending(t, s)) != 0 {
		t.Fatal("planner woke before security finished")
	}
	reviewLoopAnswer(t, s, reviewLoopHoldsScript())
	restarted := reviewWorkRunner(s, steps, NewEpicReviewers(), nil)
	restarted.passFlowSettled(ctx, epic, flow)
	review := reviewLoopFlowOf(t, s).Review
	if len(review.Verdicts) != 2 {
		t.Fatalf("review = %+v, want a specialist gap and security verdict", review)
	}
	blocked, held := review.Verdicts[0], review.Verdicts[1]
	if blocked.Reviewer != testParsimony || blocked.Verdict != "gap" || blocked.Step != "" ||
		!strings.Contains(blocked.Reason, reviewWorkFrozen+" is no longer current") {
		t.Errorf("blocked specialist = %+v", blocked)
	}
	if held.Reviewer != "security" || held.Step != security || held.Verdict != "holds" {
		t.Errorf("independent verdict = %+v", held)
	}
	gapTurnWantPending(t, s, "gap reviewer:"+testParsimony+": ")
	if !strings.Contains(gapTurnPending(t, s)[0].Cause, blocked.Reason) || len(steps.calls) != 1 {
		t.Error("restart lost the failure reason or repeated review work")
	}
}

// The initial cost comparison needs the same gate receipts before any reviewer can start.
func TestReviewPrepareFailureReachesPlanner(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := reviewFailureStore(t)
	steps := &reviewLoopSteps{store: s}
	runner := reviewWorkRunner(s, steps, NewEpicReviewers(), nil)
	epic := epicOf(t, s)
	flow := gapRoundFlow()
	runner.passFlowSettled(ctx, epic, flow)
	completeTurn(t, s, gapRoundPlanned())
	runner.passFlowSettled(ctx, epic, flow)
	got := reviewLoopFlowOf(t, s)
	if got.Review.Frozen != "" || got.Review.Clean != "" || len(got.Review.Verdicts) != 0 || len(steps.calls) != 0 {
		t.Fatalf("review without an integration = %+v, starts = %+v", got.Review, steps.calls)
	}
	gapTurnWantPending(t, s, "gap review: ")
	if !strings.Contains(gapTurnPending(t, s)[0].Cause, "no current integration") {
		t.Error("planner did not receive the missing proof reason")
	}
}

// A step refused permanently after the specialist failed must retain both independent reasons.
func TestReviewRefusedStartsKeepBothGaps(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := reviewFailureStore(t)
	steps := &reviewWorkSteps{refuseFrom: 1, err: enginehost.ErrBadAgent}
	runner := reviewWorkRunner(s, steps, NewEpicReviewers(), nil)
	epic := epicOf(t, s)
	flow := gapRoundFlow()
	runner.passFlowSettled(ctx, epic, flow)
	completeTurn(t, s, gapRoundPlanned())
	reviewWorkFrozenRun(t, s)
	runner.passFlowSettled(ctx, epic, flow)
	got := reviewLoopFlowOf(t, s)
	if len(steps.calls) != 1 || len(got.Steps) != 0 || len(got.Review.Verdicts) != 2 {
		t.Fatalf("calls = %d, steps = %d, verdicts = %+v", len(steps.calls), len(got.Steps), got.Review.Verdicts)
	}
	for i, reason := range []string{"no longer current", enginehost.ErrBadAgent.Error()} {
		v := got.Review.Verdicts[i]
		if v.Verdict != "gap" || v.Step != "" || !strings.Contains(v.Reason, reason) {
			t.Errorf("verdict %d = %+v, want an unstarted gap with %q", i, v, reason)
		}
	}
	if gaps := gapTurnPending(t, s); len(gaps) != 2 {
		t.Errorf("pending gaps = %+v, want both reviewer failures", gaps)
	}
}
