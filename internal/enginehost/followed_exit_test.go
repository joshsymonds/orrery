package enginehost

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestFollowedHolderExitedOnItsOwnRecordsItsExit proves that a session on a remote host whose child ends on its own while no
// controller is attached is drained by the next controller as a spool's drain settles it: its row reads failed with the child's
// reason, not done, and its holder directory is cleared.
func TestFollowedHolderExitedOnItsOwnRecordsItsExit(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	first := rig.manager(t)
	dir := t.TempDir()
	id, err := first.Start(t.Context(), StartRequest{Dir: dir, Prompt: nodePrompt, Host: "b"})
	if err != nil {
		t.Fatalf("Start on b: %v", err)
	}
	waitHistory(t, engineOf(first), rig.path, id, "the first reply block", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake reply 1")
	})
	pid := fakePID(t, dir)

	first.Close()
	requireProcessRunning(t, pid)
	// The child is killed while no controller attaches to it, so its holder writes an exit record that says it ended on its own.
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill fake claude %d: %v", pid, err)
	}
	requireGone(t, pid)

	second := rig.manager(t)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the new controller: %v", err)
	}
	holderPath := holderDir(t, rig.fleet.StateDirs["b"], id)
	drained := "the killed session drained: its row failed, not live, and its holder directory gone"
	waitUntil(t, engineOf(second), drained, func() bool {
		row, err := rig.s.EngineSession(t.Context(), id)
		if err != nil || row.State != "failed" || slices.Contains(second.Live(), id) {
			return false
		}
		_, statErr := os.Lstat(holderPath)
		return errors.Is(statErr, os.ErrNotExist)
	})
	history := historyOf(t, rig.path, id)
	if history.State != "failed" || !strings.HasPrefix(history.Reason, "signal: killed") {
		t.Fatalf("state after the drain = %q reason %q, want failed with a reason prefixed signal: killed",
			history.State, history.Reason)
	}
	if len(history.Unfinished) != 0 {
		t.Fatalf("session %s keeps %d unfinished text rows after the drain, want none", id, len(history.Unfinished))
	}
}

// followedStepManager returns a controller manager over rig's store that names b as its other host, with no real timer.
// Its environment is environ, which holds the agents the steps start with. Its Close runs at the end of the test.
func (r reattachRig) followedStepManager(t *testing.T, environ []string) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	m := newHostedManager(t, Config{
		Shell:     sh,
		Claude:    r.claude,
		Environ:   environ,
		StateDir:  r.stateA,
		HostName:  "a",
		Hosts:     map[string]holderhost.Host{"b": r.fleet.Holders["b"]},
		Writer:    r.writer,
		Now:       fixedClock,
		AfterFunc: stepHostNoTimer,
		Store:     r.s,
	})
	t.Cleanup(m.Close)
	return m
}

// followedSteps returns a Steps over rig's store that runs its steps through sessions, with the test's clock and deadline
// timers, and whose host b reads this machine's files.
func (r reattachRig) followedSteps(
	t *testing.T,
	sessions stepSessions,
	worktrees string,
	environ []string,
	clock *watchLoopClock,
	timers *stepDeadlineTimers,
) *Steps {
	t.Helper()
	steps := NewSteps(StepsConfig{
		Sessions:     sessions,
		Store:        r.s,
		Writer:       r.writer,
		Worktrees:    worktrees,
		Environ:      environ,
		Logger:       slog.New(slog.DiscardHandler),
		Now:          clock.now,
		NewTimer:     timers.newTimer,
		GateStateDir: holderRoot(t),
		GateScope:    fakeSystemdRunPath(t),
		Host:         "a",
		Hosts:        hostexec.Map{"a": hostexec.NewLocal(), "b": hostexec.NewLocal()},
	})
	t.Cleanup(steps.Close)
	return steps
}

// TestFollowedHolderReleasedExitAfterResumeKeepsStep proves that a step on a followed host, released at its usage limit, is
// not ended by its released process's exit once the step is resumed. The step is limited on b and its process released.
// The first controller is closed once the released holder's exit is written, and a second controller starts over the same
// store. The step is resumed before the second controller reconciles b, and the reconcile leaves it open. Its resumed turn is
// then released, and the step ends done.
func TestFollowedHolderReleasedExitAfterResumeKeepsStep(t *testing.T) {
	t.Parallel()
	rig := newReattachRig(t)
	repo := stepGitTestRepo(t)
	epic := "synthetic-repo-0a1b2c3/epic-released-exit"
	created := time.Unix(turnStarted, 0)
	if err := rig.s.CreateEpic(t.Context(), store.EpicRow{
		ID: epic, Repository: repo, Host: "b", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	worktrees, home := t.TempDir(), t.TempDir()
	writeStepAgents(t, home)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	clock := &watchLoopClock{at: watchEpoch()}
	timers := &stepDeadlineTimers{}

	first := rig.followedStepManager(t, environ)
	firstSteps := rig.followedSteps(t, first, worktrees, environ, clock, timers)
	start := stepStartReadOnly(repo, "")
	start.Prompt = "LIMIT"
	start.Epic = epic
	id, err := firstSteps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start of a limited step on b: %v", err)
	}
	dir := filepath.Join(worktrees, id)
	pid := fakePID(t, dir)
	waitUntil(t, engineOf(first, firstSteps), "step limited", func() bool {
		return stepRowOf(t, firstSteps, id).LoopLimited
	})
	requireGone(t, pid)
	// The released holder's exit record is written on b, and the first controller is closed before it settles that exit.
	exitPath := filepath.Join(holderDir(t, rig.fleet.StateDirs["b"], id), holder.ExitName)
	waitUntil(t, engineOf(first, firstSteps), "released holder's exit written on b", func() bool {
		_, err := os.Stat(exitPath)
		return err == nil
	})
	first.Close()

	second := rig.followedStepManager(t, environ)
	secondSteps := rig.followedSteps(t, second, worktrees, environ, clock, timers)
	if err := secondSteps.Readopt(t.Context(), second); err != nil {
		t.Fatalf("Readopt: %v", err)
	}
	if err := secondSteps.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the steps: %v", err)
	}
	writeResumeNext(t, dir)
	if err := secondSteps.Resume(t.Context(), id); err != nil {
		t.Fatalf("Resume before the reconcile of b: %v", err)
	}
	requireResumedStart(t, dir)
	if err := second.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile of the second controller: %v", err)
	}
	if row := stepRowOf(t, secondSteps, id); row.End != "" {
		t.Fatalf("End = %q after the reconcile of b, want the step open", row.End)
	}
	releaseResumedTurn(t, dir)
	var row store.StepRow
	waitUntil(t, engineOf(second, secondSteps), "resumed step done", func() bool {
		row = stepRowOf(t, secondSteps, id)
		return row.End != ""
	})
	if row.End != stepLoopEndDone {
		t.Fatalf("End = %q reason %q, want %q", row.End, row.Reason, stepLoopEndDone)
	}
}
