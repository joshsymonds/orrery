package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

const delegateEpic, delegateTask = "delegating-change", "T1"

// delegateWorktree returns a linked worktree of a fresh repository, which a writing step needs.
func delegateWorktree(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "engineer")
	stepGitTestRun(t, stepGitTestRepo(t), "worktree", "add", "--detach", dir)
	return dir
}

// startEngineer starts a Change's writer in dir as the build starts one, and returns its id.
func (f *stepHoldFixture) startEngineer(t *testing.T, dir string) string {
	t.Helper()
	start := stepStartWriting(dir)
	start.Role, start.Epic, start.Task, start.Unjudged = "implementer", delegateEpic, delegateTask, true
	start.Schema = `{"type":"object","properties":{"status":{"type":"string"}},"required":["status"]}`
	start.ReturnCheck = func(context.Context, json.RawMessage) []string { return nil }
	id, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("start engineer: %v", err)
	}
	return id
}

// delegateStart is an unlabelled read-only start that the session caller makes.
func delegateStart(repo, caller string) StepStart {
	start := stepStartReadOnly(repo, "")
	start.Caller = store.EpicCaller{Session: caller}
	return start
}

func (f *stepHoldFixture) startDelegate(t *testing.T, repo, caller string) string {
	t.Helper()
	id, err := f.steps.Start(t.Context(), delegateStart(repo, caller))
	if err != nil {
		t.Fatalf("start delegate of %s: %v", caller, err)
	}
	return id
}

func TestDelegateScopeFollowsTheEngineer(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	repo := delegateWorktree(t)
	engineer := f.startEngineer(t, repo)
	child := f.startDelegate(t, repo, engineer)
	for _, id := range []string{child, f.startDelegate(t, repo, child)} {
		if row := f.status(t, id); row.Epic != delegateEpic || row.Task != delegateTask || row.Role != "" ||
			row.CommandWriter() != (store.CommandWriter{}) {
			t.Fatalf("delegate scope = %q %q, role %q", row.Epic, row.Task, row.Role)
		}
	}
	same := delegateStart(repo, child)
	same.Schema = f.status(t, engineer).Schema
	id, err := f.steps.Start(t.Context(), same)
	if err != nil || f.status(t, id).Role != "" {
		t.Fatalf("copying a schema should convey no writer role: %s, %v", id, err)
	}
	for name, change := range map[string]func(*StepStart){
		"another change": func(s *StepStart) { s.Epic = "elsewhere" },
		"another task":   func(s *StepStart) { s.Task = "T2" },
	} {
		start := delegateStart(repo, child)
		change(&start)
		id, err := f.steps.Start(t.Context(), start)
		if id != "" || !errors.Is(err, ErrDelegate) ||
			connect.CodeOf(stepCommandError(err)) != connect.CodeFailedPrecondition {
			t.Fatalf("%s: start = %q, %v; want ErrDelegate", name, id, err)
		}
	}
	// A specialist outside a Change keeps its own labels.
	specialist := f.start(t)
	if row := f.status(t, f.startDelegate(t, repo, specialist)); row.Epic != "" || row.Task != "" {
		t.Fatalf("specialist's step took scope %q %q", row.Epic, row.Task)
	}
}

func TestEngineerHandoffWaitsForDelegates(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	dir := delegateWorktree(t)
	engineer := f.startEngineer(t, dir)
	child := f.startDelegate(t, dir, engineer)
	nested := f.startDelegate(t, dir, child)
	stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "merged"})
	run := f.loopRun(t, engineer)
	done := session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)}

	run.Return(done)
	stepStartAwait(t, engineOf(f.steps, run), "the handoff to be sent back or accepted", func() bool {
		return len(f.sessions.continuedIDs()) == 1 || f.status(t, engineer).End != ""
	})
	row := f.status(t, engineer)
	check := stepDoneCheck(t, row.Checks, stepLoopDelegatesName)
	if row.End != "" || check.OK || !strings.Contains(check.Detail, child) || !strings.Contains(check.Detail, nested) {
		t.Fatalf("end %q, check %+v; want both running delegates named", row.End, check)
	}

	run.Return(done)
	stepStartAwait(t, engineOf(f.steps, run), "another early handoff", func() bool {
		row := f.status(t, engineer)
		return slices.ContainsFunc(row.Checks, func(c store.StepCheck) bool {
			return c.Round == 2 && c.Name == stepLoopDelegatesName
		}) || row.End != ""
	})
	if end := f.status(t, engineer).End; end != "" || len(f.sessions.continuedIDs()) != 1 {
		t.Fatalf("repeated handoff ended Engineer %q while contributors are working", end)
	}

	for _, id := range []string{child, nested} {
		if err := f.steps.Stop(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	run.Return(done)
	<-run.runDone
	if row = f.status(t, engineer); row.End != stepLoopEndDone {
		t.Fatalf("end %q, checks %+v; want done", row.End, row.Checks)
	}
}

func TestEngineerEndStopsOnlyItsDelegates(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	dir := delegateWorktree(t)
	engineer, other := f.startEngineer(t, dir), f.startEngineer(t, delegateWorktree(t))
	child := f.startDelegate(t, dir, engineer)
	nested := f.startDelegate(t, dir, child)
	kept := f.startDelegate(t, dir, other)
	if err := f.steps.StopForPause(t.Context(), engineer); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{child, nested} {
		if row := f.status(t, id); row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
			t.Fatalf("delegate %s end = %q, %q; want stopped for the pause", id, row.End, row.Reason)
		}
	}
	for _, id := range []string{other, kept} {
		if row := f.status(t, id); row.End != "" || slices.Contains(f.sessions.stoppedIDs(), id) {
			t.Fatalf("step %s of another engineer ended %q", id, row.End)
		}
	}
	if id, err := f.steps.Start(t.Context(), delegateStart(dir, engineer)); id != "" || !errors.Is(err, ErrDelegate) {
		t.Fatalf("start by ended engineer = %q, %v; want ErrDelegate", id, err)
	}
}

