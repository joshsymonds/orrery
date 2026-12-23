package enginehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// duePassStep is the step the fake-steps tests give a due row, in the workspace duePassRepo.
const (
	duePassStep = "due-pass-step"
	duePassRepo = "/work/synthetic-repo"
	// duePassStamp is the time, in unix seconds, the store writes of these tests carry.
	duePassStamp int64 = 1_700_000_000
)

// dueStepCall is one AutoResume a scriptedDueSteps was asked for.
type dueStepCall struct {
	id     string
	resets int64
	probe  bool
}

// scriptedDueSteps is the DueSteps a test hands a DuePass when no step runs. Each AutoResume is recorded and returns err.
type scriptedDueSteps struct {
	err   error
	calls []dueStepCall
}

// AutoResume records the call and returns the scripted error.
func (s *scriptedDueSteps) AutoResume(_ context.Context, id string, resets time.Time) error {
	s.calls = append(s.calls, dueStepCall{id: id, resets: resets.Unix()})
	return s.err
}

// ProbeResume records the call, with since as its resets and probe set, and returns the scripted error.
func (s *scriptedDueSteps) ProbeResume(_ context.Context, id string, since time.Time) error {
	s.calls = append(s.calls, dueStepCall{id: id, resets: since.Unix(), probe: true})
	return s.err
}

// passCountingStore is the DueStore a test hands a DuePass to see each pass: every DueResumes sends on passes.
type passCountingStore struct {
	*store.Store
	passes chan struct{}
}

// DueResumes sends on passes and reads the due rows of the store.
func (p passCountingStore) DueResumes(ctx context.Context) ([]store.DueResume, error) {
	p.passes <- struct{}{}
	return p.Store.DueResumes(ctx)
}

// newDuePass returns a DuePass over st and steps whose clock reads the time *at.
func newDuePass(st DueStore, steps DueSteps, at *time.Time) *DuePass {
	return NewDuePass(DuePassConfig{Store: st, Steps: steps, Now: func() time.Time { return *at }})
}

// allDueRows returns every due row st stores that is still due.
func allDueRows(t *testing.T, st *store.Store) []store.DueResume {
	t.Helper()
	rows, err := st.DueResumes(t.Context())
	if err != nil {
		t.Fatalf("DueResumes: %v", err)
	}
	return rows
}

// addDueStep stores an open step row of id whose loop is limited until resets, so its due row is due. The row has no
// loop, so a test that uses it gives the pass a Steps that runs none.
func addDueStep(t *testing.T, st *store.Store, id string, resets time.Time) {
	t.Helper()
	if err := st.ApplyEngine(t.Context(), []store.EngineOp{
		store.StepAdd{
			ID: id, Agent: "implementer", Prompt: "synthetic prompt", Schema: "{}", Workspace: duePassRepo,
			ReadOnly: true, DoneValue: "done",
		},
		store.StepLoop{ID: id, Limited: true, LimitKind: "usage", LimitResets: resets},
	}, time.Unix(duePassStamp, 0)); err != nil {
		t.Fatalf("add limited step %s: %v", id, err)
	}
}

// TestDuePassResumesPastDueStepOnceAtResetPlusGrace covers R1: a step row whose reset has passed by 60 s is resumed by
// one pass, and a pass 59 s past the reset resumes nothing.
func TestDuePassResumesPastDueStepOnceAtResetPlusGrace(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "LIMIT")
	dir := filepath.Join(rig.worktrees, id)
	pid := fakePID(t, dir)
	waitUntil(
		t,
		engineOf(rig.manager, rig.steps),
		"step limited",
		func() bool { return stepRowOf(t, rig.steps, id).LoopLimited },
	)
	requireGone(t, pid)
	writeResumeNext(t, dir)
	at := time.Unix(probeResetUnix, 0).Add(dueGrace - time.Second)
	pass := newDuePass(rig.store, rig.steps, &at)

	pass.Pass(t.Context())
	if got := dueResumesOf(t, rig, id); len(got) != 1 {
		t.Fatalf("due rows at reset+59s = %+v, want the row still due", got)
	}
	if got := resumePromptEventsOf(t, rig, id); len(got) != 0 {
		t.Fatalf("resume prompts at reset+59s = %d, want none", len(got))
	}
	if !stepRowOf(t, rig.steps, id).LoopLimited {
		t.Fatal("LoopLimited = false at reset+59s, want the step still limited")
	}

	at = at.Add(time.Second)
	pass.Pass(t.Context())
	if got := dueResumesOf(t, rig, id); len(got) != 0 {
		t.Fatalf("due rows at reset+60s = %+v, want none", got)
	}
	requireResumedStart(t, dir)
	waittest.Until(t, nil, "resume prompt delivered once", func() bool { return resumePromptsLogged(t, dir) == 1 })
	if got := resumePromptEventsOf(t, rig, id); len(got) != 1 {
		t.Fatalf("resume prompts stored at reset+60s = %d, want one", len(got))
	}

	at = at.Add(time.Minute)
	pass.Pass(t.Context())
	if got := resumePromptEventsOf(t, rig, id); len(got) != 1 {
		t.Fatalf("resume prompts after a later pass = %d, want still one", len(got))
	}
	releaseResumedTurn(t, dir)
	waitUntil(
		t,
		engineOf(rig.manager, rig.steps),
		"resumed step done",
		func() bool { return stepRowOf(t, rig.steps, id).End != "" },
	)
	if row := stepRowOf(t, rig.steps, id); row.End != stepLoopEndDone {
		t.Fatalf("End = %q reason %q, want %q", row.End, row.Reason, stepLoopEndDone)
	}
}

