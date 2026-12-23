package enginehost

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

// revisionRepo returns a scratch repository with commit B on main and commit C on top of B. It then commits U as a root
// commit with no history shared with B or C, and checks it out, so the checkout's HEAD is U. It returns the repository, B,
// C and U.
func revisionRepo(t *testing.T) (repo, base, candidate, unrelated string) {
	t.Helper()
	repo = stepGitTestRepo(t)
	base = stepGitTestRun(t, repo, "rev-parse", "HEAD")
	candidate = stepGitTestCommit(t, repo, map[string]string{"README": "candidate\n"})
	stepGitTestRun(t, repo, "checkout", "-q", "--orphan", "unrelated")
	stepGitTestRun(t, repo, "rm", "-r", "-q", "-f", ".")
	stepGitTestRun(t, repo, "commit", "-q", "--allow-empty", "-m", "unrelated")
	unrelated = stepGitTestRun(t, repo, "rev-parse", "HEAD")
	return repo, base, candidate, unrelated
}

// revisionGitExit runs git in dir with args and returns its exit code. It fails the test when git does not run.
func revisionGitExit(t *testing.T, dir string, args ...string) int {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("git %v in %s: %v", args, dir, err)
	}
	return exit.ExitCode()
}

// TestReadOnlyStepStartsInADetachedWorktreeAtItsRevision starts a read-only step at commit C while the checkout
// of the repository has U checked out. While the step runs, its worktree is a directory other than the repository, is
// detached at C, and the checkout is still at U.
func TestReadOnlyStepStartsInADetachedWorktreeAtItsRevision(t *testing.T) {
	t.Parallel()
	f := newStepStartFixture(t)
	repo, _, candidate, unrelated := revisionRepo(t)

	id, err := f.steps.Start(t.Context(), stepStartReadOnly(repo, candidate))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	row, err := f.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if row.End != "" {
		t.Fatalf("step ended as %q before its checks, want it running", row.End)
	}
	wt := row.Worktree
	info, err := os.Stat(wt)
	if err != nil {
		t.Fatalf("stat worktree %q: %v", wt, err)
	}
	if !info.IsDir() || wt == repo {
		t.Errorf("worktree %q is dir %t and repository %t, want a directory other than the repository", wt,
			info.IsDir(), wt == repo)
	}
	if got := stepGitTestRun(t, wt, "rev-parse", "HEAD"); got != candidate {
		t.Errorf("worktree HEAD = %s, want the revision %s", got, candidate)
	}
	if code := revisionGitExit(t, wt, "symbolic-ref", "-q", "HEAD"); code != 1 {
		t.Errorf("git symbolic-ref -q HEAD in the worktree exited %d, want 1 for a detached HEAD", code)
	}
	if got := stepGitTestRun(t, repo, "rev-parse", "HEAD"); got != unrelated {
		t.Errorf("repository HEAD = %s, want the unrelated commit %s it has checked out", got, unrelated)
	}
}