// A start that was admitted before its engineer ended stores its row too late for the engineer's end to find it.
func TestDelegateStartedAsEngineerEndsIsStopped(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	dir := delegateWorktree(t)
	engineer := f.startEngineer(t, dir)
	f.sessions.onStart = func() {
		if err := f.writer.Commit(t.Context(), engineer, store.StepEnd{ID: engineer, End: stepStoppedEnd}); err != nil {
			t.Errorf("end engineer: %v", err)
		}
	}
	id, err := f.steps.Start(t.Context(), delegateStart(dir, engineer))
	if id != "" || !errors.Is(err, ErrDelegate) {
		t.Fatalf("start = %q, %v; want ErrDelegate", id, err)
	}
	listed, err := f.steps.Listings(t.Context(), delegateEpic, delegateTask)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range listed {
		if step.End != stepStoppedEnd {
			t.Fatalf("step %s end = %q, want stopped", step.ID, step.End)
		}
	}
}

func TestRestartedEngineerStopsItsDelegates(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	dir := delegateWorktree(t)
	engineer := f.startEngineer(t, dir)
	child := f.startDelegate(t, dir, engineer)
	run := f.loopRun(t, child)
	if err := f.steps.endRestarted(t.Context(), []store.StepRow{func() store.StepRow {
		row := f.status(t, engineer)
		row.End = stepRestartedEnd
		return row
	}()}); err != nil {
		t.Fatal(err)
	}
	<-run.runDone
	f.steps.cleanups.Wait()
	if row := f.status(t, child); row.End != stepStoppedEnd || !strings.Contains(row.Reason, engineer) {
		t.Fatalf("delegate end = %q, %q; want stopped naming its engineer", row.End, row.Reason)
	}
}

func TestDelegateAfterInterruptedStop(t *testing.T) {
	t.Parallel()
	f := newStepHoldFixture(t)
	dir := delegateWorktree(t)
	engineer := f.startEngineer(t, dir)
	child := f.startDelegate(t, dir, engineer)
	nested := f.startDelegate(t, dir, child)
	f.steps.Close()
	// The controller went away after the Engineer's end committed but
	// before cleanup could reach either member.
	if err := f.writer.Commit(t.Context(), engineer, store.StepEnd{
		ID: engineer, End: stepStoppedEnd, Reason: store.ChangePauseReason,
	}); err != nil {
		t.Fatal(err)
	}
	restarted := NewSteps(StepsConfig{
		Sessions: f.sessions, Store: f.store, Writer: f.writer, Logger: f.steps.logger,
		Worktrees: f.worktrees, GateStateDir: gateShortStateDir(t),
	})
	t.Cleanup(restarted.Close)
	adopter := &liveAdopter{live: map[string]bool{child: true, nested: true}, expected: map[string]StepObserver{}}
	if err := restarted.Readopt(t.Context(), adopter); err != nil {
		t.Fatal(err)
	}
	for id := range adopter.live {
		if adopter.observer(id) != nil {
			t.Fatalf("offered orphan %s for adoption", id)
		}
	}
	if err := restarted.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id := range adopter.live {
		if row := f.status(t, id); row.End != stepStoppedEnd || row.Reason != store.ChangePauseReason {
			t.Fatalf("orphan %s ended %q, reason %q", id, row.End, row.Reason)
		}
	}
}
