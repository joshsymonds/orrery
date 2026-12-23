package enginehost

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// sweepTestHost is the host name the sweep tests sweep. The fixtures resolve every name to this machine.
const sweepTestHost = "sweep-test-host"

// sweepTestAddHeld is a host whose first git worktree add makes its worktree and then holds its answer until release is
// closed. added is closed when that add has made the worktree, so a test sees a start in flight with its entry in
// place. path is that worktree's path, set before added closes.
type sweepTestAddHeld struct {
	hostexec.Host

	path    string
	added   chan struct{}
	release chan struct{}
	once    sync.Once
}

// Git runs call on the local host. The first git worktree add holds its answer until release is closed.
func (h *sweepTestAddHeld) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	out, err := h.Host.Git(ctx, call)
	if slices.Equal(call.Args[:min(2, len(call.Args))], []string{"worktree", "add"}) {
		h.once.Do(func() {
			h.path = call.Args[3] // worktree add --detach path commit
			close(h.added)
			<-h.release
		})
	}
	return out, err
}

// sweepTestHeldHosts resolves every name to one sweepTestAddHeld.
type sweepTestHeldHosts struct {
	host *sweepTestAddHeld
}

// Host returns the held host, whatever name it is asked for.
func (h sweepTestHeldHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// TestStepWorktreeSweepRemovesOrphanEntriesAndCountsThem checks that a sweep of a host's step worktrees directory
// removes each entry no open step holds and no start is making, and counts it: a worktree the repository named by its
// .git file lists, and a directory with no .git entry that an add stopped part way left.
func TestStepWorktreeSweepRemovesOrphanEntriesAndCountsThem(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	const listedID = "0badc0de0badc0de0badc0de0badc0de"
	const halfMadeID = "5eed5eed5eed5eed5eed5eed5eed5eed"
	listed := filepath.Join(f.worktrees, listedID)
	stepGitTestRun(t, repo, "worktree", "add", "--detach", listed, revision)
	halfMade := filepath.Join(f.worktrees, halfMadeID)
	stepGitTestWrite(t, halfMade, "stray.txt", "stray\n")

	sweep, err := f.steps.SweepWorktrees(t.Context(), sweepTestHost)
	if err != nil {
		t.Fatalf("SweepWorktrees: %v", err)
	}
	if sweep.Removed != 2 || sweep.Kept != 0 || len(sweep.Foreign) != 0 {
		t.Errorf("SweepWorktrees removed %d, kept %d, foreign %v; want 2, 0 and none",
			sweep.Removed, sweep.Kept, sweep.Foreign)
	}
	if !stepStartGone(listed) || !stepStartGone(halfMade) {
		t.Errorf("the orphan entries %s and %s are still there", listed, halfMade)
	}
	if list := stepGitTestRun(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, listed) {
		t.Errorf("the repository still lists the removed worktree %s:\n%s", listed, list)
	}
}

// TestStepWorktreeSweepKeepsAnOpenStepsEntry checks that a sweep keeps the worktree of a step whose row is open, even
// though a repository lists that worktree and its .git file is sound, so the sweep would otherwise remove it.
func TestStepWorktreeSweepKeepsAnOpenStepsEntry(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	const id = "c0ffeec0ffeec0ffeec0ffeec0ffee00"
	wt := filepath.Join(f.worktrees, id)
	stepGitTestRun(t, repo, "worktree", "add", "--detach", wt, revision)
	ops := []store.EngineOp{
		store.EngineAdd{ID: id, Dir: wt, State: "working", Kind: store.KindStep},
		store.StepAdd{
			ID: id, Agent: "reviewer", Prompt: "look", Schema: stepLoopSchema, Workspace: repo, Revision: revision,
			ReadOnly: true, DoneValue: stepLoopDone, Worktree: wt, Host: sweepTestHost,
		},
	}
	if err := f.steps.writer.Commit(t.Context(), id, ops...); err != nil {
		t.Fatalf("store the open step: %v", err)
	}

	sweep, err := f.steps.SweepWorktrees(t.Context(), sweepTestHost)
	if err != nil {
		t.Fatalf("SweepWorktrees: %v", err)
	}
	if sweep.Kept != 1 || sweep.Removed != 0 || len(sweep.Foreign) != 0 {
		t.Errorf("SweepWorktrees kept %d, removed %d, foreign %v; want 1, 0 and none",
			sweep.Kept, sweep.Removed, sweep.Foreign)
	}
	if stepStartGone(wt) {
		t.Errorf("the open step's worktree %s was removed", wt)
	}
}

// TestStepWorktreeSweepKeepsAnInFlightStartsEntry checks that a sweep keeps the worktree of a start still in flight.
// The start's add has made the worktree and its answer is held, so the start holds its id and the sweep leaves the
// entry as it is. Once the answer comes back the start finishes under its id.
func TestStepWorktreeSweepKeepsAnInFlightStartsEntry(t *testing.T) {
	t.Parallel()
	host := &sweepTestAddHeld{Host: hostexec.NewLocal(), added: make(chan struct{}), release: make(chan struct{})}
	f := newStepStartFixtureOn(t, sweepTestHeldHosts{host: host})
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	start := stepStartReadOnly(repo, revision)
	type started struct {
		id  string
		err error
	}
	done := make(chan started, 1)
	go func() {
		got, err := f.steps.Start(t.Context(), start)
		done <- started{id: got, err: err}
	}()
	select {
	case <-host.added:
	case got := <-done:
		t.Fatalf("Start returned (%q, %v) before its add was held", got.id, got.err)
	}
	wt := host.path

	sweep, sweepErr := f.steps.SweepWorktrees(t.Context(), sweepTestHost)
	close(host.release)
	got := <-done
	if sweepErr != nil {
		t.Fatalf("SweepWorktrees: %v", sweepErr)
	}
	if sweep.Kept != 1 || sweep.Removed != 0 || len(sweep.Foreign) != 0 {
		t.Errorf("SweepWorktrees kept %d, removed %d, foreign %v; want 1, 0 and none",
			sweep.Kept, sweep.Removed, sweep.Foreign)
	}
	if stepStartGone(wt) {
		t.Errorf("the in-flight start's worktree %s was removed", wt)
	}
	if got.err != nil || wt != filepath.Join(f.worktrees, got.id) {
		t.Errorf("Start = (%q, %v) with worktree %s, want nil and its worktree under %s",
			got.id, got.err, wt, f.worktrees)
	}
}

// TestStepWorktreeSweepLeavesAForeignEntryAndReportsIt checks that a sweep leaves an entry whose .git names a
// repository that does not list it: the entry and what it holds are untouched, and the sweep counts it as foreign with
// why, and logs a warning that names its path.
func TestStepWorktreeSweepLeavesAForeignEntryAndReportsIt(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	var logs bytes.Buffer
	f.steps.logger = slog.New(slog.NewTextHandler(&logs, nil))
	repo := stepGitTestRepo(t)
	// The repository has an admin entry named ghost, whose commondir names the repository but which lists no directory.
	ghost := filepath.Join(repo, ".git", "worktrees", "ghost")
	stepGitTestWrite(t, ghost, "commondir", "../..\n")
	const id = "f0e1d2c3b4a5968778695a4b3c2d1e0f"
	path := filepath.Join(f.worktrees, id)
	stepGitTestWrite(t, path, ".git", "gitdir: "+ghost+"\n")
	stepGitTestWrite(t, path, "notes.txt", "notes\n")

	sweep, err := f.steps.SweepWorktrees(t.Context(), sweepTestHost)
	if err != nil {
		t.Fatalf("SweepWorktrees: %v", err)
	}
	if sweep.Removed != 0 || sweep.Kept != 0 || len(sweep.Foreign) != 1 {
		t.Fatalf("SweepWorktrees removed %d, kept %d, foreign %v; want 0, 0 and one foreign entry",
			sweep.Removed, sweep.Kept, sweep.Foreign)
	}
	if sweep.Foreign[0].Path != path || sweep.Foreign[0].Why == "" {
		t.Errorf("foreign entry = %+v, want path %s and a reason", sweep.Foreign[0], path)
	}
	if notes, readErr := os.ReadFile(filepath.Join(path, "notes.txt")); readErr != nil || string(notes) != "notes\n" {
		t.Errorf("notes.txt = %q, %v, want it left as it was", notes, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(path, ".git")); statErr != nil {
		t.Errorf("the foreign entry's .git file was touched: %v", statErr)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), path) {
		t.Errorf("the sweep logged %q, want a warning that names %s", logs.String(), path)
	}
}
