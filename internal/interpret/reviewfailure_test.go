package interpret

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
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

func wantReviewPark(t *testing.T, s *store.Store, run store.NodeRun, part, cause string) {
	t.Helper()
	got := runAt(t, s, run.Path)
	epic := epicOf(t, s)
	if got.State != store.NodeParked || got.Outcome != outcomeFailed || got.Attempt != run.Attempt ||
		got.Result != run.Result || epic.ParkClass != store.ParkClassNode {
		t.Fatalf("want parked attempt with no new gap, got %+v, park %q", got, epic.Parked)
	}
	causes := triggerCauses(t, s, "park:")
	if len(causes) != 1 || !strings.Contains(causes[0], part) || !strings.Contains(causes[0], cause) ||
		!strings.Contains(causes[0], run.Path) {
		t.Fatalf("planner park causes = %q, want %s, %s and %s", causes, run.Path, part, cause)
	}
}

type reviewReadFailure struct{ Store }

func (reviewReadFailure) EpicFlow(context.Context, string) (store.EpicFlow, error) {
	return store.EpicFlow{}, errHostUnreachable
}

func (reviewReadFailure) StepNodeChecks(context.Context, string) ([]store.NodeCheck, error) {
	return nil, errHostUnreachable
}

func TestReviewInputReadFailureParksAttempt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, part string }{
		{reviewNodeKind, "prepare"},
		{reviewNodeKind, "reviewer 1"},
		{reviewNodeKind, "verify 1 1"},
		{closureNodeKind, "close security-1"},
	} {
		t.Run(tc.part, func(t *testing.T) {
			t.Parallel()
			s := reviewFailureStore(t)
			steps := &reviewWorkSteps{}
			r := reviewWorkRunner(reviewReadFailure{s}, steps, NewEpicReviewers(), reviewWorkGetenv(t))
			run := reviewWorkStartRun(t, s, tc.kind)
			act := Action{Kind: ActWork, Work: kinds.ActPrepare, Path: run.Path, NodeKind: tc.kind, Run: run}
			if tc.part != "prepare" {
				if err := s.PrepareNode(t.Context(), runEpic, run.Path, run.Attempt, runBase, ""); err != nil {
					t.Fatal(err)
				}
				act.Run = runAt(t, s, run.Path)
				act.Work = kinds.ActStart
				act.Units = []kinds.Unit{{
					ID: store.NodeWorkID(run.ID, run.Attempt, tc.part), Part: tc.part, Reviewer: testParsimony,
				}}
			}
			if err := r.work(t.Context(), epicOf(t, s), act, runClock()); err != nil {
				t.Fatal(err)
			}
			wantReviewPark(t, s, act.Run, tc.part, errHostUnreachable.Error())
			if len(steps.calls) != 0 || reviewLoopFlowOf(t, s).Review.Clean != "" {
				t.Fatal("read failure allowed review work or a clean review")
			}
		})
	}
}

type closureStartFailure struct {
	*reviewLoopSteps
	failed int
}

func (f *closureStartFailure) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	if start.Task == "correct@1/closure" {
		f.failed++
		return "", context.DeadlineExceeded
	}
	return f.reviewLoopSteps.Start(ctx, start)
}

// The service's own timeout is actionable while the drive is live. Restart must
// leave the decision with the planner, and a retry must still require a verdict.
func TestClosureStartWaitsForPlannerRetry(t *testing.T) {
	t.Parallel()
	s := openRunStore(t)
	createReviewLoopEpic(t, s)
	steps := &closureStartFailure{reviewLoopSteps: &reviewLoopSteps{store: s}}
	revs := &reviewLoopReviewers{reviewWorkReviewers: &reviewWorkReviewers{}}
	r := reviewWorkRunner(s, steps, revs, reviewWorkGetenv(t))
	script := reviewLoopFindingScript("closed")
	reviewLoopDrive(t, s, r, script, func(t *testing.T, s *store.Store) []string {
		t.Helper()
		if epicOf(t, s).Parked != "" {
			return nil
		}
		return reviewLoopPlanTurn(t, s)
	})
	run := runAt(t, s, "correct@1/closure")
	wantReviewPark(t, s, run, "close security-1", context.DeadlineExceeded.Error())
	restarted := reviewWorkRunner(s, steps, revs, reviewWorkGetenv(t))
	restarted.passSettled(t.Context())
	if steps.failed != 1 || len(reviewLoopFlowOf(t, s).Review.Rounds) != 0 {
		t.Fatal("closure was retried or settled without the planner")
	}
	completeTurn(t, s, store.PlannerTurnResult{
		Decisions: []string{}, Outline: "retry closure", Outcome: "wait",
		Actions: []store.EpicActionInput{{
			Kind: store.ActionRetryNode, Node: run.Path, Reason: "the step service is available again",
		}},
	})
	carryOutPending(t, s)
	resumed := reviewWorkRunner(s, steps.reviewLoopSteps, revs, reviewWorkGetenv(t))
	resumed.ending = s
	resumed.passSettled(t.Context())
	if got := runAt(t, s, run.Path); got.Attempt != run.Attempt+1 || got.State != store.NodeRunning ||
		len(steps.calls) != len(script) || steps.calls[len(steps.calls)-1].Task != run.Path {
		t.Fatalf("retry = %+v, starts = %d, want only the new closure", got, len(steps.calls))
	}
	reviewLoopAnswer(t, s, script)
	resumed.passSettled(t.Context())
	if got := reviewLoopFlowOf(t, s).Review; got.Clean != reviewLoopRevision {
		t.Fatalf("review after the closure verifier answered = %+v", got)
	}
}

func TestReviewCanceledDriveDoesNotStartOrPark(t *testing.T) {
	t.Parallel()
	s := reviewFailureStore(t)
	run := reviewWorkFrozenRun(t, s)
	steps := &reviewWorkSteps{refuseFrom: 1, err: enginehost.ErrBadAgent}
	r := reviewWorkRunner(s, steps, NewEpicReviewers(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	act := Action{
		Kind: ActWork, Work: kinds.ActStart, Path: run.Path, NodeKind: reviewNodeKind, Run: run,
		Units: []kinds.Unit{{ID: "unit", Part: "reviewer 2", Reviewer: "security"}},
	}
	if err := r.work(ctx, epicOf(t, s), act, runClock()); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled drive = %v", err)
	}
	if got := runAt(t, s, run.Path); got.State != store.NodeRunning || got.Result != "" ||
		len(steps.calls) != 0 || epicOf(t, s).Parked != "" {
		t.Fatalf("canceled drive changed the review: %+v, starts = %d", got, len(steps.calls))
	}
}
