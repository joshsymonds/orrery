package workspace_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// fixture is a private repository with one commit, and a place outside it for worktrees.
type fixture struct {
	repo string
	dir  string
	base string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{repo: filepath.Join(root, "project"), dir: filepath.Join(root, "work", "one")}
	git(t, root, "init", "-q", "-b", "main", f.repo)
	write(t, f.repo, "app/list.txt", "list\n")
	write(t, f.repo, "docs/guide.txt", "guide\n")
	write(t, f.repo, ".gitignore", "build/\n")
	f.base = commit(t, f.repo, "Initial project")
	return f
}

// checkout checks the base out at the fixture's directory.
func (f fixture) checkout(t *testing.T) {
	t.Helper()
	if err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if _, err := os.Lstat(f.dir); err != nil {
		t.Fatalf("Checkout returned success without a worktree: %v", err)
	}
}

// retainErr retains the fixture's worktree and requires the refusal want, with nothing retained. RetainCommitted must
// refuse it alike, except for uncommitted work, which is all it allows beyond Retain.
func (f fixture) retainErr(t *testing.T, owned []string, want error) {
	t.Helper()
	got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, owned)
	if !errors.Is(err, want) {
		t.Fatalf("Retain = %+v, %v; want %v", got, err, want)
	}
	if got.Commit != "" || got.Paths != nil {
		t.Errorf("refused Retain returned %+v, want no revision", got)
	}
	if !errors.Is(want, workspace.ErrDirty) {
		f.retainCommittedErr(t, owned, want)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func commit(t *testing.T, dir, message string) string {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

func absent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Lstat %s = %v, want nothing there", path, err)
	}
}

func TestCheckoutIsolatesAnExactCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "app/list.txt", "later\n")
	commit(t, f.repo, "Move main on")
	f.checkout(t)

	if got := git(t, f.dir, "rev-parse", "HEAD"); got != f.base {
		t.Errorf("HEAD = %s, want %s", got, f.base)
	}
	if got := read(t, f.dir, "app/list.txt"); got != "list\n" {
		t.Errorf("app/list.txt = %q, want the base's content", got)
	}
	write(t, f.dir, "app/list.txt", "worker\n")
	commit(t, f.dir, "Work")
	if got := git(t, f.repo, "log", "-1", "--format=%s", "main"); got != "Move main on" {
		t.Errorf("a commit in the worktree moved main to %q", got)
	}
	if got := git(t, f.repo, "status", "--porcelain"); got != "" {
		t.Errorf("the main tree changed: %s", got)
	}
}

func TestCheckoutRefusesAnInexactRevision(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	git(t, f.repo, "tag", "-a", "-m", "tag", "v1")
	for name, revision := range map[string]string{
		"branch":       "main",
		"head":         "HEAD",
		"abbreviation": f.base[:12],
		"tag object":   git(t, f.repo, "rev-parse", "v1"),
		"tree":         git(t, f.repo, "rev-parse", "HEAD^{tree}"),
		"missing":      strings.Repeat("1", 40),
		"option":       "--force",
		"empty":        "",
	} {
		if err := workspace.Checkout(t.Context(), f.repo, f.dir, revision); !errors.Is(err, workspace.ErrRevision) {
			t.Errorf("%s: Checkout(%q) = %v, want ErrRevision", name, revision, err)
		}
		absent(t, f.dir)
	}
}

func TestCheckoutReusesTheSameWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	write(t, f.dir, "build/cache", "kept\n")
	f.checkout(t)
	if got := read(t, f.dir, "build/cache"); got != "kept\n" {
		t.Errorf("reuse lost the ignored build output: %q", got)
	}
}

func TestCheckoutPreservesWorkItCannotReuse(t *testing.T) {
	t.Parallel()
	t.Run("uncommitted", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.checkout(t)
		write(t, f.dir, "app/partial.txt", "partial\n")
		if err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base); !errors.Is(err, workspace.ErrDirty) {
			t.Fatalf("Checkout over uncommitted work = %v, want ErrDirty", err)
		}
		if got := read(t, f.dir, "app/partial.txt"); got != "partial\n" {
			t.Errorf("partial work = %q", got)
		}
	})
	t.Run("committed", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.checkout(t)
		write(t, f.dir, "app/partial.txt", "partial\n")
		head := commit(t, f.dir, "Partial")
		if err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base); !errors.Is(err, workspace.ErrMoved) {
			t.Fatalf("Checkout over committed work = %v, want ErrMoved", err)
		}
		if got := git(t, f.dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD = %s, want the partial commit %s", got, head)
		}
	})
}

