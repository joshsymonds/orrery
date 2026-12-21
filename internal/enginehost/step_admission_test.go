package enginehost

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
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
	start.Epic, start.Role, start.ID = duePassEpic, "task-verifier", "11111111111111111111111111111111"
	results := make(chan error, 2)
	for _, id := range []string{"11111111111111111111111111111111", "22222222222222222222222222222222"} {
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
		if err := <-results; err == nil {
			t.Error("admitted prepared verifier after pause")
		}
	}
	if _, err := f.steps.Start(ctx, start); err == nil {
		t.Error("admitted late start")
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
	other := start
	other.Epic, other.ID = "standalone", "33333333333333333333333333333333"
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
	ops := []store.EngineOp{}
	for _, id := range []string{"running", "limited"} {
		ops = append(ops, store.StepAdd{ID: id, Agent: "verifier", Workspace: duePassRepo, Prompt: "check", Schema: "{}", DoneValue: "done", ReadOnly: true, Epic: duePassEpic, Task: "T1"})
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
	if row, err := f.store.Step(ctx, "running"); err != nil || row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
		t.Errorf("restart end %q %q, %v", row.End, row.Reason, err)
	}
	now := reset.Add(dueGrace)
	newDuePass(f.store, f.steps, &now).Pass(ctx)
	if err := f.steps.Resume(ctx, "limited"); err == nil || errors.Is(err, ErrStepNotLimited) {
		t.Errorf("direct resume = %v", err)
	}
	row, err := f.store.Step(ctx, "limited")
	if err != nil || !row.LoopLimited || row.End != "" || len(allDueRows(t, f.store)) != 1 || sessions.turns.Load() != 0 {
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
