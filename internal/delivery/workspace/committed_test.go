package workspace_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// retainCommittedErr is retainErr for RetainCommitted.
func (f fixture) retainCommittedErr(t *testing.T, owned []string, want error) {
	t.Helper()
	got, err := workspace.RetainCommitted(t.Context(), f.repo, f.dir, f.base, owned)
	if !errors.Is(err, want) {
		t.Fatalf("RetainCommitted = %+v, %v; want %v", got, err, want)
	}
	if got.Commit != "" || got.Paths != nil {
		t.Errorf("refused RetainCommitted returned %+v, want no revision", got)
	}
}

// retained lists the refs that keep work.
func (f fixture) retained(t *testing.T) string {
	t.Helper()
	return git(t, f.repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/orrery")
}

// contents reads every file of the worktree and of its own git directory, the index and HEAD among them. It runs no git
// on the worktree after finding that directory, since git status can rewrite the index.
func (f fixture) contents(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, root := range []string{f.dir, git(t, f.dir, "rev-parse", "--absolute-git-dir")} {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			content, err := os.ReadFile(path)
			found[path] = string(content)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestRetainCommittedKeepsOnlyTheCommitOfADirtyWorktree(t *testing.T) {
	t.Parallel()
	for name, change := range uncommitted() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			write(t, f.dir, "app/list.txt", "partial\n")
			write(t, f.dir, "app/part.txt", "part\n")
			head := commit(t, f.dir, "Partial")
			change(t, f)
			before := f.contents(t)

			got, err := workspace.RetainCommitted(t.Context(), f.repo, f.dir, f.base, []string{"app/"})
			if err != nil {
				t.Fatalf("RetainCommitted: %v", err)
			}
			if want := []string{"app/list.txt", "app/part.txt"}; got.Commit != head || !slices.Equal(got.Paths, want) {
				t.Errorf("RetainCommitted = %+v, want %s changing %q", got, head, want)
			}
			if !maps.Equal(f.contents(t), before) {
				t.Error("RetainCommitted changed the worktree, its index or its HEAD")
			}
			if refs := f.retained(t); refs != "refs/orrery/retained/"+head+" "+head {
				t.Errorf("retained refs = %q, want only %s", refs, head)
			}
			// Neither the submission nor the removal of the uncommitted work is allowed because its commit is safe.
			f.retainErr(t, []string{"app/"}, workspace.ErrDirty)
			if err = workspace.Remove(t.Context(), f.repo, f.dir); !errors.Is(err, workspace.ErrDirty) {
				t.Errorf("Remove = %v, want ErrDirty", err)
			}

			if err = os.RemoveAll(f.dir); err != nil {
				t.Fatal(err)
			}
			git(t, f.repo, "worktree", "prune", "--expire=now")
			git(t, f.repo, "gc", "--quiet", "--prune=now")
			if err = workspace.Checkout(t.Context(), f.repo, f.dir, head); err != nil {
				t.Fatalf("Checkout of the retained commit: %v", err)
			}
			if got := read(t, f.dir, "app/list.txt") + read(t, f.dir, "docs/guide.txt"); got != "partial\nguide\n" {
				t.Errorf("retained content = %q, want what was committed", got)
			}
		})
	}
}

func TestRetainCommittedOfACleanWorktreeIsRetain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	for _, message := range []string{"", "First", "Second"} {
		if message != "" {
			write(t, f.dir, "app/list.txt", message)
			commit(t, f.dir, message)
		}
		want, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, []string{"app/"})
		if err != nil {
			t.Fatal(err)
		}
		got, err := workspace.RetainCommitted(t.Context(), f.repo, f.dir, f.base, []string{"app/"})
		if err != nil || got.Commit != want.Commit || !slices.Equal(got.Paths, want.Paths) {
			t.Errorf("RetainCommitted = %+v, %v; want %+v", got, err, want)
		}
	}
}

// TestRetainCommittedRefusesBadCommitsUnderDirtyWork covers what the worktree's dirt must not excuse.
// The refusals of clean worktrees are covered with Retain's, through retainErr.
func TestRetainCommittedRefusesBadCommitsUnderDirtyWork(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change func(*testing.T, *fixture)
		want   error
	}{
		"outside the owned paths": {func(t *testing.T, f *fixture) {
			t.Helper()
			write(t, f.dir, "docs/guide.txt", "changed\n")
			commit(t, f.dir, "Outside")
		}, workspace.ErrScope},
		"outside and undone by uncommitted work": {func(t *testing.T, f *fixture) {
			t.Helper()
			write(t, f.dir, "docs/guide.txt", "changed\n")
			commit(t, f.dir, "Outside")
			write(t, f.dir, "docs/guide.txt", "guide\n")
			git(t, f.dir, "add", "-A")
		}, workspace.ErrScope},
		"outside and undone by a commit": {func(t *testing.T, f *fixture) {
			t.Helper()
			write(t, f.dir, "docs/guide.txt", "changed\n")
			commit(t, f.dir, "Outside")
			git(t, f.dir, "revert", "--no-edit", "HEAD")
		}, workspace.ErrScope},
		"rewritten base": {func(t *testing.T, f *fixture) {
			t.Helper()
			git(t, f.dir, "commit", "-q", "--amend", "-m", "Rewritten")
		}, workspace.ErrNotDescendant},
		"no commit": {func(t *testing.T, f *fixture) {
			t.Helper()
			git(t, f.dir, "checkout", "-q", "--orphan", "unborn")
		}, workspace.ErrNotDescendant},
		"inexact base": {func(t *testing.T, f *fixture) {
			t.Helper()
			f.base = "main"
		}, workspace.ErrRevision},
		"the main worktree": {func(t *testing.T, f *fixture) {
			t.Helper()
			f.dir = f.repo
		}, workspace.ErrNotWorkspace},
		"another repository's worktree": {func(t *testing.T, f *fixture) {
			t.Helper()
			other := newFixture(t)
			other.checkout(t)
			f.dir = other.dir
		}, workspace.ErrNotWorkspace},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			test.change(t, &f)
			write(t, f.dir, "app/list.txt", "uncommitted\n")
			f.retainCommittedErr(t, []string{"app/"}, test.want)
			if refs := f.retained(t); refs != "" {
				t.Errorf("a refusal retained %s", refs)
			}
			if got := read(t, f.dir, "app/list.txt"); got != "uncommitted\n" {
				t.Errorf("uncommitted work = %q", got)
			}
		})
	}
}