func TestCheckoutRefusesADirectoryItDoesNotOwn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	root := filepath.Dir(f.repo)
	other := newFixture(t)
	other.checkout(t)
	f.checkout(t)

	plain := filepath.Join(root, "plain")
	write(t, plain, "notes.txt", "mine\n")
	link := filepath.Join(root, "link")
	if err := os.Symlink(f.dir, link); err != nil {
		t.Fatal(err)
	}
	branch := filepath.Join(root, "branch")
	git(t, f.repo, "worktree", "add", "-q", "-b", "topic", branch, f.base)
	// A copied worktree's .git file still names the original, so the two would share one HEAD.
	copied := filepath.Join(root, "copied")
	if err := os.CopyFS(copied, os.DirFS(f.dir)); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"plain directory":     plain,
		"main worktree":       f.repo,
		"inside a worktree":   filepath.Join(f.dir, "app"),
		"another repository":  other.dir,
		"symbolic link":       link,
		"worktree on branch":  branch,
		"copy of a worktree":  copied,
		"file":                filepath.Join(plain, "notes.txt"),
		"git's own directory": filepath.Join(f.repo, ".git"),
	} {
		if err := workspace.Checkout(t.Context(), f.repo, dir, f.base); !errors.Is(err, workspace.ErrNotWorkspace) {
			t.Errorf("%s: Checkout = %v, want ErrNotWorkspace", name, err)
		}
		if name == "worktree on branch" {
			continue
		}
		if err := workspace.Remove(t.Context(), f.repo, dir); !errors.Is(err, workspace.ErrNotWorkspace) {
			t.Errorf("%s: Remove = %v, want ErrNotWorkspace", name, err)
		}
		if _, err := os.Lstat(dir); err != nil {
			t.Errorf("%s: a refused Remove touched it: %v", name, err)
		}
	}
	if err := workspace.Checkout(t.Context(), f.repo, "relative", f.base); err == nil {
		t.Error("Checkout accepted a relative directory")
	}
}

func TestAWorktreeLinkedToAnotherIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	other := f
	other.dir += "-other"
	f.checkout(t)
	other.checkout(t)
	// With the other's link, a commit made in dir would move the other worktree's HEAD.
	write(t, f.dir, ".git", read(t, other.dir, ".git"))
	f.retainErr(t, nil, workspace.ErrNotWorkspace)
	if err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base); !errors.Is(err, workspace.ErrNotWorkspace) {
		t.Errorf("Checkout = %v, want ErrNotWorkspace", err)
	}
	if err := workspace.Remove(t.Context(), f.repo, f.dir); !errors.Is(err, workspace.ErrNotWorkspace) {
		t.Errorf("Remove = %v, want ErrNotWorkspace", err)
	}
}

func TestCheckoutIgnoresHooksAndInheritedGitVariables(t *testing.T) {
	f := newFixture(t)
	other := newFixture(t)
	hook := filepath.Join(f.repo, ".git", "hooks", "post-checkout")
	write(t, f.repo, ".git/hooks/post-checkout", "#!/bin/sh\necho hooked > hooked.txt\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(other.repo, ".git"))
	t.Setenv("GIT_WORK_TREE", other.repo)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other.repo, "stray-index"))
	err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base)
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		if unsetErr := os.Unsetenv(name); unsetErr != nil {
			t.Fatal(unsetErr)
		}
	}
	if err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if got := git(t, f.dir, "status", "--porcelain"); got != "" {
		t.Errorf("fresh checkout has changes: %s", got)
	}
	absent(t, filepath.Join(other.repo, "stray-index"))
	if got := git(t, other.repo, "worktree", "list"); strings.Contains(got, f.dir) {
		t.Errorf("the worktree belongs to the repository the environment names: %s", got)
	}
}

func TestCheckoutConcurrently(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const callers = 8
	results := make(chan error, callers)
	for i := range callers {
		go func() {
			dir := f.dir
			if i%2 == 1 {
				dir = f.dir + "-" + string(rune('a'+i))
			}
			results <- workspace.Checkout(context.WithoutCancel(t.Context()), f.repo, dir, f.base)
		}()
	}
	for range callers {
		if err := <-results; err != nil {
			t.Errorf("Checkout: %v", err)
		}
	}
	if got := strings.Count(git(t, f.repo, "worktree", "list"), "\n"); got != 1+callers/2 {
		t.Errorf("%d linked worktrees, want one for each of the %d directories", got, 1+callers/2)
	}
}

