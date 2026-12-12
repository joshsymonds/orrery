package planner

import (
	"context"
	"strings"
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
	want := "usage limit, reset time unknown, and nothing resumes the epic: orrery change resume resumes it"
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
	want := "usage limit, resets 2023-11-14T23:13:20Z, and nothing resumes the epic: orrery change resume resumes it"
	if got := shownOf(t, router.notices[0]).push.Summary; got != want {
		t.Errorf("limit notice summary = %q, want %q", got, want)
	}
}

// blindRunnerLimit frees a turn of the runner epic as a usage limit with no reset, marks its probe row resumed blind on
// acct-stuck-invented, and resumes the epic from it, as the due pass does after the row's backoff.
func blindRunnerLimit(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true,
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	rows, err := s.DueResumes(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due rows = %+v, %v; want the probe row", rows, err)
	}
	if err = s.MarkProbeBlind(ctx, rows[0].ID, "acct-stuck-invented"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	if _, err = s.ResumeDueEpic(ctx, rows[0].ID); err != nil {
		t.Fatalf("ResumeDueEpic: %v", err)
	}
}

// TestAttentionTellsAStuckLimitOnce: a planner turn's limit with no reset whose probe row was resumed blind, with no
// reading showing its account usable, comes back stuck on the next turn. The owner gets one notice for it that names
// the account and orrery change resume, and later passes, the next stuck row of the same limit among them, send none.
func TestAttentionTellsAStuckLimitOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	blindRunnerLimit(t, s)
	turn := claimAttentionTurn(t, s)
	if err := s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true,
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	router := &fakeAttentionRouter{}

	attentionOver(s, router).pass(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("notices for the stuck limit = %d, want exactly one", len(router.notices))
	}
	want := "usage limit on acct-stuck-invented with no known reset: its last resume met it again with no reading " +
		"showing the account usable, so waiting does not clear it; the epic's planner is paused; orrery change resume " +
		runnerEpicID + " resumes it once the account is usable"
	if got := shownOf(t, router.notices[0]).push.Summary; got != want {
		t.Errorf("stuck limit notice = %q, want %q", got, want)
	}
	rows, err := s.DueResumes(ctx)
	if err != nil || len(rows) != 1 || !rows[0].Stuck || !rows[0].Told {
		t.Fatalf("due rows after the notice = %+v, %v; want the stuck row marked told", rows, err)
	}
	if err = s.MarkProbeBlind(ctx, rows[0].ID, "acct-stuck-invented"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	if _, err = s.ResumeDueEpic(ctx, rows[0].ID); err != nil {
		t.Fatalf("ResumeDueEpic: %v", err)
	}
	turn = claimAttentionTurn(t, s)
	if err = s.FreeTurn(ctx, runnerEpicID, turn, store.TurnFree{
		Reason: "usage limit", Pause: true, Limit: true,
	}, claimedAt()); err != nil {
		t.Fatalf("FreeTurn: %v", err)
	}
	attentionOver(s, router).pass(ctx)
	if len(router.notices) != 1 {
		t.Errorf("notices after the same limit is stuck again = %d, want still one", len(router.notices))
	}
}

// stuckStep stores a step id labeled with epic, an empty epic for none, limited with no known reset, resumes it blind
// with no turn end after, and limits it again, so its second probe row is stuck on acct-stuck-invented.
func stuckStep(t *testing.T, s *store.Store, id, epic string) {
	t.Helper()
	ctx := context.Background()
	apply := func(ops ...store.EngineOp) {
		t.Helper()
		if err := s.ApplyEngine(ctx, ops, claimedAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
	}
	apply(store.StepAdd{
		ID: id, Agent: "implementer", Prompt: "synthetic prompt", Schema: "{}", Workspace: runnerRepo,
		ReadOnly: true, DoneValue: "done", Epic: epic,
	}, store.StepLoop{ID: id, Limited: true})
	rows, err := s.DueResumes(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("due rows = %+v, %v; want the step's probe row", rows, err)
	}
	if err = s.MarkProbeBlind(ctx, rows[0].ID, "acct-stuck-invented"); err != nil {
		t.Fatalf("MarkProbeBlind: %v", err)
	}
	apply(store.StepDueResumesClosed{ID: id}, store.StepLoop{ID: id})
	apply(store.StepLoop{ID: id, Limited: true})
}

// TestAttentionKeepsAStuckStepLimitNoticeOfARunningEpic: an epic that is not paused, whose step holds a stuck limit, needs
// its owner for that limit, so the notice routed on the first pass is not seen on the second: the epic's need holds
// while the stuck row is due.
func TestAttentionKeepsAStuckStepLimitNoticeOfARunningEpic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	endWorkTurn(t, s, claimedAt())
	stuckStep(t, s, "step-stuck", runnerEpicID)
	router := &fakeAttentionRouter{}
	attention := attentionOver(s, router)

	attention.pass(ctx)
	attention.pass(ctx)

	if len(router.notices) != 1 {
		t.Fatalf("notices = %d, want the one stuck limit notice", len(router.notices))
	}
	for _, seen := range router.seens {
		if seen.key.Epic == runnerEpicID {
			t.Errorf("seen reports = %+v, want none for the epic while its step's limit is stuck", router.seens)
		}
	}
}

// TestAttentionTellsAStuckLimitOfAStepWithNoEpicAsTheStepsNotice: a stuck limit of a step held under no epic, which no
// epic's attention reads, is routed once as the step's own notice, keyed by its session, and seen once the step no
// longer holds it.
func TestAttentionTellsAStuckLimitOfAStepWithNoEpicAsTheStepsNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunnerStore(t)
	createRunnerEpic(t, s)
	stuckStep(t, s, "step-alone", "")
	desk := &postedDesk{}
	router := storedRouter(t, s, desk)
	attention := attentionOver(s, router)

	attention.pass(ctx)
	router.Wait()
	attention.pass(ctx)
	router.Wait()

	if len(desk.posted) != 1 {
		t.Fatalf("notices posted = %d, want the step's one stuck limit notice", len(desk.posted))
	}
	want := "usage limit on acct-stuck-invented with no known reset: its last resume met it again with no reading " +
		"showing the account usable, so waiting does not clear it; step step-alone is held; step_resume with " +
		`{"id":"step-alone"} resumes it, as the MCP tool or as orrery tool step_resume with that JSON on stdin ` +
		"once the account is usable"
	if got := desk.posted[0]; got.Body != want || got.Title != "step step-alone" {
		t.Errorf("step notice = %+v, want title step step-alone and body %q", got, want)
	}
	if err := s.ApplyEngine(ctx, []store.EngineOp{
		store.StepDueResumesClosed{ID: "step-alone"}, store.StepLoop{ID: "step-alone", Round: 1},
	}, claimedAt()); err != nil {
		t.Fatalf("resume the step: %v", err)
	}
	seen := &fakeAttentionRouter{}
	attentionOver(s, seen).pass(ctx)
	if len(seen.seens) != 1 || seen.seens[0].key.Session != "step-alone" {
		t.Errorf("seen reports after the step resumed = %+v, want the step's notice seen", seen.seens)
	}
}

// TestStuckLimitBodyCountsTheChainNotTheLifetimeAttempt: a stuck row's body counts the resumes of its own chain, the
// blind resumes that met the limit again, and not every probe row its target has had.
func TestStuckLimitBodyCountsTheChainNotTheLifetimeAttempt(t *testing.T) {
	t.Parallel()
	row := store.DueResume{Kind: "epic", Target: runnerEpicID, Account: "acct-a", Attempt: 9, Chain: 2, Stuck: true}
	if got := stuckLimitBody(runnerEpicID, row); !strings.Contains(got, ": its last resume met it again") {
		t.Errorf("body of a chain of 2 at attempt 9 = %q, want its last resume", got)
	}
	row.Chain = 4
	if got := stuckLimitBody(runnerEpicID, row); !strings.Contains(got, ": each of its last 3 resumes met it again") {
		t.Errorf("body of a chain of 4 at attempt 9 = %q, want each of its last 3 resumes", got)
	}
}
