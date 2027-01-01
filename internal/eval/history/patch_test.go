package history_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/history"
)

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = repo
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, b)
	}
	return strings.TrimSuffix(string(b), "\n")
}

func commit(t *testing.T, repo, contents string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, "source"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "add", "source")
	git(t, repo, "commit", "-m", "example")
	return git(t, repo, "rev-parse", "HEAD")
}

func repository(t *testing.T) (repo, base string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "--template=")
	git(t, repo, "config", "user.name", "Example")
	git(t, repo, "config", "user.email", "source@example.test")
	return repo, commit(t, repo, "base\n")
}

func TestPatchRetainedCommits(t *testing.T) {
	repo, base := repository(t)
	commit(t, repo, "intermediate\n")
	result := commit(t, repo, "answer\n")
	commit(t, repo, "later\n")
	git(t, repo, "replace", base, result)
	git(t, repo, "config", "diff.external", "false")
	t.Setenv("GIT_DIR", t.TempDir())
	item := engineering(base, result)
	item.Gold.Oracle = &bench.Oracle{Patch: "hidden", Check: []string{"false"}}
	for _, status := range []string{"ready", "blocked"} {
		item.Gold.Runs[0].Status = status
		patch, err := history.Patch(t.Context(), item, repo)
		if err != nil || !strings.HasSuffix(patch, "-base\n+answer\n") ||
			!strings.HasPrefix(patch, "diff --git a/source b/source\n") {
			t.Fatalf("retained diff %q, %v", patch, err)
		}
	}
	item.Gold.Runs[0].Revision = base
	if patch, err := history.Patch(t.Context(), item, repo); err != nil || patch != "" {
		t.Fatalf("unchanged %q %v", patch, err)
	}
	item.Gold.Runs[0].Revision = commit(t, repo, "binary\x00data")
	patch, err := history.Patch(t.Context(), item, repo)
	if err != nil || !strings.Contains(patch, "GIT binary patch") {
		t.Fatalf("binary %q %v", patch, err)
	}
}

func TestPatchUnavailable(t *testing.T) {
	repo, base := repository(t)
	tree := git(t, repo, "rev-parse", "HEAD^{tree}")
	multiple := engineering(base, base)
	multiple.Gold.Runs = append(multiple.Gold.Runs, bench.Record{Revision: base})
	for _, item := range []bench.Case{
		discovery(), {Input: bench.Input{Kind: "engineering", Revision: base}},
		engineering(base, ""), engineering("--help", base), engineering(base, "HEAD"), engineering(base, tree),
		engineering(revision, base), engineering(base, revision), engineering(revision, revision),
		multiple,
	} {
		if patch, err := history.Patch(t.Context(), item, repo); err == nil || patch != "" {
			t.Errorf("expected unavailable patch for %+v", item.Input)
		}
	}
	item := engineering(base, base)
	if _, err := history.Patch(t.Context(), item, ""); err == nil {
		t.Error("missing repository")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := history.Patch(ctx, item, repo); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation: %v", err)
	}
}
