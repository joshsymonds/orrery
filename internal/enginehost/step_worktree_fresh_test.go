package enginehost

import (
	"os"
	"path/filepath"
	"testing"
)

// stepWorktreeFreshID is the id each case starts its read-only step under. Its worktree is step-worktrees/<id> under the
// fixture's worktrees directory, the path a start under this id names.
const stepWorktreeFreshID = "5e7f0c1d2b3a49f8a6c5d4e3f2a1b0c9"

// stepWorktreeFreshCommits returns the commit of repo's HEAD, which a case requests, and a later commit that differs
// from it, which a case's leftover is checked out at.
func stepWorktreeFreshCommits(t *testing.T, repo string) (requested, later string) {
	t.Helper()
	requested = stepGitTestRun(t, repo, "rev-parse", "HEAD")
	later = stepGitTestCommit(t, repo, map[string]string{"later.txt": "later\n"})
	return requested, later
}

// stepWorktreeFreshWorktree returns the path a start under stepWorktreeFreshID names in f.
func stepWorktreeFreshWorktree(f *stepStartFixture) string {
	return filepath.Join(f.worktrees, stepWorktreeFreshID)
}

// stepWorktreeFreshStart starts a read-only step at commit under stepWorktreeFreshID in f, over whatever an earlier
// start left there, and requires the start to succeed, the marker file of the leftover to be gone when marker is not
// empty, and HEAD of the worktree to be commit.
func stepWorktreeFreshStart(t *testing.T, f *stepStartFixture, repo, commit, marker string) {
	t.Helper()
	start := stepStartReadOnly(repo, commit)
	start.ID = stepWorktreeFreshID
	wt := stepWorktreeFreshWorktree(f)
	if _, err := f.steps.Start(t.Context(), start); err != nil {
		t.Fatalf("Start under %s over the leftover at %s: %v", stepWorktreeFreshID, wt, err)
	}
	if marker != "" && !stepStartGone(filepath.Join(wt, marker)) {
		t.Errorf("the leftover's marker %s is still in the worktree", marker)
	}
	if head := stepGitTestRun(t, wt, "rev-parse", "HEAD"); head != commit {
		t.Errorf("worktree HEAD = %s, want the requested commit %s", head, commit)
	}
}

// A registered worktree at another commit is what a start under the id leaves when its add reached the host and the
// answer was lost. The start over it is fresh at the requested commit.
func TestStepWorktreeFreshOverARegisteredWorktreeAtAnotherCommit(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	requested, later := stepWorktreeFreshCommits(t, repo)
	wt := stepWorktreeFreshWorktree(f)
	stepGitTestRun(t, repo, "worktree", "add", "--detach", wt, later)
	stepGitTestWrite(t, wt, "stale.txt", "stale\n")

	stepWorktreeFreshStart(t, f, repo, requested, "stale.txt")
}

// The same registered worktree, left dirty: an untracked marker file and a modified tracked file. The start over it is
// fresh at the requested commit.
func TestStepWorktreeFreshOverADirtyRegisteredWorktree(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	requested, later := stepWorktreeFreshCommits(t, repo)
	wt := stepWorktreeFreshWorktree(f)
	stepGitTestRun(t, repo, "worktree", "add", "--detach", wt, later)
	stepGitTestWrite(t, wt, "README", "edited\n")
	stepGitTestWrite(t, wt, "marker.txt", "untracked\n")

	stepWorktreeFreshStart(t, f, repo, requested, "marker.txt")
}

// A half-made directory is what a git worktree add stopped part way through leaves: checked out files and no .git
// entry, and git lists no worktree there. The start over it is fresh at the requested commit.
func TestStepWorktreeFreshOverAHalfMadeDirectory(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	requested, _ := stepWorktreeFreshCommits(t, repo)
	wt := stepWorktreeFreshWorktree(f)
	stepGitTestWrite(t, wt, "go.mod", "module half\n")
	stepGitTestWrite(t, wt, "stray.txt", "stray\n")

	stepWorktreeFreshStart(t, f, repo, requested, "stray.txt")
}

// A registration whose directory is gone is what remains when the worktree's directory is removed and git still lists
// it. git's add refuses it with a missing-registration error, so the start must drop the registration first. The start
// over it is fresh at the requested commit.
func TestStepWorktreeFreshOverARegistrationWhoseDirectoryIsGone(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	requested, later := stepWorktreeFreshCommits(t, repo)
	wt := stepWorktreeFreshWorktree(f)
	stepGitTestRun(t, repo, "worktree", "add", "--detach", wt, later)
	stepGitTestWrite(t, wt, "stale.txt", "stale\n")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if !stepStartGone(wt) {
		t.Fatalf("%s is still present, so the registration's directory is not gone", wt)
	}

	stepWorktreeFreshStart(t, f, repo, requested, "stale.txt")
}

// With nothing at the path and no registration of it, the start is an ordinary add at the requested commit.
func TestStepWorktreeFreshWithNothingAtThePath(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo := stepGitTestRepo(t)
	requested, _ := stepWorktreeFreshCommits(t, repo)
	if !stepStartGone(stepWorktreeFreshWorktree(f)) {
		t.Fatal("something is at the path before the start")
	}

	stepWorktreeFreshStart(t, f, repo, requested, "")
}
