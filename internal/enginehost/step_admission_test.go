package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Block after host selection and ID reservation, before the checkout and launch.
type preparingSteps struct {
	*store.Store
	ready   chan struct{}
	release chan struct{}
}

func (p *preparingSteps) ChangeBlueprints(ctx context.Context, change string) (store.BlueprintContext, error) {
	select {
	case <-p.release:
	default:
		p.ready <- struct{}{}
		<-p.release
	}
	return p.Store.ChangeBlueprints(ctx, change)
}

func TestPauseAdmissionPreparedStarts(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newStepCtlFixture(t)
	createDuePassEpic(t, f.store)
	svc := epicService{epics: f.store, steps: f.steps}
	p := &preparingSteps{Store: f.store, ready: make(chan struct{}, 2), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(p.release) })
	defer release()
	f.steps.store = p
	start := stepStartReadOnly(stepGitTestRepo(t), "HEAD")
	start.Epic, start.Role, start.ID = duePassEpic, "task-verifier", stepA
	results := make(chan error, 2)
	for _, id := range []string{stepA, stepB} {
		req := start
		req.ID = id
		go func() {
			_, err := f.steps.Start(ctx, req)
			results <- err
		}()
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	for range 2 {
		select {
		case <-p.ready:
		case err := <-results:
			t.Fatalf("start returned before preparation: %v", err)
		case <-guard:
			t.Fatal("waiting for parallel preparation")
		}
	}
	if _, err := svc.PauseEpic(ctx, connect.NewRequest(&v1.PauseEpicRequest{Id: duePassEpic})); err != nil {
		t.Fatal(err)
	}
	release()
	for range 2 {
		if err := <-results; !errors.Is(err, store.ErrChangePaused) {
			t.Errorf("prepared verifier admission after pause: %v", err)
		}
	}
	if _, err := f.steps.Start(ctx, start); !errors.Is(err, store.ErrChangePaused) {
		t.Errorf("late admission: %v", err)
	}
	if got := f.sessions.startCalls(); got != 0 {
		t.Fatalf("model starts after pause = %d, want zero", got)
	}
	if rows, err := f.steps.List(ctx, duePassEpic, ""); err != nil || len(rows) != 0 {
		t.Fatalf("refused work stored rows %v, %v", rows, err)
	}
	if entries, err := os.ReadDir(f.worktrees); err != nil || len(entries) != 0 {
		t.Fatalf("leaked checkout %v, %v", entries, err)
	}
	createSummaryEpic(t, f.store, summaryEpicA, duePassStamp)
	other := start
	other.Epic, other.ID = summaryEpicA, stepC
	if _, err := f.steps.Start(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ResumeEpic(ctx, connect.NewRequest(&v1.ResumeEpicRequest{Id: duePassEpic})); err != nil {
		t.Fatal(err)
	}
	if _, err := f.steps.Start(ctx, start); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PauseEpic(ctx, connect.NewRequest(&v1.PauseEpicRequest{Id: duePassEpic})); err != nil {
		t.Fatal(err)
	}
	row, err := f.store.Step(ctx, start.ID)
	if err != nil || row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
		t.Fatalf("admitted step end %q %q, %v", row.End, row.Reason, err)
	}
	if row, err = f.store.Step(ctx, other.ID); err != nil || row.End != "" {
		t.Fatalf("unrelated end %q, %v", row.End, err)
	}
}

type resumeSessions struct {
	*stepCtlSessions
	turns atomic.Int32
}

func (s *resumeSessions) Continue(context.Context, string, StepPrompt) error {
	s.turns.Add(1)
	return nil
}

func TestPauseAdmissionRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newStepCtlFixture(t)
	createDuePassEpic(t, f.store)
	sessions := &resumeSessions{stepCtlSessions: f.sessions}
	f.steps.sessions = sessions
	at := time.Unix(duePassStamp, 0)
	reset := at.Add(time.Hour)
	ops := make([]store.EngineOp, 0, 3)
	for _, id := range []string{"running", "limited"} {
		ops = append(
			ops,
			store.StepAdd{
				ID:        id,
				Agent:     "verifier",
				Workspace: duePassRepo,
				Prompt:    "check",
				Schema:    "{}",
				DoneValue: "done",
				ReadOnly:  true,
				Epic:      duePassEpic,
				Task:      "T1",
			},
		)
	}
	ops = append(ops, store.StepLoop{ID: "limited", Limited: true, LimitKind: "usage", LimitResets: reset})
	if err := f.store.ApplyEngine(ctx, ops, at); err != nil {
		t.Fatal(err)
	}
	freeDuePassTurnToLimit(t, f.store, claimDuePassTurn(t, f.store), reset)
	if err := f.store.PauseEpic(ctx, duePassEpic, store.Maker{By: store.MakerOwner}, at); err != nil {
		t.Fatal(err)
	}
	adopter := &liveAdopter{live: map[string]bool{"running": true}, expected: map[string]StepObserver{}}
	if err := f.steps.Readopt(ctx, adopter); err != nil {
		t.Fatal(err)
	}
	if adopter.observer("running") != nil {
		t.Error("registered paused holder for prompt replay")
	}
	if err := f.steps.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	row, err := f.store.Step(ctx, "running")
	if err != nil || row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
		t.Errorf("restart end %q %q, %v", row.End, row.Reason, err)
	}
	now := reset.Add(dueGrace)
	newDuePass(f.store, f.steps, &now).Pass(ctx)
	if err := f.steps.Resume(ctx, "limited"); !errors.Is(err, store.ErrChangePaused) {
		t.Errorf("direct resume = %v", err)
	}
	row, err = f.store.Step(ctx, "limited")
	if err != nil || !row.LoopLimited || row.End != "" || len(allDueRows(t, f.store)) != 1 ||
		sessions.turns.Load() != 0 {
		t.Fatalf("limited=%v end=%q starts=%d err=%v", row.LoopLimited, row.End, sessions.turns.Load(), err)
	}
	svc := epicService{epics: f.store, steps: f.steps}
	if _, err = svc.ResumeEpic(ctx, connect.NewRequest(&v1.ResumeEpicRequest{Id: duePassEpic})); err != nil {
		t.Fatal(err)
	}
	if sessions.turns.Load() != 1 || len(allDueRows(t, f.store)) != 0 {
		t.Fatalf("resume starts=%d, due=%v", sessions.turns.Load(), allDueRows(t, f.store))
	}
}

// A pause queued during session startup must wait for registration. Exercise
// cancellation at that exact point, then let a real pause drain the loop.
func TestPauseAdmissionLaunching(t *testing.T) {
	t.Parallel()
	f := newStepCtlFixture(t)
	createDuePassEpic(t, f.store)
	ctx := t.Context()
	start := stepStartReadOnly(stepGitTestRepo(t), "HEAD")
	start.Epic, start.ID = duePassEpic, stepLoopID
	entered, unblock := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(unblock) })
	defer release()
	f.sessions.onStart = func() { close(entered); <-unblock }
	started := make(chan error, 1)
	go func() { _, err := f.steps.Start(ctx, start); started <- err }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-entered:
	case err := <-started:
		t.Fatalf("start returned early: %v", err)
	case <-guard:
		t.Fatal("start never reached launch")
	}
	synctest.Test(t, func(t *testing.T) {
		pauseCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- f.store.PauseEpic(pauseCtx, duePassEpic, store.Maker{By: store.MakerOwner}, time.Now())
		}()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("pause crossed launch: %v", err)
		default:
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel pause: %v", err)
		}
	})
	if duePassEpicPaused(t, f.store) {
		t.Fatal("pause durable before launch completed")
	}
	svc := epicService{epics: f.store, steps: f.steps}
	paused := make(chan error, 1)
	go func() {
		_, err := svc.PauseEpic(ctx, connect.NewRequest(&v1.PauseEpicRequest{Id: duePassEpic}))
		paused <- err
	}()
	release()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if err := <-paused; err != nil {
		t.Fatal(err)
	}
	row, err := f.store.Step(ctx, start.ID)
	if err != nil || row.Reason != store.ChangePauseReason || len(f.sessions.stoppedIDs()) != 1 {
		t.Fatalf("end=%s reason=%s stops=%v err=%v", row.End, row.Reason, f.sessions.stoppedIDs(), err)
	}
}