// TestDuePassResumesPastDueStepAfterRestart covers R1: a fresh pass after a restart resumes a step whose reset passed
// while orreryd was down, and logs no error.
func TestDuePassResumesPastDueStepAfterRestart(t *testing.T) {
	t.Parallel()
	rig := newStepsRig(t, nil)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	id := startLimitProbe(t, rig, repo, revision, "LIMIT")
	dir := filepath.Join(rig.worktrees, id)
	pid := fakePID(t, dir)
	waitUntil(
		t,
		engineOf(rig.manager, rig.steps),
		"step limited",
		func() bool { return stepRowOf(t, rig.steps, id).LoopLimited },
	)
	requireGone(t, pid)
	writeResumeNext(t, dir)

	var logs bytes.Buffer
	_, steps := restartLimitedStep(t, rig, &logs)
	at := time.Unix(probeResetUnix, 0).Add(dueGrace)
	newDuePass(rig.store, steps, &at).Pass(t.Context())

	if got := dueResumesOf(t, rig, id); len(got) != 0 {
		t.Fatalf("due rows after the restarted pass = %+v, want none", got)
	}
	requireResumedStart(t, dir)
	waittest.Until(t, nil, "resume prompt delivered once", func() bool { return resumePromptsLogged(t, dir) == 1 })
	releaseResumedTurn(t, dir)
	waitUntil(
		t,
		engineOf(rig.manager, rig.steps, steps),
		"resumed step done",
		func() bool { return stepRowOf(t, rig.steps, id).End != "" },
	)
	requireNoLoggedError(t, &logs)
}

// TestDuePassSettlesStepRowByResumeError covers R1: the outcome of a step row follows the error AutoResume returns. A
// failed resume leaves the row due. A step that is not limited, has ended, or has no row closes it with no resume.
func TestDuePassSettlesStepRowByResumeError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		err    error
		closed bool
	}{
		{name: "failed resume", err: errors.New("synthetic continue failure"), closed: false},
		{name: "not limited", err: ErrStepNotLimited, closed: true},
		{name: "ended", err: ErrStepNotRunning, closed: true},
		{name: "no row", err: fmt.Errorf("step %s: %w", duePassStep, store.ErrNoStep), closed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st, _ := openStore(t)
			resets := time.Unix(probeResetUnix, 0)
			addDueStep(t, st, duePassStep, resets)
			steps := &scriptedDueSteps{err: tc.err}
			at := resets.Add(dueGrace)

			newDuePass(st, steps, &at).Pass(t.Context())
			want := []dueStepCall{{id: duePassStep, resets: resets.Unix()}}
			if len(steps.calls) != 1 || steps.calls[0] != want[0] {
				t.Fatalf("AutoResume calls = %+v, want %+v", steps.calls, want)
			}
			rows := allDueRows(t, st)
			if tc.closed && len(rows) != 0 {
				t.Fatalf("due rows = %+v, want the row closed", rows)
			}
			if !tc.closed && len(rows) != 1 {
				t.Fatalf("due rows = %+v, want the row still due", rows)
			}
		})
	}
}

// TestDuePassRetriesAFailedResumeOnTheNextPass covers R1: a failed resume leaves its row due, and the next pass
// resumes it for the same reset.
func TestDuePassRetriesAFailedResumeOnTheNextPass(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	resets := time.Unix(probeResetUnix, 0)
	addDueStep(t, st, duePassStep, resets)
	steps := &scriptedDueSteps{err: errors.New("synthetic continue failure")}
	at := resets.Add(dueGrace)
	pass := newDuePass(st, steps, &at)

	pass.Pass(t.Context())
	if rows := allDueRows(t, st); len(rows) != 1 {
		t.Fatalf("due rows after the failed resume = %+v, want the row still due", rows)
	}
	steps.err = nil
	at = at.Add(5 * time.Second)
	pass.Pass(t.Context())
	call := dueStepCall{id: duePassStep, resets: resets.Unix()}
	if len(steps.calls) != 2 || steps.calls[0] != call || steps.calls[1] != call {
		t.Fatalf("AutoResume calls = %+v, want the step resumed again for reset %d on the next pass", steps.calls,
			resets.Unix())
	}
}

// TestDuePassRunsAPassAtStartAndOnEachWake covers R1: Run passes once when it starts and once for each wake, until its
// context ends.
func TestDuePassRunsAPassAtStartAndOnEachWake(t *testing.T) {
	t.Parallel()
	st, _ := openStore(t)
	passes := make(chan struct{}, 4)
	at := time.Unix(probeResetUnix, 0)
	pass := NewDuePass(DuePassConfig{
		Store: passCountingStore{Store: st, passes: passes}, Steps: &scriptedDueSteps{},
		Now: func() time.Time { return at }, NewTimer: neverTimer,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		pass.Run(ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	awaitPass(t, passes, done, "the pass at start")
	pass.Wake()
	awaitPass(t, passes, done, "the pass on the wake")
	cancel()
	<-done
	if got := len(passes); got != 0 {
		t.Fatalf("passes after Run returned = %d, want none", got)
	}
}

// awaitPass waits for a pass to be sent on passes. It has no deadline of its own, and fails at once, naming what, when
// done, the end of the Run that passes, closes first.
func awaitPass(t *testing.T, passes, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-passes:
	case <-done:
		select {
		case <-passes:
		default:
			t.Fatalf("%s never happened: Run returned first", what)
		}
	}
}