// interruptCheckout cancels a checkout while git is writing its files. A smudge filter signals on one pipe that git has
// started and waits on another that nothing ever writes.
func (f fixture) interruptCheckout(t *testing.T) {
	t.Helper()
	started := filepath.Join(t.TempDir(), "started")
	never := filepath.Join(t.TempDir(), "never")
	for _, pipe := range []string{started, never} {
		if err := syscall.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, f.repo, "config", "filter.hold.smudge", "echo started > '"+started+"'; cat '"+never+"'")
	write(t, f.repo, ".git/info/attributes", "docs/guide.txt filter=hold\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	// The pipe is held open for writing too, so a checkout that never starts the filter ends the read below.
	hold, err := os.OpenFile(started, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	go func() {
		checkoutErr := workspace.Checkout(ctx, f.repo, f.dir, f.base)
		done <- checkoutErr
		if _, writeErr := hold.WriteString("ended\n"); writeErr != nil {
			t.Error(writeErr)
		}
	}()
	line := make([]byte, len("started\n"))
	n, err := hold.Read(line)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(line[:n]); got != "started\n" {
		t.Fatalf("checkout ended with %v before git wrote a file", <-done)
	}
	cancel()
	if err = <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted Checkout = %v, want context.Canceled", err)
	}
	git(t, f.repo, "config", "--remove-section", "filter.hold")
	if err = os.Remove(filepath.Join(f.repo, ".git/info/attributes")); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedCheckoutRecovers(t *testing.T) {
	t.Parallel()
	t.Run("checkout", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.interruptCheckout(t)
		f.checkout(t)
		if got := read(t, f.dir, "docs/guide.txt"); got != "guide\n" {
			t.Errorf("docs/guide.txt = %q", got)
		}
		if got := git(t, f.dir, "status", "--porcelain"); got != "" {
			t.Errorf("recovered checkout has changes: %s", got)
		}
	})
	t.Run("retain", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.interruptCheckout(t)
		f.retainErr(t, nil, workspace.ErrNotWorkspace)
	})
	t.Run("remove", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.interruptCheckout(t)
		if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		absent(t, f.dir)
	})
}

func TestCheckoutRecoversADeletedDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	f.checkout(t)

	write(t, f.dir, "app/list.txt", "worker\n")
	head := commit(t, f.dir, "Work nobody retained")
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	// Git's record of the lost directory is all that keeps the commit reachable.
	err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base)
	if !errors.Is(err, workspace.ErrUnretained) || !strings.Contains(err.Error(), head) {
		t.Fatalf("Checkout = %v, want ErrUnretained naming %s", err, head)
	}
	if err = workspace.Checkout(t.Context(), f.repo, f.dir, head); err != nil {
		t.Fatalf("Checkout of the lost directory's own commit: %v", err)
	}
	if got := read(t, f.dir, "app/list.txt"); got != "worker\n" {
		t.Errorf("app/list.txt = %q", got)
	}
}

func TestRetainKeepsEveryCommitAfterCleanup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	write(t, f.dir, "app/list.txt", "one\n")
	first := commit(t, f.dir, "First")
	write(t, f.dir, "app/odd\nname é.txt", "two\n")
	second := commit(t, f.dir, "Second")

	got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, []string{"app/"})
	if err != nil {
		t.Fatalf("Retain: %v", err)
	}
	if got.Commit != second {
		t.Errorf("Commit = %q, want %s", got.Commit, second)
	}
	if want := []string{"app/list.txt", "app/odd\nname é.txt"}; !slices.Equal(got.Paths, want) {
		t.Errorf("Paths = %q, want %q", got.Paths, want)
	}
	again, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, []string{"app/"})
	if err != nil || again.Commit != got.Commit || !slices.Equal(again.Paths, got.Paths) {
		t.Errorf("repeated Retain = %+v, %v; want %+v", again, err, got)
	}
	if err = workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	absent(t, f.dir)
	git(t, f.repo, "reflog", "expire", "--expire=now", "--all")
	git(t, f.repo, "gc", "--quiet", "--prune=now")
	if parent := git(t, f.repo, "rev-parse", second+"^"); parent != first {
		t.Errorf("retained parent = %s, want %s", parent, first)
	}
	if err = workspace.Checkout(t.Context(), f.repo, f.dir, second); err != nil {
		t.Fatalf("Checkout of retained work: %v", err)
	}
	if branches := git(t, f.repo, "for-each-ref", "--format=%(refname)", "refs/heads"); branches != "refs/heads/main" {
		t.Errorf("branches = %s, want only main", branches)
	}
}

