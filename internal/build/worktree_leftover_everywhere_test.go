package build

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// worktreeAdd is one of the two adds, AddWorktree or AddTaskWorktree, under one signature, so a test runs either the
// same way.
type worktreeAdd func(ctx context.Context, host hostexec.Host, repo, path, base string) error

// addWorktreeEntry runs AddWorktree at path.
func addWorktreeEntry(ctx context.Context, host hostexec.Host, repo, path, base string) error {
	return AddWorktree(ctx, host, repo, path, base)
}

// addTaskWorktreeEntry runs AddTaskWorktree at path for task 1 of testEpic.
func addTaskWorktreeEntry(ctx context.Context, host hostexec.Host, repo, path, base string) error {
	return AddTaskWorktree(ctx, host, repo, testEpic, 1, path, base)
}

// worktreeLeftoverEverywhereHalfMade makes a half-made directory at path: a real directory with a file in it and no
// .git entry, which a git worktree add stopped part way leaves.
func worktreeLeftoverEverywhereHalfMade(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("make half-made directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "partial.txt"), []byte("half\n"), 0o600); err != nil {
		t.Fatalf("write partial file: %v", err)
	}
}

// worktreeLeftoverEverywhereGone makes a registration of path in dir whose directory is gone.
func worktreeLeftoverEverywhereGone(t *testing.T, dir, path, base string) {
	t.Helper()
	buildRun(t, dir, "worktree", "add", "-q", "--detach", path, base)
	if err := os.RemoveAll(path); err != nil {
		t.Fatalf("remove worktree directory: %v", err)
	}
}

// worktreeLeftoverEverywhereRequireAt requires path to be a working worktree of dir at base, attached to ref, or
// detached when ref is "HEAD": it is listed by dir, and holds nothing uncommitted.
func worktreeLeftoverEverywhereRequireAt(t *testing.T, dir, path, base, ref string) {
	t.Helper()
	if got := buildRun(t, path, "rev-parse", "HEAD"); got != base {
		t.Fatalf("worktree HEAD at %s, want %s", got, base)
	}
	if got := buildRun(t, path, "rev-parse", "--symbolic-full-name", "HEAD"); got != ref {
		t.Fatalf("worktree HEAD is attached to %s, want %s", got, ref)
	}
	if !buildListsWorktree(t, dir, path) {
		t.Fatalf("git worktree list does not name %s", path)
	}
	if got := buildRun(t, path, "status", "--porcelain"); got != "" {
		t.Fatalf("worktree %s holds uncommitted changes:\n%s", path, got)
	}
}

func TestWorktreeLeftoverEverywhereAddWorktreeOverHalfMadeDirectory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := buildRepo(t)
	base := buildHead(t, dir)
	path := filepath.Join(buildWorktreeRoot(t), "step")
	worktreeLeftoverEverywhereHalfMade(t, path)
	if err := AddWorktree(ctx, hostexec.NewLocal(), dir, path, base); err != nil {
		t.Fatalf("AddWorktree over a half-made directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "partial.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial file after the add: %v, want it cleared", err)
	}
	worktreeLeftoverEverywhereRequireAt(t, dir, path, base, "HEAD")
}

func TestWorktreeLeftoverEverywhereAddWorktreeOverGoneRegistration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := buildRepo(t)
	base := buildHead(t, dir)
	path := filepath.Join(buildWorktreeRoot(t), "step")
	worktreeLeftoverEverywhereGone(t, dir, path, base)
	if err := AddWorktree(ctx, hostexec.NewLocal(), dir, path, base); err != nil {
		t.Fatalf("AddWorktree over a registration whose directory is gone: %v", err)
	}
	worktreeLeftoverEverywhereRequireAt(t, dir, path, base, "HEAD")
}

func TestWorktreeLeftoverEverywhereAddTaskWorktreeOverHalfMadeDirectory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := buildRepo(t)
	base := buildHead(t, dir)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	worktreeLeftoverEverywhereHalfMade(t, path)
	if err := AddTaskWorktree(ctx, hostexec.NewLocal(), dir, testEpic, 1, path, base); err != nil {
		t.Fatalf("AddTaskWorktree over a half-made directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, "partial.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("partial file after the add: %v, want it cleared", err)
	}
	worktreeLeftoverEverywhereRequireAt(t, dir, path, base, TaskBranchRef(testEpic, 1, 1))
}

func TestWorktreeLeftoverEverywhereAddTaskWorktreeOverGoneRegistration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := buildRepo(t)
	base := buildHead(t, dir)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	worktreeLeftoverEverywhereGone(t, dir, path, base)
	if err := AddTaskWorktree(ctx, hostexec.NewLocal(), dir, testEpic, 1, path, base); err != nil {
		t.Fatalf("AddTaskWorktree over a registration whose directory is gone: %v", err)
	}
	worktreeLeftoverEverywhereRequireAt(t, dir, path, base, TaskBranchRef(testEpic, 1, 1))
}

