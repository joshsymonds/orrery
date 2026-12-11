package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// worktreeLeftoverEverywhereRunAt runs a node check of f at revision, whose command prints the commit its worktree is at,
// and returns the stored check once it has ended. The wait is on the check's end, not on a clock.
func worktreeLeftoverEverywhereRunAt(t *testing.T, f nodeCheckFixture, revision string) store.NodeCheck {
	t.Helper()
	argv := []string{"/bin/sh", "-c", "git rev-parse HEAD"}
	if _, err := f.checks.Run(t.Context(), nodeCheckOf(revision, 60, argv...)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	nodeCheckEnded(t, f.ended)
	return nodeCheckStored(t, f.st)
}

// worktreeLeftoverEverywhereCheckHead requires the stored check to have run and ended with exit 0, and its command to have
// printed revision, the commit its worktree is at.
func worktreeLeftoverEverywhereCheckHead(t *testing.T, got store.NodeCheck, revision string) {
	t.Helper()
	if got.NotRun != "" || got.State != store.NodeEnded || got.Exit != 0 {
		t.Fatalf("stored check = %+v, want it run to an exit of 0", got)
	}
	if head := strings.TrimSpace(got.Stdout); head != revision {
		t.Fatalf("worktree HEAD = %q, want the revision %s", head, revision)
	}
}

// worktreeLeftoverEverywhereRegistered registers a worktree of repo at path, at commit, and then removes its directory,
// so git still lists a registration whose directory is gone.
func worktreeLeftoverEverywhereRegistered(t *testing.T, repo, path, commit string) {
	t.Helper()
	stepGitTestRun(t, repo, "worktree", "add", "--detach", path, commit)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	leftover, err := InspectWorktreePath(t.Context(), hostexec.NewLocal(), repo, path)
	if err != nil || leftover != WorktreeLeftoverGone {
		t.Fatalf("leftover at %s = %q, %v, want a registration whose directory is gone", path, leftover, err)
	}
}

// TestWorktreeLeftoverEverywhereNodeCheckFirstRunClearsAHalfMadeLeftover runs a check whose worktree path holds a
// half-made directory, which a git worktree add stopped part way leaves. The first run clears it and runs the check at its
// revision, not at the commit the repository was at before the revision was committed.
func TestWorktreeLeftoverEverywhereNodeCheckFirstRunClearsAHalfMadeLeftover(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	revision := stepGitTestCommit(t, f.repo, map[string]string{"next.txt": "later\n"})
	path := filepath.Join(f.checks.worktrees, nodeCheckID)
	stepWorktreeTestHalfMade(t, path)

	worktreeLeftoverEverywhereCheckHead(t, worktreeLeftoverEverywhereRunAt(t, f, revision), revision)
}

// TestWorktreeLeftoverEverywhereNodeCheckFirstRunClearsARegistrationWhoseDirectoryIsGone runs a check whose worktree path is
// registered at an earlier commit, with its directory gone. The first run drops that registration and runs the check at its
// revision.
func TestWorktreeLeftoverEverywhereNodeCheckFirstRunClearsARegistrationWhoseDirectoryIsGone(t *testing.T) {
	t.Parallel()
	f := nodeCheckSetup(t)
	revision := stepGitTestCommit(t, f.repo, map[string]string{"next.txt": "later\n"})
	path := filepath.Join(f.checks.worktrees, nodeCheckID)
	worktreeLeftoverEverywhereRegistered(t, f.repo, path, f.head)

	worktreeLeftoverEverywhereCheckHead(t, worktreeLeftoverEverywhereRunAt(t, f, revision), revision)
}

// TestWorktreeLeftoverEverywhereCaptureEnsureClearsAHalfMadeLeftover ensures a capture worktree at path, where a half-made
// directory was left. The worktree is added at revision and the leftover's files are gone.
func TestWorktreeLeftoverEverywhereCaptureEnsureClearsAHalfMadeLeftover(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	path := filepath.Join(t.TempDir(), "capture")
	stepWorktreeTestHalfMade(t, path)

	if err := captureEnsureWorktree(t.Context(), hostexec.NewLocal(), repo, revision, path); err != nil {
		t.Fatalf("captureEnsureWorktree over a half-made leftover: %v", err)
	}

	if head := stepGitTestRun(t, path, "rev-parse", "HEAD"); head != revision {
		t.Fatalf("worktree HEAD = %s, want the revision %s", head, revision)
	}
	if _, err := os.Lstat(filepath.Join(path, "go.mod")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the leftover's go.mod is still in the worktree: %v", err)
	}
}

// TestWorktreeLeftoverEverywhereCaptureEnsureClearsARegistrationWhoseDirectoryIsGone ensures a capture worktree at a path
// registered at an earlier commit, with its directory gone. The registration is dropped and the worktree is added at the
// revision.
func TestWorktreeLeftoverEverywhereCaptureEnsureClearsARegistrationWhoseDirectoryIsGone(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	earlier := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	revision := stepGitTestCommit(t, repo, map[string]string{"next.txt": "later\n"})
	path := filepath.Join(t.TempDir(), "capture")
	worktreeLeftoverEverywhereRegistered(t, repo, path, earlier)

	if err := captureEnsureWorktree(t.Context(), hostexec.NewLocal(), repo, revision, path); err != nil {
		t.Fatalf("captureEnsureWorktree over a registration whose directory is gone: %v", err)
	}

	if head := stepGitTestRun(t, path, "rev-parse", "HEAD"); head != revision {
		t.Fatalf("worktree HEAD = %s, want the revision %s", head, revision)
	}
}

// TestWorktreeLeftoverEverywhereCaptureEnsureKeepsASoundWorktreeAndItsIgnoredFile ensures a capture worktree that git lists
// and whose directory exists, holding a file the repository's .gitignore ignores. The ensure keeps the worktree as it is,
// so the ignored file is still there: captures reuse the build output an earlier capture left.
func TestWorktreeLeftoverEverywhereCaptureEnsureKeepsASoundWorktreeAndItsIgnoredFile(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestCommit(t, repo, map[string]string{".gitignore": "build/\n"})
	path := filepath.Join(t.TempDir(), "capture")
	if err := addStepWorktree(t.Context(), hostexec.NewLocal(), repo, path, revision); err != nil {
		t.Fatalf("addStepWorktree: %v", err)
	}
	stepGitTestWrite(t, path, "build/out.bin", "output\n")
	if ignored := stepGitTestRun(t, path, "check-ignore", "build/out.bin"); ignored != "build/out.bin" {
		t.Fatalf("check-ignore build/out.bin = %q, want the file ignored by .gitignore", ignored)
	}

	if err := captureEnsureWorktree(t.Context(), hostexec.NewLocal(), repo, revision, path); err != nil {
		t.Fatalf("captureEnsureWorktree over a sound worktree: %v", err)
	}

	if got, err := os.ReadFile(filepath.Join(path, "build", "out.bin")); err != nil || string(got) != "output\n" {
		t.Fatalf("ignored build/out.bin = %q, %v, want it kept with its output", got, err)
	}
	if head := stepGitTestRun(t, path, "rev-parse", "HEAD"); head != revision {
		t.Fatalf("worktree HEAD = %s, want the revision %s", head, revision)
	}
}

// TestWorktreeLeftoverEverywhereCaptureEnsureRefusesAForeignPath ensures a capture worktree at a path orrery did not make, a
// plain file. The ensure refuses it with an error that names the path, and leaves the file as it is.
func TestWorktreeLeftoverEverywhereCaptureEnsureRefusesAForeignPath(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	path := filepath.Join(t.TempDir(), "capture")
	if err := os.WriteFile(path, []byte("plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := captureEnsureWorktree(t.Context(), hostexec.NewLocal(), repo, revision, path)

	worktreeForeignRefusedRefuse(t, "captureEnsureWorktree", err, path)
	worktreeForeignRefusedFileIs(t, path, "plain\n")
}