func TestRetainAllowsUnchangedAndUnrestrictedWork(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	for _, owned := range [][]string{nil, {}, {"app/"}} {
		got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, owned)
		if err != nil || got.Commit != f.base || len(got.Paths) != 0 {
			t.Errorf("Retain unchanged with owned %q = %+v, %v; want the base", owned, got, err)
		}
	}
	if got := git(t, f.dir, "rev-parse", "HEAD"); got != f.base {
		t.Errorf("Retain made a commit: HEAD = %s", got)
	}
	write(t, f.dir, "docs/guide.txt", "changed\n")
	write(t, f.dir, "app/list.txt", "changed\n")
	head := commit(t, f.dir, "Anywhere")
	f.retainErr(t, []string{}, workspace.ErrScope)
	got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, nil)
	if err != nil || got.Commit != head || !slices.Equal(got.Paths, []string{"app/list.txt", "docs/guide.txt"}) {
		t.Errorf("Retain with nil owned = %+v, %v; want %s", got, err, head)
	}
}

func TestRetainRefusesWorkOutsideScope(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*testing.T, fixture){
		"plain change": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "docs/guide.txt", "changed\n")
			commit(t, f.dir, "Outside")
		},
		"longer name": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "app/list.txt.bak", "copy\n")
			commit(t, f.dir, "Outside")
		},
		"rename out of a foreign path": func(t *testing.T, f fixture) {
			t.Helper()
			git(t, f.dir, "mv", "docs/guide.txt", "owned/guide.txt")
			commit(t, f.dir, "Move")
		},
		"changed and reverted": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "docs/secret.txt", "secret\n")
			commit(t, f.dir, "Leak")
			git(t, f.dir, "rm", "-q", "docs/secret.txt")
			commit(t, f.dir, "Hide")
		},
		"smuggled in and out by merges": func(t *testing.T, f fixture) {
			t.Helper()
			// Neither the net difference nor any ordinary commit touches the foreign path, only the two merges do.
			merge := func(change func()) {
				head := git(t, f.dir, "rev-parse", "HEAD")
				git(t, f.dir, "commit", "-q", "--allow-empty", "-m", "Side")
				side := git(t, f.dir, "rev-parse", "HEAD")
				git(t, f.dir, "checkout", "-q", "--detach", head)
				git(t, f.dir, "merge", "-q", "--no-ff", "--no-commit", side)
				change()
				commit(t, f.dir, "Merge")
			}
			merge(func() { write(t, f.dir, "docs/secret.txt", "secret\n") })
			merge(func() { git(t, f.dir, "rm", "-q", "docs/secret.txt") })
		},
		"unrelated history": func(t *testing.T, f fixture) {
			t.Helper()
			git(t, f.dir, "checkout", "-q", "--orphan", "unrelated")
			git(t, f.dir, "rm", "-rqf", ".")
			write(t, f.dir, "docs/foreign.txt", "foreign\n")
			root := commit(t, f.dir, "Foreign root")
			git(t, f.dir, "checkout", "-q", "--detach", f.base)
			git(t, f.dir, "merge", "-q", "-s", "ours", "--allow-unrelated-histories", "-m", "Join", root)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			if err := os.MkdirAll(filepath.Join(f.dir, "owned"), 0o755); err != nil {
				t.Fatal(err)
			}
			change(t, f)
			head := git(t, f.dir, "rev-parse", "HEAD")
			f.retainErr(t, []string{"app/list.txt", "owned/"}, workspace.ErrScope)
			if got := git(t, f.dir, "rev-parse", "HEAD"); got != head {
				t.Errorf("refusal moved HEAD to %s", got)
			}
			// The explicit alternative keeps the work without a scope.
			if got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, nil); err != nil || got.Commit != head {
				t.Errorf("unrestricted Retain = %+v, %v; want %s", got, err, head)
			}
		})
	}
}

func TestRetainSeesASubmodulePinItsConfigurationHides(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, ".gitmodules", "[submodule \"dep\"]\n\tpath = docs/dep\n\turl = ../dep\n\tignore = all\n")
	f.base = commit(t, f.repo, "Declare a submodule")
	f.checkout(t)
	git(t, f.dir, "update-index", "--add", "--cacheinfo", "160000,"+f.base+",docs/dep")
	git(t, f.dir, "commit", "-q", "-m", "Pin")
	if err := os.MkdirAll(filepath.Join(f.dir, "docs/dep"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.retainErr(t, []string{"app/"}, workspace.ErrScope)
	diff, err := workspace.Diff(t.Context(), f.repo, f.base, git(t, f.dir, "rev-parse", "HEAD"))
	if err != nil || !strings.Contains(diff, "+Subproject commit "+f.base) {
		t.Errorf("Diff = %q, %v; want the pin", diff, err)
	}
}

func TestRetainRefusesAMalformedScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	for _, owned := range []string{"", "/etc/", "../project/", "app/../docs/", "./", "app//"} {
		f.retainErr(t, []string{"app/", owned}, workspace.ErrScope)
	}
}