// TestWorktreeLeftoverEverywhereSoundTaskWorktreeKeepsMarker covers the reuse that stays: a second AddTaskWorktree
// over a sound task worktree holding an uncommitted file leaves the file in place and the worktree on the branch the
// first add made.
func TestWorktreeLeftoverEverywhereSoundTaskWorktreeKeepsMarker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := buildRepo(t)
	base := buildHead(t, dir)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	if err := AddTaskWorktree(ctx, hostexec.NewLocal(), dir, testEpic, 1, path, base); err != nil {
		t.Fatalf("AddTaskWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "marker.txt"), []byte("work\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := AddTaskWorktree(ctx, hostexec.NewLocal(), dir, testEpic, 1, path, base); err != nil {
		t.Fatalf("second AddTaskWorktree over a sound worktree: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(path, "marker.txt"))
	if err != nil {
		t.Fatalf("read marker after the second add: %v", err)
	}
	if string(marker) != "work\n" {
		t.Fatalf("marker after the second add = %q, want %q", marker, "work\n")
	}
	if got := buildRun(t, path, "rev-parse", "--symbolic-full-name", "HEAD"); got != TaskBranchRef(testEpic, 1, 1) {
		t.Fatalf("worktree HEAD after the second add is attached to %s, want %s", got, TaskBranchRef(testEpic, 1, 1))
	}
}

// worktreeForeignSymlink makes a symbolic link at path to a directory outside the repository, which holds a file. It
// returns the paths a refused add must leave as they are.
func worktreeForeignSymlink(t *testing.T, path string) []string {
	t.Helper()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("outside\n"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatalf("make symbolic link: %v", err)
	}
	return []string{path, outside}
}

// worktreeForeignFile makes a plain file at path. It returns the paths a refused add must leave as they are.
func worktreeForeignFile(t *testing.T, path string) []string {
	t.Helper()
	if err := os.WriteFile(path, []byte("plain\n"), 0o600); err != nil {
		t.Fatalf("write plain file: %v", err)
	}
	return []string{path}
}

// worktreeForeignOtherGit makes a directory at path whose .git file names another repository, with a file of its own.
// It returns the paths a refused add must leave as they are.
func worktreeForeignOtherGit(t *testing.T, path string) []string {
	t.Helper()
	other := buildRepo(t)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("make directory: %v", err)
	}
	gitEntry := "gitdir: " + filepath.Join(other, ".git") + "\n"
	if err := os.WriteFile(filepath.Join(path, ".git"), []byte(gitEntry), 0o600); err != nil {
		t.Fatalf("write .git entry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "kept.txt"), []byte("kept\n"), 0o600); err != nil {
		t.Fatalf("write kept file: %v", err)
	}
	return []string{path}
}

// worktreeForeignSnapshot describes each of paths on the local host: its type and mode, what a symbolic link points at,
// and the content of each regular file under it. A directory is walked without following a link, so a change to any of
// them shows in the description.
func worktreeForeignSnapshot(t *testing.T, paths []string) string {
	t.Helper()
	var b strings.Builder
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%s %v", p, info.Mode())
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				var target string
				if target, err = os.Readlink(p); err != nil {
					return err
				}
				fmt.Fprintf(&b, " -> %s", target)
			case info.Mode().IsRegular():
				var content []byte
				if content, err = os.ReadFile(p); err != nil {
					return err
				}
				fmt.Fprintf(&b, " %q", content)
			}
			b.WriteByte('\n')
			return nil
		})
		if err != nil {
			t.Fatalf("snapshot %s: %v", root, err)
		}
	}
	return b.String()
}

// worktreeForeignRefused runs add at path, where the foreign thing is already in place, and requires the add to refuse
// it: the error is a *enginehost.ForeignWorktreeError naming path, no task branch of testEpic is made, and nothing the
// add could touch changes, neither the paths listed in watch nor the repository's worktree listing.
func worktreeForeignRefused(t *testing.T, add worktreeAdd, dir, path string, watch []string) {
	t.Helper()
	ctx := context.Background()
	listing := buildRun(t, dir, "worktree", "list", "--porcelain")
	before := worktreeForeignSnapshot(t, watch)

	err := add(ctx, hostexec.NewLocal(), dir, path, buildHead(t, dir))

	var foreign *enginehost.ForeignWorktreeError
	if !errors.As(err, &foreign) {
		t.Fatalf("add over %s = %v, want a *enginehost.ForeignWorktreeError", path, err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("add error %q does not name %s", err, path)
	}
	if got := worktreeForeignSnapshot(t, watch); got != before {
		t.Fatalf("refused add changed what is at %s:\n%s\nwant:\n%s", path, got, before)
	}
	if got := buildRun(t, dir, "worktree", "list", "--porcelain"); got != listing {
		t.Fatalf("refused add changed the worktree listing:\n%s\nwant:\n%s", got, listing)
	}
	branches := taskBranchesPrefix + Slug(testEpic) + "/"
	if refs := buildRun(t, dir, "for-each-ref", "--format=%(refname)", branches); refs != "" {
		t.Fatalf("refused add made task branches:\n%s", refs)
	}
}

func TestWorktreeForeignRefusedSymbolicLinkAddWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "step")
	worktreeForeignRefused(t, addWorktreeEntry, dir, path, worktreeForeignSymlink(t, path))
}

func TestWorktreeForeignRefusedSymbolicLinkAddTaskWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	worktreeForeignRefused(t, addTaskWorktreeEntry, dir, path, worktreeForeignSymlink(t, path))
}

func TestWorktreeForeignRefusedPlainFileAddWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "step")
	worktreeForeignRefused(t, addWorktreeEntry, dir, path, worktreeForeignFile(t, path))
}

func TestWorktreeForeignRefusedPlainFileAddTaskWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	worktreeForeignRefused(t, addTaskWorktreeEntry, dir, path, worktreeForeignFile(t, path))
}

func TestWorktreeForeignRefusedOtherRepositoryGitEntryAddWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "step")
	worktreeForeignRefused(t, addWorktreeEntry, dir, path, worktreeForeignOtherGit(t, path))
}

func TestWorktreeForeignRefusedOtherRepositoryGitEntryAddTaskWorktree(t *testing.T) {
	t.Parallel()
	dir := buildRepo(t)
	path := filepath.Join(buildWorktreeRoot(t), "implement")
	worktreeForeignRefused(t, addTaskWorktreeEntry, dir, path, worktreeForeignOtherGit(t, path))
}
