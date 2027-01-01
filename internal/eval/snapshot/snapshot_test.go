package snapshot_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/snapshot"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, stderr.String())
	}
	return strings.TrimSuffix(string(out), "\n")
}

func write(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}

func source(t *testing.T, format string) (repo, revision string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "--object-format="+format, "-b", "main")
	git(t, repo, "config", "user.name", "Example Source")
	git(t, repo, "config", "user.email", "source@example.test")
	write(t, repo, "task", "history\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "history")
	write(t, repo, "task", "frozen\n")
	write(t, repo, ".gitattributes", "task export-ignore\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "start")
	return repo, git(t, repo, "rev-parse", "HEAD")
}

func TestPrepareIsolatesFrozenTree(t *testing.T) {
	repo, rev := source(t, "sha1")
	root := git(t, repo, "rev-parse", rev+"^{tree}")
	history := git(t, repo, "rev-parse", "HEAD^:task")
	git(t, repo, "remote", "add", "origin", "https://example.test/source")
	git(t, repo, "switch", "-c", "hidden")
	write(t, repo, "task", "answer\n")
	git(t, repo, "commit", "-am", "answer")
	git(t, repo, "repack", "-ad")
	answer := git(t, repo, "rev-parse", "HEAD:task")
	git(t, repo, "replace", rev, "HEAD")
	write(t, repo, "task", "dirty\n")
	write(t, repo, "extra", "untracked")
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	t.Setenv("GIT_ALTERNATE_OBJECT_DIRECTORIES", filepath.Join(repo, ".git", "objects"))

	dir := filepath.Join(t.TempDir(), "private run")
	tree, err := snapshot.Prepare(t.Context(), repo, rev, dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := tree.Workspace
	common := git(t, ws, "rev-parse", "--path-format=absolute", "--git-common-dir")
	for _, path := range []string{dir, ws, common} {
		info, err := os.Stat(path)
		if err != nil || !strings.HasPrefix(path, dir) || info.Mode().Perm() != 0o700 {
			t.Fatalf("expected private path inside %s, got %s (%v, %v)", dir, path, info, err)
		}
	}
	if common == git(t, ws, "rev-parse", "--absolute-git-dir") {
		t.Fatal("workspace is not a linked worktree")
	}
	if tree.Revision == rev || git(t, ws, "rev-list", "--all", "HEAD") != tree.Revision ||
		git(t, ws, "rev-parse", "HEAD^{tree}") != root || git(t, ws, "status", "--porcelain") != "" {
		t.Fatalf("expected a clean synthetic root at %s", tree.Revision)
	}
	if git(t, ws, "remote") != "" ||
		strings.Contains(git(t, ws, "config", "--local", "--list"), "source@example.test") {
		t.Fatal("source configuration leaked")
	}
	objects := git(t, ws, "cat-file", "--batch-all-objects", "--batch-check")
	for _, id := range []string{rev, history, answer} {
		if strings.Contains(objects, id) {
			t.Fatalf("unexpected source object %s", id)
		}
	}
}

func TestPrepareRejectsUnfrozenOrReusedInputs(t *testing.T) {
	repo, rev := source(t, "sha1")
	empty := filepath.Join(repo, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Prepare(t.Context(), empty, rev, filepath.Join(t.TempDir(), "run")); err == nil {
		t.Error("discovered a repository outside the trusted directory")
	}
	git(t, repo, "tag", "-a", "tag", "-m", "tag")
	for _, id := range []string{"HEAD", rev[:12], "--all", git(t, repo, "rev-parse", "tag"), strings.Repeat("0", 40)} {
		if _, err := snapshot.Prepare(t.Context(), repo, id, filepath.Join(t.TempDir(), "run")); err == nil {
			t.Errorf("accepted %q as a frozen commit", id)
		}
	}
	for _, dir := range []string{"relative", t.TempDir(), filepath.Join(t.TempDir(), "missing", "run")} {
		if _, err := snapshot.Prepare(t.Context(), repo, rev, dir); err == nil {
			t.Errorf("accepted destination %q", dir)
		}
	}
}

func TestPatchCapturesCommittedChanges(t *testing.T) {
	repo, rev := source(t, "sha256")
	tree, err := snapshot.Prepare(t.Context(), repo, rev, filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Fatal(err)
	}
	ws := tree.Workspace
	write(t, ws, "task", "solution  \n")
	git(t, ws, "commit", "-am", "first")
	write(t, ws, "added", "binary\x00data")
	git(t, ws, "add", "added")
	git(t, ws, "commit", "-m", "second")
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	patch, err := tree.Patch(t.Context())
	if err != nil || !strings.Contains(patch, "\n-frozen\n+solution  \n") ||
		!strings.Contains(patch, "GIT binary patch") {
		t.Fatalf("patch %q, error %v", patch, err)
	}
	write(t, repo, "result.patch", patch)
	git(t, repo, "apply", "--index", "result.patch")
	if git(t, repo, "write-tree") != git(t, ws, "rev-parse", "HEAD^{tree}") {
		t.Fatal("patch did not reconstruct the committed tree")
	}
}

func TestPatchRejectsIncompleteWork(t *testing.T) {
	repo, rev := source(t, "sha1")
	tree, err := snapshot.Prepare(t.Context(), repo, rev, filepath.Join(t.TempDir(), "run"))
	if err != nil {
		t.Fatal(err)
	}
	reject := func(reason string) {
		t.Helper()
		if patch, err := tree.Patch(t.Context()); err == nil || patch != "" {
			t.Fatalf("accepted %s: %q, %v", reason, patch, err)
		}
	}
	ws := tree.Workspace
	reject("unchanged HEAD")
	git(t, ws, "commit", "--allow-empty", "-m", "empty")
	reject("empty patch")
	write(t, ws, "task", "solution\n")
	git(t, ws, "commit", "-am", "solution")
	write(t, ws, "extra", "unfinished")
	reject("untracked file")
	git(t, ws, "add", "extra")
	reject("staged change")
	git(t, ws, "commit", "-m", "extra")
	write(t, ws, "task", "unfinished")
	reject("unstaged change")
	unrelated := git(t, ws, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
	git(t, ws, "reset", "--hard", unrelated)
	reject("unrelated history")
}