// uncommitted returns ways a worktree can hold work that is in no commit. Each leaves HEAD where it was.
func uncommitted() map[string]func(*testing.T, fixture) {
	return map[string]func(*testing.T, fixture){
		"unstaged": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "app/list.txt", "changed\n")
		},
		"staged": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "app/new.txt", "new\n")
			git(t, f.dir, "add", "-A")
		},
		"untracked under hiding configuration": func(t *testing.T, f fixture) {
			t.Helper()
			git(t, f.repo, "config", "status.showUntrackedFiles", "no")
			write(t, f.dir, "app/new.txt", "new\n")
		},
		"assumed unchanged": func(t *testing.T, f fixture) {
			t.Helper()
			git(t, f.dir, "update-index", "--assume-unchanged", "app/list.txt")
			write(t, f.dir, "app/list.txt", "changed\n")
		},
		"skipped by the index": func(t *testing.T, f fixture) {
			t.Helper()
			git(t, f.dir, "update-index", "--skip-worktree", "app/list.txt")
			write(t, f.dir, "app/list.txt", "changed\n")
		},
		"unfinished merge with a clean tree": func(t *testing.T, f fixture) {
			t.Helper()
			head := git(t, f.dir, "rev-parse", "HEAD")
			git(t, f.dir, "commit", "-q", "--allow-empty", "-m", "Side")
			side := git(t, f.dir, "rev-parse", "HEAD")
			git(t, f.dir, "checkout", "-q", "--detach", head)
			git(t, f.dir, "merge", "-q", "--no-ff", "--no-commit", side)
		},
		"staged with the file restored": func(t *testing.T, f fixture) {
			t.Helper()
			before := read(t, f.dir, "app/list.txt")
			write(t, f.dir, "app/list.txt", "changed\n")
			git(t, f.dir, "add", "-A")
			write(t, f.dir, "app/list.txt", before)
		},
		"deleted": func(t *testing.T, f fixture) {
			t.Helper()
			if err := os.Remove(filepath.Join(f.dir, "app/list.txt")); err != nil {
				t.Fatal(err)
			}
		},
		"unresolved conflict": func(t *testing.T, f fixture) {
			t.Helper()
			head := git(t, f.dir, "rev-parse", "HEAD")
			for _, content := range []string{"before\n", "after\n"} {
				write(t, f.dir, "app/list.txt", content)
				commit(t, f.dir, "Side")
			}
			side := git(t, f.dir, "rev-parse", "HEAD")
			git(t, f.dir, "checkout", "-q", "--detach", head)
			out, err := exec.CommandContext(t.Context(), "git", "-C", f.dir, "cherry-pick", side).CombinedOutput()
			if err == nil || git(t, f.dir, "ls-files", "--unmerged") == "" {
				t.Fatalf("cherry-pick = %v, want a conflict: %s", err, out)
			}
		},
		"outside the owned paths": func(t *testing.T, f fixture) {
			t.Helper()
			write(t, f.dir, "docs/guide.txt", "changed\n")
			write(t, f.dir, "docs/new/secret.txt", "secret\n")
		},
	}
}

func TestRetainRefusesUncommittedWork(t *testing.T) {
	t.Parallel()
	for name, change := range uncommitted() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			change(t, f)
			f.retainErr(t, nil, workspace.ErrDirty)
			if err := workspace.Remove(t.Context(), f.repo, f.dir); !errors.Is(err, workspace.ErrDirty) {
				t.Errorf("Remove = %v, want ErrDirty", err)
			}
			if _, err := os.Lstat(f.dir); err != nil {
				t.Errorf("refused Remove touched the worktree: %v", err)
			}
		})
	}
}

func TestRetainRefusesReplacedHistory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "app/list.txt", "second\n")
	f.base = commit(t, f.repo, "Second")
	f.checkout(t)
	git(t, f.dir, "commit", "-q", "--amend", "-m", "Rewritten")
	head := git(t, f.dir, "rev-parse", "HEAD")
	f.retainErr(t, nil, workspace.ErrNotDescendant)
	// A replacement or a graft makes ordinary git report an ancestry the commits do not have.
	git(t, f.repo, "replace", "--graft", head, f.base)
	f.retainErr(t, nil, workspace.ErrNotDescendant)
	if ok, err := workspace.Contains(t.Context(), f.repo, head, f.base); err != nil || ok {
		t.Errorf("Contains through a replacement = %v, %v; want false", ok, err)
	}
	git(t, f.repo, "replace", "-d", head)
	write(t, f.repo, ".git/info/grafts", head+" "+f.base+"\n")
	f.retainErr(t, nil, workspace.ErrNotDescendant)
}

func TestRetainRequiresAnExactBaseAndAWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.retainErr(t, nil, workspace.ErrNotWorkspace)
	f.checkout(t)
	f.base = "HEAD"
	f.retainErr(t, nil, workspace.ErrRevision)
	f.base, f.dir = git(t, f.repo, "rev-parse", "HEAD"), f.repo
	f.retainErr(t, nil, workspace.ErrNotWorkspace)
}

func TestRemoveIsRepeatable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	write(t, f.dir, "build/cache", "ignored\n")
	for range 2 {
		if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		absent(t, f.dir)
	}
	if got := git(t, f.repo, "worktree", "list"); strings.Contains(got, f.dir) {
		t.Errorf("git still lists the worktree: %s", got)
	}
}

func TestRemovePreservesAnUnretainedCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	write(t, f.dir, "docs/guide.txt", "outside\n")
	head := commit(t, f.dir, "Out of scope")
	err := workspace.Remove(t.Context(), f.repo, f.dir)
	if !errors.Is(err, workspace.ErrUnretained) || !strings.Contains(err.Error(), head) {
		t.Fatalf("Remove = %v, want ErrUnretained naming %s", err, head)
	}
	if got := git(t, f.dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD = %s, want %s", got, head)
	}
	if err = os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	if err = workspace.Remove(t.Context(), f.repo, f.dir); !errors.Is(err, workspace.ErrUnretained) {
		t.Errorf("Remove of the lost directory = %v, want ErrUnretained", err)
	}
}

func TestRemoveRespectsAnotherLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	git(t, f.repo, "worktree", "lock", "--reason", "in use", f.dir)
	if err := workspace.Remove(t.Context(), f.repo, f.dir); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("Remove of a locked worktree = %v, want a refusal with the reason", err)
	}
	if got := read(t, f.dir, "app/list.txt"); got != "list\n" {
		t.Errorf("app/list.txt = %q", got)
	}
}

func TestInterruptedRemoveRecovers(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory mode that stops the removal")
	}
	for name, recoverWith := range map[string]func(*testing.T, fixture){
		"remove": func(t *testing.T, f fixture) {
			t.Helper()
			if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
				t.Fatalf("Remove: %v", err)
			}
			absent(t, f.dir)
		},
		"checkout": func(t *testing.T, f fixture) {
			t.Helper()
			f.checkout(t)
			if got := git(t, f.dir, "status", "--porcelain"); got != "" {
				t.Errorf("recovered checkout has changes: %s", got)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.checkout(t)
			write(t, f.dir, "build/sealed/file", "x\n")
			sealed := filepath.Join(f.dir, "build", "sealed")
			if err := os.Chmod(sealed, 0o500); err != nil {
				t.Fatal(err)
			}
			err := workspace.Remove(t.Context(), f.repo, f.dir)
			if chmodErr := os.Chmod(sealed, 0o700); chmodErr != nil {
				t.Fatal(chmodErr)
			}
			if err == nil {
				t.Fatal("Remove succeeded with a directory it could not empty")
			}
			recoverWith(t, f)
		})
	}
}