func TestPauseAdmissionContinuation(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	f.run.epic = duePassEpic
	createDuePassEpic(t, f.store)
	freeDuePassTurnToLimit(t, f.store, claimDuePassTurn(t, f.store), time.Unix(probeResetUnix, 0))
	if release, err := f.store.AdmitModel(
		t.Context(),
		duePassEpic,
		store.NewModelWork,
	); !errors.Is(
		err,
		store.ErrChangePaused,
	) {
		if release != nil {
			release()
		}
		t.Fatalf("new unit during limit: %v", err)
	}
	if err := f.store.PauseEpic(t.Context(), duePassEpic, store.Maker{By: store.MakerOwner}, time.Now()); err != nil {
		t.Fatal(err)
	}
	err := f.run.continueStep(t.Context(), StepPrompt{Text: "continue", Sender: store.PromptSenderEngine})
	if !errors.Is(err, store.ErrChangePaused) || len(f.sessions.continuedTexts()) != 0 {
		t.Fatalf("follow-up launched %v, %v", f.sessions.continuedTexts(), err)
	}
	row, err := f.store.Step(t.Context(), stepLoopID)
	if err != nil || row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
		t.Fatalf("follow-up end %q %q, %v", row.End, row.Reason, err)
	}
	if head, err := f.store.Epic(t.Context(), duePassEpic); err != nil || head.PauseSource != "owner" {
		t.Fatalf("source=%q, %v", head.PauseSource, err)
	}
}

func TestPauseAdmissionJudge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := NewHaiku(
		HaikuConfig{Claude: haikuWriteFake(t, dir, haikuFake{stdout: haikuSuccessLine}), Environ: haikuEnviron()},
	)
	f := newJudgeLoopFixture(t, h, func(cfg *stepRunConfig) { cfg.epic = duePassEpic })
	createDuePassEpic(t, f.store)
	if err := f.store.PauseEpic(t.Context(), duePassEpic, store.Maker{By: store.MakerOwner}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.run.judgeReturn(t.Context(), 1, []byte(`{"status":"DONE"}`), "", stepLoopDone, nil)
	if _, err := os.Stat(filepath.Join(dir, "runs")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("judge ran under pause: %v", err)
	}
	row, err := f.store.Step(t.Context(), stepLoopID)
	if err != nil || row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
		t.Fatalf("judge end %q %q, %v", row.End, row.Reason, err)
	}
}

func TestPauseAdmissionProofRefusal(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", stepLoopID} {
		steps := &evidenceRunSteps{judges: []evidenceRunJudge{{err: store.ErrChangePaused}}}
		model := ProofModel{Steps: steps, Start: StepStart{ID: id, Epic: duePassEpic}}
		_, err := model.startJudge(t.Context(), model.Start)
		if !errors.Is(err, store.ErrChangePaused) || !errors.Is(err, proof.ErrUnavailable) {
			t.Errorf("id=%q lost transient pause: %v", id, err)
		}
	}
}

func TestPauseAdmissionEvidenceRefusal(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	evidenceRunSeed(t, st, t.TempDir(), evidenceRunItem(), evidenceRunItem())
	steps := &taskVersionRecordingSteps{EvidenceSteps: &evidenceRunSteps{judges: []evidenceRunJudge{
		{err: store.ErrChangePaused}, evidenceRunHolds(),
	}}}
	ev := evidenceRunNew(t, st, steps)
	// The pause ended just before the launch refusal reached the judge.
	id, reason := ev.startJudge(t.Context(), "/repo", carryTestRun("run", "rev"), 1)
	starts := steps.recorded()
	if id == "" || reason != "" || len(starts) != 2 || starts[0].ID != starts[1].ID {
		t.Fatalf("judge=%q refusal=%q starts=%d", id, reason, len(starts))
	}
}

// Hold the stop pass after commit. A resume must wait without blocking
// ordinary launch refusals, even if the pause caller has gone away.
type drainingSteps struct {
	*pauseSteps
	draining chan struct{}
	proceed  chan struct{}
}

func (s *drainingSteps) StopForPause(ctx context.Context, id string) error {
	close(s.draining)
	<-s.proceed
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.pauseSteps.StopForPause(ctx, id)
}