// headIs requires Head to report want and dirty, and to leave the worktree and its index alone.
func (f fixture) headIs(t *testing.T, want string, dirty bool) {
	t.Helper()
	before := f.contents(t)
	got, gotDirty, err := workspace.Head(t.Context(), f.dir)
	if err != nil || got != want || gotDirty != dirty {
		t.Errorf("Head = %q, %v, %v; want %q, %v", got, gotDirty, err, want, dirty)
	}
	if !maps.Equal(f.contents(t), before) {
		t.Error("Head changed the worktree or its git directory")
	}
}

func TestHeadDetectsUncommittedWork(t *testing.T) {
	t.Parallel()
	for name, change := range uncommitted() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			f.headIs(t, f.base, false)
			write(t, f.dir, "app/part.txt", "part\n")
			head := commit(t, f.dir, "Partial")
			f.headIs(t, head, false)
			change(t, f)
			f.headIs(t, head, true)
		})
	}
}

func TestHeadOfACleanWorktree(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*testing.T, *fixture){
		"ignored output": func(t *testing.T, f *fixture) {
			t.Helper()
			write(t, f.dir, "build/cache", "ignored\n")
		},
		"file rewritten with its own content": func(t *testing.T, f *fixture) {
			t.Helper()
			write(t, f.dir, "app/list.txt", "list\n")
			later := time.Unix(1<<31, 0)
			if err := os.Chtimes(filepath.Join(f.dir, "app/list.txt"), later, later); err != nil {
				t.Fatal(err)
			}
		},
		"branch": func(t *testing.T, f *fixture) {
			t.Helper()
			git(t, f.dir, "checkout", "-q", "-b", "topic")
		},
		"main worktree": func(t *testing.T, f *fixture) {
			t.Helper()
			f.dir = f.repo
		},
		"symbolic link": func(t *testing.T, f *fixture) {
			t.Helper()
			link := filepath.Join(filepath.Dir(f.repo), "link")
			if err := os.Symlink(f.dir, link); err != nil {
				t.Fatal(err)
			}
			f.dir = link
		},
		"newline in its path": func(t *testing.T, f *fixture) {
			t.Helper()
			f.dir = filepath.Join(filepath.Dir(f.repo), "odd\nname")
			f.checkout(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			prepare(t, &f)
			f.headIs(t, f.base, false)
		})
	}
}

// TestHeadRefusesWhatIsNotAWorktree matters because git answers for an enclosing repository, or for the worktree a link
// names, where dir itself has no commit.
func TestHeadRefusesWhatIsNotAWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	root := filepath.Dir(f.repo)
	hollow := filepath.Join(f.repo, "hollow")
	if err := os.MkdirAll(filepath.Join(hollow, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(root, "copied")
	if err := os.CopyFS(copied, os.DirFS(f.dir)); err != nil {
		t.Fatal(err)
	}
	unborn := filepath.Join(root, "unborn")
	git(t, root, "init", "-q", unborn)
	for name, test := range map[string]struct {
		dir  string
		want error
	}{
		"inside a worktree":   {filepath.Join(f.dir, "app"), workspace.ErrNotWorkspace},
		"empty git directory": {hollow, workspace.ErrNotWorkspace},
		"git's own directory": {filepath.Join(f.repo, ".git"), workspace.ErrNotWorkspace},
		"copy of a worktree":  {copied, workspace.ErrNotWorkspace},
		"no commit":           {unborn, workspace.ErrRevision},
		"missing":             {filepath.Join(root, "missing"), os.ErrNotExist},
	} {
		if commit, dirty, err := workspace.Head(t.Context(), test.dir); !errors.Is(err, test.want) || commit != "" {
			t.Errorf("%s: Head = %q, %v, %v; want %v and no commit", name, commit, dirty, err, test.want)
		}
	}
	if commit, _, err := workspace.Head(
		t.Context(),
		"relative",
	); err == nil ||
		!strings.Contains(err.Error(), "absolute") {
		t.Errorf("Head of a relative path = %q, %v; want a refusal", commit, err)
	}
}