func TestRemoveWithSubmodules(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	dep := newFixture(t)
	git(t, f.repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", dep.repo, "dep")
	f.base = commit(t, f.repo, "Add dependency")
	f.checkout(t)
	if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
		t.Fatalf("Remove with an unpopulated submodule: %v", err)
	}
	f.checkout(t)
	git(t, f.dir, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
		t.Fatalf("Remove with a submodule its remote holds: %v", err)
	}
	f.checkout(t)
	git(t, f.dir, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init")
	// The new submodule commit is only inside this worktree, though the commit that pins it is retained.
	write(t, f.dir, "dep/app/list.txt", "local\n")
	commit(t, filepath.Join(f.dir, "dep"), "Local")
	commit(t, f.dir, "Pin")
	got, err := workspace.Retain(t.Context(), f.repo, f.dir, f.base, []string{"dep"})
	if err != nil || !slices.Equal(got.Paths, []string{"dep"}) {
		t.Fatalf("Retain of a submodule pin = %+v, %v", got, err)
	}
	if err := workspace.Remove(t.Context(), f.repo, f.dir); !errors.Is(err, workspace.ErrUnretained) {
		t.Fatalf("Remove with a local submodule commit = %v, want ErrUnretained", err)
	}
	if got := read(t, f.dir, "dep/app/list.txt"); got != "local\n" {
		t.Errorf("submodule content = %q", got)
	}
}

func TestDiffShowsTheExactRange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "app/list.txt", "[]\n")
	write(t, f.repo, "app/latin.txt", "caf\xe9\n")
	head := commit(t, f.repo, "Show an empty list")
	git(t, f.repo, "config", "diff.external", "false")
	git(t, f.repo, "config", "color.ui", "always")
	git(t, f.repo, "config", "diff.upper.command", "false")
	git(t, f.repo, "config", "diff.upper.textconv", "tr a-z A-Z <")
	write(t, f.repo, ".git/info/attributes", "*.txt diff=upper\n")
	write(t, f.repo, "app/list.txt", "uncommitted\n")

	got, err := workspace.Diff(t.Context(), f.repo, f.base, head)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	for _, want := range []string{"2 files changed", "--- a/app/list.txt\n+++ b/app/list.txt\n", "\n-list\n+[]\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("Diff lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "uncommitted") || strings.Contains(got, "\x1b") {
		t.Errorf("Diff shows the working tree or color:\n%s", got)
	}
	if !utf8.ValidString(got) {
		t.Error("Diff is not valid UTF-8")
	}
	if got, err = workspace.Diff(t.Context(), f.repo, head, head); err != nil || got != "" {
		t.Errorf("Diff of one commit = %q, %v; want empty", got, err)
	}
	for _, bad := range []string{"--output=stolen", "missing", ""} {
		if _, err = workspace.Diff(t.Context(), f.repo, bad, head); !errors.Is(err, workspace.ErrRevision) {
			t.Errorf("Diff from %q = %v, want ErrRevision", bad, err)
		}
	}
	absent(t, filepath.Join(f.repo, "stolen"))
}

func TestDiffIsBoundedAndSaysSo(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "app/big.txt", strings.Repeat("é line of a very large file\n", 200_000))
	write(t, f.repo, "app/zebra.txt", "last\n")
	head := commit(t, f.repo, "Large")
	got, err := workspace.Diff(t.Context(), f.repo, f.base, head)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if len(got) > workspace.DiffLimit {
		t.Errorf("Diff is %d bytes, want at most %d", len(got), workspace.DiffLimit)
	}
	if !utf8.ValidString(got) {
		t.Error("truncated Diff is not valid UTF-8")
	}
	// The summary still names the file whose patch was cut off.
	if !strings.Contains(got, "app/zebra.txt") {
		t.Error("truncated Diff does not name every changed file")
	}
	last := got[strings.LastIndex(strings.TrimSuffix(got, "\n"), "\n")+1:]
	if !strings.Contains(last, "truncated") || !strings.Contains(last, f.base) || !strings.Contains(last, head) {
		t.Errorf("Diff ends %q, want a truncation note naming both commits", last)
	}
}

func TestContains(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "app/list.txt", "next\n")
	head := commit(t, f.repo, "Next")
	for _, c := range []struct {
		head, ancestor string
		want           bool
	}{{head, f.base, true}, {head, head, true}, {f.base, head, false}, {"main", f.base, true}} {
		got, err := workspace.Contains(t.Context(), f.repo, c.head, c.ancestor)
		if err != nil || got != c.want {
			t.Errorf("Contains(%s, %s) = %v, %v; want %v", c.head, c.ancestor, got, err, c.want)
		}
	}
	missing := strings.Repeat("1", 40)
	for _, pair := range [][2]string{{head, missing}, {missing, head}, {"--all", head}} {
		if _, err := workspace.Contains(t.Context(), f.repo, pair[0], pair[1]); !errors.Is(err, workspace.ErrRevision) {
			t.Errorf("Contains(%s, %s) = %v, want ErrRevision", pair[0], pair[1], err)
		}
	}
	if _, err := workspace.Contains(t.Context(), t.TempDir(), head, f.base); err == nil {
		t.Error("Contains outside a repository succeeded")
	}
}