func TestPauseAdmissionDrain(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	createDuePassEpic(t, st)
	steps := &drainingSteps{
		pauseSteps: &pauseSteps{rows: []store.StepRow{{ID: stepA, Epic: duePassEpic}}},
		draining:   make(chan struct{}), proceed: make(chan struct{}),
	}
	proceed := sync.OnceFunc(func() { close(steps.proceed) })
	defer proceed()
	svc := epicService{epics: st, steps: steps}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := svc.PauseEpic(ctx, connect.NewRequest(&v1.PauseEpicRequest{Id: duePassEpic}))
		done <- err
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-steps.draining:
	case err := <-done:
		t.Fatalf("pause did not reach stop: %v", err)
	case <-guard:
		t.Fatal("waiting for stop")
	}
	cancel()
	if release, err := st.AdmitModel(
		t.Context(),
		duePassEpic,
		store.NewModelWork,
	); !errors.Is(
		err,
		store.ErrChangePaused,
	) {
		if release != nil {
			release()
		}
		t.Fatalf("admission during stop: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		resume, abort := context.WithCancel(t.Context())
		defer abort()
		result := make(chan error, 1)
		go func() {
			result <- st.ResumeEpic(resume, duePassEpic, store.Maker{By: store.MakerOwner}, time.Now())
		}()
		synctest.Wait()
		abort()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Errorf("resume crossed stop: %v", err)
		}
	})
	proceed()
	<-done // A disconnected caller may lose its reply.
	if !duePassEpicPaused(t, st) || len(steps.stopped()) != 1 {
		t.Fatalf("paused=%v stops=%v", duePassEpicPaused(t, st), steps.stopped())
	}
	if _, err := svc.ResumeEpic(t.Context(), connect.NewRequest(&v1.ResumeEpicRequest{Id: duePassEpic})); err != nil {
		t.Fatal(err)
	}
}

func TestPauseAdmissionGatherer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"cat", "marker"})
	steps := &evidenceRunSteps{judges: []evidenceRunJudge{{err: store.ErrChangePaused}}}
	g := gathererTestRunner(t, st, steps, &captureTestDeliveries{}, gathererTestRoles)
	if _, _, running, err := g.takeUp(ctx, gathererTestEpic); running || !errors.Is(err, store.ErrChangePaused) {
		t.Fatalf("gatherer running=%t, error=%v", running, err)
	}
	flow, err := st.EpicFlow(ctx, gathererTestEpic)
	if err != nil {
		t.Fatal(err)
	}
	if got := flow.Underway.Unserved; len(got) != 0 {
		t.Fatalf("pause reported a gatherer stall: %+v", got)
	}
	run, err := st.EvidenceRun(ctx, "brief-1")
	if err != nil || run.State != store.RunWaiting || run.Gatherer != "" {
		t.Fatalf("brief state=%s, gatherer=%q, err=%v", run.State, run.Gatherer, err)
	}
}

func TestPauseAdmissionLimitKeepsReturn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	reply := strings.Replace(haikuSuccessLine, `{"verdict":"ok"}`, string(judgeLoopVerdict("met", "complete").raw), 1)
	h := NewHaiku(HaikuConfig{Claude: haikuWriteFake(t, dir, haikuFake{stdout: reply}), Environ: haikuEnviron()})
	f := newJudgeLoopFixture(t, h, func(cfg *stepRunConfig) { cfg.epic = duePassEpic })
	createDuePassEpic(t, f.store)
	freeDuePassTurnToLimit(t, f.store, claimDuePassTurn(t, f.store), time.Unix(probeResetUnix, 0))
	f.run.judgeReturn(t.Context(), 1, []byte(`{"status":"DONE"}`), "", stepLoopDone, nil)
	row := f.row(t)
	if row.End != stepLoopEndDone || len(row.Verdicts) != 1 || row.Verdicts[0].Verdict != stepJudgeVerdictMet {
		t.Fatalf("finished return lost during limit: %s %q %+v", row.End, row.Reason, row.Verdicts)
	}
}

func TestPauseAdmissionLimitReadopts(t *testing.T) {
	t.Parallel()
	f := newStepCtlFixture(t)
	createDuePassEpic(t, f.store)
	step := store.StepAdd{ID: stepLoopID, Agent: "verifier", Workspace: duePassRepo, Prompt: "check", Schema: "{}",
		DoneValue: "done", ReadOnly: true, Epic: duePassEpic, Task: "T1"}
	if err := f.store.ApplyEngine(t.Context(), []store.EngineOp{step}, time.Unix(duePassStamp, 0)); err != nil {
		t.Fatal(err)
	}
	freeDuePassTurnToLimit(t, f.store, claimDuePassTurn(t, f.store), time.Unix(probeResetUnix, 0))
	adopter := &liveAdopter{live: map[string]bool{stepLoopID: true}, expected: map[string]StepObserver{}}
	if err := f.steps.Readopt(t.Context(), adopter); err != nil {
		t.Fatal(err)
	}
	if adopter.observer(stepLoopID) == nil {
		t.Fatal("lost running holder at usage limit")
	}
}
