package enginehost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNodeRestarted is the error restartingHost's cut git worktree add returns, and errNodeAway the one each call after
// it returns until the host is back.
var (
	errNodeRestarted = errors.New("the node restarted during the work, so it was not carried out again")
	errNodeAway      = errors.New("the host is unavailable")
)

// restartingHost is this machine as a node that restarts during a git worktree add. The first add reaches git, which
// makes the worktree, and its answer is lost: the call returns errNodeRestarted. From then the host is away, and its
// Git and Lstat, the calls a start makes after its add, return errNodeAway until back is called.
type restartingHost struct {
	hostexec.Host

	mu   sync.Mutex
	cut  bool
	away bool
}

// Git runs call on the local host. The first git worktree add runs too, and then returns errNodeRestarted and leaves
// the host away. A call made while the host is away is not run.
func (h *restartingHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	h.mu.Lock()
	away := h.away
	cutting := !h.cut && slices.Equal(call.Args[:min(2, len(call.Args))], []string{"worktree", "add"})
	if cutting {
		h.cut, h.away = true, true
	}
	h.mu.Unlock()
	if away {
		return nil, errNodeAway
	}
	out, err := h.Host.Git(ctx, call)
	if cutting {
		return nil, errors.Join(errNodeRestarted, err)
	}
	return out, err
}

// Lstat describes path on the local host, or returns errNodeAway while the host is away.
func (h *restartingHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	h.mu.Lock()
	away := h.away
	h.mu.Unlock()
	if away {
		return nil, errNodeAway
	}
	return h.Host.Lstat(ctx, path)
}

// back ends the host's time away.
func (h *restartingHost) back() {
	h.mu.Lock()
	h.away = false
	h.mu.Unlock()
}

// restartingHosts resolves every name to one restartingHost.
type restartingHosts struct {
	host *restartingHost
}

func (h restartingHosts) Host(string) (hostexec.Host, error) {
	return h.host, nil
}

// A start under an id its caller names, such as a gate triage's, is made again when it fails. A start cut after its git
// worktree add reached the host stores no step and leaves the worktree, and git refuses to add over it: on 2026-12-08 the
// triage of an integrate run's failed Done gate failed to start 13 times over seven hours on `already exists`, so the
// run stayed running with nothing driving it. The next start under the id clears what the cut one left and runs.
func TestStepsStartUnderAnIDWhoseCutStartLeftItsWorktreeRuns(t *testing.T) {
	t.Parallel()
	host := &restartingHost{Host: hostexec.NewLocal()}
	f := newStepStartFixtureOn(t, restartingHosts{host: host})
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	const id = "0123456789abcdef0123456789abcdef"
	start := stepStartReadOnly(repo, revision)
	start.ID = id
	wt := filepath.Join(f.worktrees, id)

	if _, err := f.steps.Start(t.Context(), start); !errors.Is(err, errNodeRestarted) {
		t.Fatalf("the cut Start = %v, want it to wrap %v", err, errNodeRestarted)
	}
	if _, err := f.store.Step(t.Context(), id); !errors.Is(err, store.ErrNoStep) {
		t.Fatalf("Step after the cut start = %v, want %v: the start stored nothing", err, store.ErrNoStep)
	}
	if stepStartGone(wt) {
		t.Fatalf("no worktree at %s after the cut start, so the test did not leave what the next start meets", wt)
	}
	host.back()

	got, err := f.steps.Start(t.Context(), start)
	if err != nil {
		t.Fatalf("Start under the id of the cut start: %v", err)
	}
	if got != id {
		t.Fatalf("Start returned id %q, want %q", got, id)
	}
	if calls := f.sessions.startCalls(); calls != 1 {
		t.Fatalf("StartStep was called %d times, want once, by the second start", calls)
	}
	if dir := f.sessions.first(t).Dir; dir != wt {
		t.Errorf("StartStep dir = %q, want %q", dir, wt)
	}
	if head := stepGitTestRun(t, wt, "rev-parse", "HEAD"); head != revision {
		t.Errorf("worktree HEAD = %s, want the revision %s", head, revision)
	}
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.Worktree != wt || row.End != "" {
		t.Errorf("row worktree %q end %q, want %q and a step that runs", row.Worktree, row.End, wt)
	}
}

// A git worktree add that the node's restart stops part way leaves files and no .git entry at its path, and git lists
// no worktree there, as the gatherer's start of 2026-12-08 left it. The add made again clears it first.
func TestAddStartWorktreeClearsAHalfMadeLeftover(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	path := filepath.Join(t.TempDir(), "step")
	stepGitTestWrite(t, path, "cmd/stray.go", "package stray\n")

	if err := addStartWorktree(t.Context(), hostexec.NewLocal(), repo, path, revision); err != nil {
		t.Fatalf("addStartWorktree over a half-made leftover: %v", err)
	}

	if head := stepGitTestRun(t, path, "rev-parse", "HEAD"); head != revision {
		t.Errorf("worktree HEAD = %s, want the revision %s", head, revision)
	}
	if !stepStartGone(filepath.Join(path, "cmd", "stray.go")) {
		t.Error("the leftover's file is still in the worktree")
	}
}

// A directory at the path that holds a .git entry and that git does not list is not something a cut start leaves, so it
// is not removed: the add fails with its own error and with why the directory was not cleared.
func TestAddStartWorktreeLeavesADirectoryNoStartMade(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	path := filepath.Join(t.TempDir(), "step")
	stepGitTestWrite(t, path, ".git", "gitdir: /nowhere\n")
	stepGitTestWrite(t, path, "kept.txt", "kept\n")

	err := addStartWorktree(t.Context(), hostexec.NewLocal(), repo, path, revision)

	if err == nil {
		t.Fatal("addStartWorktree over a directory no start made = nil, want an error")
	}
	for _, want := range []string{"add step worktree at " + path, "clear the worktree an earlier start left at " + path} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if kept, readErr := os.ReadFile(filepath.Join(path, "kept.txt")); readErr != nil || string(kept) != "kept\n" {
		t.Errorf("kept.txt = %q, %v, want it left as it was", kept, readErr)
	}
}
