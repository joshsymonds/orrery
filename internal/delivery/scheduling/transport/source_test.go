package transport_test

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
)

type fixture struct {
	t    *testing.T
	repo string
}

// Share only the bytes of the initial two commits. Each test can change
// its worktree, refs, index and filter configuration independently.
var sourceHistory struct { //nolint:gochecknoglobals // immutable shared fixture initialized once for parallel tests
	sync.Once
	files fstest.MapFS
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	sourceHistory.Do(func() {
		repo := os.DirFS(initialHistory(t).repo)
		sourceHistory.files = fstest.MapFS{}
		err := fs.WalkDir(repo, ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, readErr := fs.ReadFile(repo, path)
			if readErr == nil {
				sourceHistory.files[path] = &fstest.MapFile{Data: data, Mode: 0o600}
			}
			return readErr
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	f := &fixture{t, t.TempDir()}
	if err := os.CopyFS(f.repo, sourceHistory.files); err != nil {
		t.Fatal(err)
	}
	return f
}

func initialHistory(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t, t.TempDir()}
	f.git("init", "-q", "-b", "main")
	f.git("config", "commit.gpgsign", "false")
	f.git("config", "user.email", "test@example.test")
	f.git("config", "user.name", "Fixture")
	f.write("removed-later", "synthetic-history-value\n")
	f.write(".gitignore", "ignored\n.env*\nout/\n")
	f.commit("First")
	f.git("rm", "-q", "removed-later")
	f.write("greeting", "committed\n")
	f.write("deleted", "still here\n")
	f.commit("Second")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	out, err := exec.CommandContext(f.t.Context(), "git", append([]string{"-C", f.repo}, args...)...).CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(name, data string) {
	f.t.Helper()
	path := filepath.Join(f.repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) commit(message string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

func (f *fixture) head() string {
	f.t.Helper()
	return f.git("rev-parse", "HEAD")
}

func wantError(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: %v, want %v", what, err, want)
	}
}

func TestSnapshotRefusesWhatWasNotDeclaredOrCannotTravel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	head := f.head()
	pack := func() string { return filepath.Join(t.TempDir(), "pack") }
	snapshot := func(edits ...string) error {
		_, err := transport.Snapshot(t.Context(), f.repo, head, edits, pack())
		return err
	}
	f.write("greeting", "edited\n")
	wantError(t, "undeclared edit", snapshot(), transport.ErrUndeclared)
	f.write("extra", "untracked\n")
	wantError(t, "undeclared new file", snapshot("greeting"), transport.ErrUndeclared)
	f.write(".env", "TOKEN=synthetic\n")
	wantError(t, "ignored file declared as source", snapshot("greeting", "extra", ".env"), transport.ErrInvalid)
	wantError(t, "path outside", snapshot("greeting", "extra", "../x"), transport.ErrInvalid)
	wantError(t, "unchanged path", snapshot("greeting", "extra", "deleted"), transport.ErrInvalid)
	if err := snapshot("greeting", "extra"); err != nil {
		t.Fatalf("declared edits: %v", err)
	}
	if _, err := transport.Snapshot(t.Context(), f.repo, "HEAD", nil, pack()); !errors.Is(err, transport.ErrInvalid) {
		t.Errorf("a moving name: %v, want %v", err, transport.ErrInvalid)
	}
	f.git("checkout", "-q", "--", ".")
	if err := os.Remove(filepath.Join(f.repo, "extra")); err != nil {
		t.Fatal(err)
	}
	f.write(".gitattributes", "*.bin filter=orrery-test-filter\n")
	f.write("large.bin", "pointer\n")
	f.commit("Filtered")
	head = f.head()
	wantError(t, "filtered content", snapshot(), transport.ErrNonportable)
	f.git("config", "filter.orrery-test-filter.clean", "tee .git/filtered")
	f.write("large.bin", "edited pointer\n")
	wantError(t, "filtered edit", snapshot("large.bin"), transport.ErrNonportable)
	if _, err := os.Stat(filepath.Join(f.repo, ".git", "filtered")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source conversion ran before rejection: %v", err)
	}
	f.git("config", "--unset", "filter.orrery-test-filter.clean")
	f.git("restore", "large.bin")
	f.git("rm", "-q", ".gitattributes", "large.bin")
	f.git("update-index", "--add", "--cacheinfo", "160000,"+head+",module")
	f.git("commit", "-q", "-m", "Submodule")
	head = f.head()
	if err := os.Mkdir(filepath.Join(f.repo, "module"), 0o700); err != nil {
		t.Fatal(err)
	}
	wantError(t, "submodule", snapshot(), transport.ErrNonportable)
}

func TestSnapshotKeepsDeletionWithIgnoredLocalCopy(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("settings.local", "default\n")
	f.commit("Track defaults")
	f.write(".gitignore", "settings.local\n")
	f.git("rm", "--cached", "settings.local")
	f.write("settings.local", "local value\n")

	selectedTree := f.git("write-tree")
	f.git("add", ".gitignore")
	fullTree := f.git("write-tree")
	pack := func() string { return filepath.Join(t.TempDir(), "pack") }
	full, err := transport.Snapshot(t.Context(), f.repo, f.head(), []string{".gitignore", "settings.local"}, pack())
	if err != nil || full.Tree != fullTree {
		t.Errorf("full tree %q, want %q, err %v", full.Tree, fullTree, err)
	}
	selected, err := transport.Select(t.Context(), f.repo, f.head(), []string{"settings.local"}, pack(), true, "")
	if err != nil || selected.Tree != selectedTree || selected.Excluded != 1 {
		t.Errorf("selected %+v, want tree %q and one exclusion, err %v", selected, selectedTree, err)
	}

	// A visible untracked replacement at the same path is a workspace edit.
	f.git("restore", "--staged", "--worktree", ".gitignore")
	f.git("add", "settings.local")
	replacedTree := f.git("write-tree")
	f.git("rm", "--cached", "settings.local")
	replaced, err := transport.Snapshot(t.Context(), f.repo, f.head(), []string{"settings.local"}, pack())
	if err != nil || replaced.Tree != replacedTree {
		t.Errorf("replacement tree %q, want %q, err %v", replaced.Tree, replacedTree, err)
	}
}

func TestShipsExactlyTheApprovedSource(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	head := f.head()
	base := f.git("rev-parse", head+"~1")
	history := f.git("rev-parse", base+":removed-later")
	f.write("greeting", "edited")
	f.write("added/new", "new")
	if err := os.Remove(filepath.Join(f.repo, "deleted")); err != nil {
		t.Fatal(err)
	}
	f.write("note", "private")
	for _, comparison := range []string{"", base} {
		dir := t.TempDir()
		pack := filepath.Join(dir, "pack")
		s, err := transport.Select(
			t.Context(),
			f.repo,
			head,
			[]string{"greeting", "added/new", "deleted"},
			pack,
			true,
			comparison,
		)
		if err != nil || s.Excluded != 1 || len(s.Edits) != 3 || s.Tree == s.Base {
			t.Fatalf("%+v %v", s, err)
		}
		f.write("greeting", "later")
		dst := filepath.Join(dir, "checkout")
		if err = transport.Checkout(t.Context(), dst, pack, s); err != nil {
			t.Fatal(err)
		}
		target := fixture{t, dst}
		if got := target.git(
			"status",
			"--porcelain",
		); got != "A  added/new\nD  deleted\nM  greeting" || target.head() != head ||
			target.git("show", ":greeting") != "edited" {
			t.Fatal(got)
		}
		if _, err = os.Stat(filepath.Join(dst, "note")); !os.IsNotExist(err) {
			t.Fatal("shipped unrelated note")
		}
		objects := strings.Fields(target.git("cat-file", "--batch-all-objects", "--batch-check=%(objectname)"))
		for _, id := range []string{base, history} {
			if slices.Contains(objects, id) != (comparison != "") {
				t.Fatalf("unexpected scope for object %s with comparison %q", id, comparison)
			}
		}
		if comparison != "" && target.git("show", base+":removed-later") != "synthetic-history-value" {
			t.Fatal("missing comparison content")
		}
		f.write("greeting", "edited")
	}
}

func TestSelectedIgnoresUnrelatedIndexFlags(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.git("update-index", "--assume-unchanged", "deleted")
	f.write("greeting", "selected")
	head := f.head()
	_, err := transport.Snapshot(t.Context(), f.repo, head, []string{"greeting"}, "")
	wantError(t, "full workspace", err, transport.ErrUndeclared)
	s, err := transport.Select(t.Context(), f.repo, head, []string{"greeting"}, "", true, "")
	if err != nil || len(s.Edits) != 1 || s.Edits[0].Path != "greeting" || s.Excluded != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestSnapshotReplacesFilesAndDirectories(t *testing.T) {
	t.Parallel()
	for before, after := range map[string]string{"config": "config/main", "config/main": "config"} {
		t.Run(before, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(before, "old")
			f.commit("Before")
			f.git("rm", "-q", before)
			f.write(after, "new")
			f.git("add", after)
			s, err := transport.Snapshot(t.Context(), f.repo, f.head(), []string{after, before}, "")
			if err != nil || len(s.Edits) != 2 || s.Tree != f.git("write-tree") {
				t.Fatalf("%+v %v", s, err)
			}
		})
	}
}

func TestVerifyRefusesHiddenChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pack := filepath.Join(t.TempDir(), "pack")
	s, err := transport.SnapshotCommit(t.Context(), f.repo, f.head(), pack)
	if err != nil {
		t.Fatal(err)
	}
	target := fixture{t, filepath.Join(t.TempDir(), "workspace")}
	if err = transport.Checkout(t.Context(), target.repo, pack, s); err != nil {
		t.Fatal(err)
	}
	target.git("update-index", "--assume-unchanged", "greeting")
	target.write("greeting", "hidden change")
	wantError(t, "hidden edit", transport.Verify(t.Context(), target.repo, s, true), transport.ErrInvalid)
}

func TestSelectedDeletionBelowReplacementSymlink(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("old/file", "original")
	f.write("other/file", "unselected")
	f.commit("Directories")
	if err := os.RemoveAll(filepath.Join(f.repo, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other", filepath.Join(f.repo, "old")); err != nil {
		t.Fatal(err)
	}
	s, err := transport.Select(t.Context(), f.repo, f.head(), []string{"old/file"}, "", true, "")
	if err != nil || s.Excluded != 1 || !slices.Equal(s.Edits, []transport.Edit{{Path: "old/file"}}) {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestWorkspaceHeadChecksWorktreeRoot(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	linked := filepath.Join(t.TempDir(), "linked")
	f.git("worktree", "add", "-q", "--detach", linked, "HEAD")
	head, err := (transport.Workspace{Root: linked}).Head(t.Context())
	if err != nil || head != f.head() {
		t.Fatalf("linked worktree: %q %v", head, err)
	}
	marker, err := os.ReadFile(filepath.Join(linked, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	copied := t.TempDir()
	if err := os.WriteFile(filepath.Join(copied, ".git"), marker, 0o600); err != nil {
		t.Fatal(err)
	}
	f.write("nested/file", "content")
	for _, dir := range []string{copied, filepath.Join(f.repo, "nested"), "."} {
		_, err := (transport.Workspace{Root: dir}).Head(t.Context())
		wantError(t, dir, err, transport.ErrInvalid)
	}
}

func TestSelectedConflictKeepsWorktreeResolution(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	// UD means the other side deleted the path. The local resolution still exists.
	base := f.git("rev-parse", "HEAD:greeting")
	f.write("greeting", "resolved\n")
	ours := f.git("hash-object", "-w", "greeting")
	f.git("update-index", "--force-remove", "greeting")
	cmd := exec.CommandContext(t.Context(), "git", "-C", f.repo, "update-index", "--index-info")
	cmd.Stdin = strings.NewReader("100644 " + base + " 1\tgreeting\n100644 " + ours + " 2\tgreeting\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	if status := f.git("status", "--porcelain"); status != "UD greeting" {
		t.Fatal(status)
	}
	s, err := transport.Select(t.Context(), f.repo, f.head(), []string{"greeting"}, "", true, "")
	if err != nil || len(s.Edits) != 1 || s.Edits[0].Blob != ours {
		t.Fatalf("%+v %v", s, err)
	}
}