func TestCheckoutInUnusualLayouts(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*testing.T, *fixture){
		"empty directory": func(t *testing.T, f *fixture) {
			t.Helper()
			if err := os.MkdirAll(f.dir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"parent is a symbolic link": func(t *testing.T, f *fixture) {
			t.Helper()
			target := t.TempDir()
			link := filepath.Join(filepath.Dir(f.repo), "link")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			f.dir = filepath.Join(link, "new", "one")
		},
		"relative worktree links": func(t *testing.T, f *fixture) {
			t.Helper()
			git(t, f.repo, "config", "worktree.useRelativePaths", "true")
		},
		"sparse main tree": func(t *testing.T, f *fixture) {
			t.Helper()
			git(t, f.repo, "sparse-checkout", "set", "app")
		},
		"bare repository": func(t *testing.T, f *fixture) {
			t.Helper()
			bare := filepath.Join(filepath.Dir(f.repo), "bare.git")
			git(t, f.repo, "clone", "-q", "--bare", f.repo, bare)
			f.repo = bare
		},
		"repository named by a linked worktree": func(t *testing.T, f *fixture) {
			t.Helper()
			linked := filepath.Join(filepath.Dir(f.repo), "linked")
			git(t, f.repo, "worktree", "add", "-q", "--detach", linked)
			f.repo = linked
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			prepare(t, &f)
			f.checkout(t)
			f.checkout(t)
			if got := read(t, f.dir, "docs/guide.txt"); got != "guide\n" {
				t.Errorf("docs/guide.txt = %q", got)
			}
			if got, err := workspace.Retain(
				t.Context(),
				f.repo,
				f.dir,
				f.base,
				nil,
			); err != nil ||
				got.Commit != f.base {
				t.Errorf("Retain = %+v, %v", got, err)
			}
			if err := workspace.Remove(t.Context(), f.repo, f.dir); err != nil {
				t.Errorf("Remove: %v", err)
			}
			absent(t, f.dir)
		})
	}
}

func TestCheckoutRefusesFiltersThatChangeTheCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	git(t, f.repo, "config", "filter.stamp.smudge", "cat; echo stamped")
	write(t, f.repo, ".git/info/attributes", "docs/guide.txt filter=stamp\n")
	err := workspace.Checkout(t.Context(), f.repo, f.dir, f.base)
	if err == nil || !strings.Contains(err.Error(), "docs/guide.txt") {
		t.Fatalf("Checkout = %v, want a refusal naming docs/guide.txt", err)
	}
	absent(t, f.dir)
}

func TestRetainCountsAnOlderVersionAMergeRestored(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	older := f.base
	write(t, f.repo, "docs/guide.txt", "newer\n")
	f.base = commit(t, f.repo, "Newer guide")
	f.checkout(t)
	git(t, f.dir, "merge", "-q", "--no-ff", "--no-commit", "-s", "ours", git(t, f.repo, "commit-tree", "-p", older,
		"-m", "Side", older+"^{tree}"))
	// The merge matches its second parent here, so on its own it wrote nothing.
	git(t, f.dir, "checkout", "-q", older, "--", "docs/guide.txt")
	commit(t, f.dir, "Merge the older guide")
	f.retainErr(t, []string{"app/"}, workspace.ErrScope)
}

func TestLostWorktreeSomeoneLockedStays(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	git(t, f.repo, "worktree", "lock", "--reason", "on a removable disk", f.dir)
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"Checkout": func() error { return workspace.Checkout(t.Context(), f.repo, f.dir, f.base) },
		"Remove":   func() error { return workspace.Remove(t.Context(), f.repo, f.dir) },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), "removable disk") {
			t.Errorf("%s = %v, want a refusal with the lock's reason", name, err)
		}
	}
}

func TestProjectRootChecksCommonDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	if got := workspace.ProjectRoot(f.dir); got != f.repo {
		t.Fatalf("linked root = %q, want %q", got, f.repo)
	}
	admin := git(t, f.dir, "rev-parse", "--absolute-git-dir")
	other := newFixture(t)
	write(t, admin, "commondir", filepath.Join(other.repo, ".git")+"\n")
	if got := workspace.ProjectRoot(f.dir); got != f.dir {
		t.Errorf("foreign common directory grouped under %q", got)
	}
}

func TestProjectRootBoundsGitMetadata(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.checkout(t)
	admin := git(t, f.dir, "rev-parse", "--absolute-git-dir")
	for _, path := range []string{filepath.Join(f.dir, ".git"), filepath.Join(admin, "gitdir"), filepath.Join(admin, "commondir")} {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Repeated separators still resolve to the same path if an
		// unbounded reader accepts the entire marker.
		padded := strings.Replace(string(original), "/", strings.Repeat("/", 64<<10), 1)
		write(t, filepath.Dir(path), filepath.Base(path), padded)
		if got := workspace.ProjectRoot(f.dir); got != f.dir {
			t.Errorf("oversized %s grouped under %q", path, got)
		}
		write(t, filepath.Dir(path), filepath.Base(path), string(original))
	}
}

func TestSeparateCommonDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	common := filepath.Join(t.TempDir(), "product.git")
	git(t, f.repo, "init", "--separate-git-dir", common)
	for _, name := range []string{"a", "b"} {
		dir := filepath.Join(t.TempDir(), name)
		git(t, f.repo, "worktree", "add", "--detach", dir, "HEAD")
		if got := workspace.ProjectRoot(dir); got != common {
			t.Errorf("project for %s = %s, want %s", dir, got, common)
		}
	}
}
