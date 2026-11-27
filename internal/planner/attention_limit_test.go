package planner

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// closeRunnerDueRows closes every due row of the runner epic that is still due, as a row closes that nothing resumes,
// and fails unless it had one.
func closeRunnerDueRows(ctx context.Context, t *testing.T, s *store.Store) {
	t.Helper()
	rows, err := s.DueResumes(ctx)
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	closed := 0
	for _, row := range rows {
		if row.Kind == "epic" && row.Target == runnerEpicID {
			if err = s.CloseDueResume(ctx, row.ID); err != nil {
				t.Fatalf("CloseDueResume: %v", err)
			}
			closed++
		}
	}
	if closed == 0 {
		t.Fatalf("due rows = %+v, want one of the runner epic to close", rows)
	}
}

// TestRunnerRejectedLimitWithNoResetTimeSendsNoNoticeWhileItsProbeRowResumesIt: a planner turn's limit with no reset
// stores a probe row, which the due pass resumes the epic by, so the owner gets no notice for the limit.
func TestRunnerRejectedLimitWithNoResetTimeSendsNoNoticeWhileItsProbeRowResumesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	steps := newFakeSteps()
	steps.watchStore(s)
	var reads atomic.Int64
	runRunner(t, runnerConfig(s, steps, agentReturning(runnerAgent, nil, &reads)))
	waitForStarts(t, steps, 1)
	waitFor(t, &steps.changeNotice, "step-1 recorded on turn 1", func() bool { return stepOneOnTurnOne(t, s) })
	if err := s.ApplyEngine(ctx, []store.EngineOp{store.EngineRateLimited{
		ID: "step-1", Status: "rejected", Kind: "five_hour",
	}}, claimedAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	steps.end("step-1", store.StepRow{End: "checks_failed", Reason: "tasks[0] wrong"})
	waitFor(t, &steps.changeNotice, "the epic to be paused", func() bool { return epicOf(t, s).Paused })
	router := &fakeAttentionRouter{}
	attention := attentionOver(s, router)

	attention.pass(ctx)
	attention.pass(ctx)

	if len(router.notices) != 0 {
		t.Fatalf("notices while a probe row resumes the epic = %d, want none", len(router.notices))
	}
	rows, err := s.DueResumes(ctx)
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	if len(rows) != 1 || rows[0].Kind != "epic" || rows[0].Target != runnerEpicID || !rows[0].Probe {
		t.Errorf("due rows = %+v, want the epic's probe row", rows)
	}
}

// TestAttentionSendsOneNoticeForALimitWithNoResetTime: a limit with no reset whose probe row nothing will resume, since
// the row closed, gets one notice, once, across passes and a restart.
func TestAttentionSendsOneNoticeForALimitWithNoResetTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true,
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	closeRunnerDueRows(ctx, t, s)
	router := &fakeAttentionRouter{}
	attention := attentionOver(s, router)

	attention.pass(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("notices after one pass = %d, want exactly one", len(router.notices))
	}
	want := "usage limit, reset time unknown, and nothing resumes the epic: orrery epic resume resumes it"
	if got := shownOf(t, router.notices[0]).push.Summary; got != want {
		t.Errorf("limit notice summary = %q, want %q", got, want)
	}

	attention.pass(ctx)
	attentionOver(s, router).pass(ctx)
	if n := len(router.notices); n != 1 {
		t.Errorf("notices after a second pass and a restarted Attention = %d, want still one", n)
	}
}

// TestAttentionSendsTheResetTimeOfALimitThatNamesOne: a limit that names its reset, whose due row closed with the epic
// still paused, so that nothing resumes it, gets one notice naming the reset.
func TestAttentionSendsTheResetTimeOfALimitThatNamesOne(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true, Resets: time.Unix(limitResetsUnix, 0),
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	closeRunnerDueRows(ctx, t, s)
	router := &fakeAttentionRouter{}

	attentionOver(s, router).pass(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("notices after one pass = %d, want exactly one", len(router.notices))
	}
	want := "usage limit, resets 2023-11-14T23:13:20Z, and nothing resumes the epic: orrery epic resume resumes it"
	if got := shownOf(t, router.notices[0]).push.Summary; got != want {
		t.Errorf("limit notice summary = %q, want %q", got, want)
	}
}
