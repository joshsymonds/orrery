package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// worktreeForeignRefusedRefuse requires err to refuse path: errors.As finds a *ForeignWorktreeError, and the error
// names path.
func worktreeForeignRefusedRefuse(t *testing.T, err error, path string) {
	t.Helper()
	var foreign *ForeignWorktreeError
	if !errors.As(err, &foreign) {
		t.Fatalf("error = %v, want a *ForeignWorktreeError", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name %s", err, path)
	}
}

// worktreeForeignRefusedRun clears path, a foreign path, through addStartWorktree and through
// ClearWorktreeLeftover, and requires each to refuse it.
func worktreeForeignRefusedRun(t *testing.T, repo, revision, path string) {
	t.Helper()
	host := hostexec.NewLocal()
	t.Run("through addStartWorktree", func(t *testing.T) {
		worktreeForeignRefusedRefuse(t, addStartWorktree(t.Context(), host, repo, path, revision), path)
	})
	t.Run("through ClearWorktreeLeftover", func(t *testing.T) {
		worktreeForeignRefusedRefuse(t, ClearWorktreeLeftover(t.Context(), host, repo, path), path)
	})
}

// worktreeForeignRefusedFileIs requires the file at path to hold want.
func worktreeForeignRefusedFileIs(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

// worktreeForeignRefusedLinkIs requires the symbolic link at path to point at target.
func worktreeForeignRefusedLinkIs(t *testing.T, path, target string) {
	t.Helper()
	got, err := os.Readlink(path)
	if err != nil {
		t.Fatalf("readlink %s: %v", path, err)
	}
	if got != target {
		t.Fatalf("link %s points at %q, want %q", path, got, target)
	}
}

func TestWorktreeForeignRefusedSymbolicLinkToOutsideDirectory(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	outside := t.TempDir()
	stepGitTestWrite(t, outside, "keep.txt", "outside\n")
	path := filepath.Join(t.TempDir(), "run")
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}

	worktreeForeignRefusedRun(t, repo, revision, path)

	worktreeForeignRefusedLinkIs(t, path, outside)
	worktreeForeignRefusedFileIs(t, filepath.Join(outside, "keep.txt"), "outside\n")
}

func TestWorktreeForeignRefusedSymbolicLinkToRegisteredWorktree(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	linked := stepWorktreeTestAddLinked(t, repo)
	stepGitTestWrite(t, linked, "uncommitted.txt", "work\n")
	listing := stepWorktreeTestWorktrees(t, repo)
	path := filepath.Join(t.TempDir(), "run")
	if err := os.Symlink(linked, path); err != nil {
		t.Fatal(err)
	}

	worktreeForeignRefusedRun(t, repo, revision, path)

	worktreeForeignRefusedLinkIs(t, path, linked)
	worktreeForeignRefusedFileIs(t, filepath.Join(linked, "uncommitted.txt"), "work\n")
	if got := stepWorktreeTestWorktrees(t, repo); got != listing {
		t.Fatalf("git worktree list changed:\n%s\nwant:\n%s", got, listing)
	}
}

func TestWorktreeForeignRefusedPlainFile(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	path := filepath.Join(t.TempDir(), "run")
	if err := os.WriteFile(path, []byte("plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	worktreeForeignRefusedRun(t, repo, revision, path)

	worktreeForeignRefusedFileIs(t, path, "plain\n")
}

func TestWorktreeForeignRefusedDirectoryWithAnotherRepositoryGitEntry(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	revision := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	other := stepGitTestRepo(t)
	path := filepath.Join(t.TempDir(), "run")
	gitEntry := "gitdir: " + filepath.Join(other, ".git") + "\n"
	stepGitTestWrite(t, path, ".git", gitEntry)
	stepGitTestWrite(t, path, "kept.txt", "kept\n")

	worktreeForeignRefusedRun(t, repo, revision, path)

	worktreeForeignRefusedFileIs(t, filepath.Join(path, ".git"), gitEntry)
	worktreeForeignRefusedFileIs(t, filepath.Join(path, "kept.txt"), "kept\n")
}
