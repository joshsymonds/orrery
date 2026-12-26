package workspace_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
)

// link makes name a symbolic link to target, as Git records it.
func link(t *testing.T, dir, name, target string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestTrackedFollowsASymlinkedGuide(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "docs/deploy.md", "deploy\n")
	link(t, f.repo, ".orrery/delivery.md", "../docs/deploy.md")
	rev := commit(t, f.repo, "Guide as a link")

	files, err := workspace.Tracked(t.Context(), f.repo, rev)
	if err != nil {
		t.Fatalf("Tracked: %v", err)
	}
	want := git(t, f.repo, "rev-parse", rev+":docs/deploy.md")
	if got := files[".orrery/delivery.md"]; got != want {
		t.Errorf("Tracked[.orrery/delivery.md] = %q, want the blob of docs/deploy.md %q", got, want)
	}
	if got := files["docs/deploy.md"]; got != want {
		t.Errorf("Tracked[docs/deploy.md] = %q, want %q", got, want)
	}
}

func TestTrackedFollowsChainsOfSymlinks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	write(t, f.repo, "docs/deploy.md", "deploy\n")
	link(t, f.repo, "docs/runbook.md", "deploy.md")
	link(t, f.repo, ".orrery/delivery.md", "../docs/runbook.md")
	rev := commit(t, f.repo, "Chain of links")

	files, err := workspace.Tracked(t.Context(), f.repo, rev)
	if err != nil {
		t.Fatalf("Tracked: %v", err)
	}
	want := git(t, f.repo, "rev-parse", rev+":docs/deploy.md")
	for _, name := range []string{".orrery/delivery.md", "docs/runbook.md"} {
		if got := files[name]; got != want {
			t.Errorf("Tracked[%s] = %q, want %q", name, got, want)
		}
	}
}

func TestTrackedOmitsSymlinksThatResolveToNothingTracked(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	link(t, f.repo, "dangling.md", "missing.md")
	link(t, f.repo, "outside.md", "../../etc/passwd")
	link(t, f.repo, "absolute.md", "/etc/passwd")
	link(t, f.repo, "into-dir.md", "docs")
	link(t, f.repo, "loop-a.md", "loop-b.md")
	link(t, f.repo, "loop-b.md", "loop-a.md")
	rev := commit(t, f.repo, "Links that aim nowhere tracked")

	files, err := workspace.Tracked(t.Context(), f.repo, rev)
	if err != nil {
		t.Fatalf("Tracked: %v", err)
	}
	for _, name := range []string{"dangling.md", "outside.md", "absolute.md", "into-dir.md", "loop-a.md", "loop-b.md"} {
		if blob, ok := files[name]; ok {
			t.Errorf("Tracked[%s] = %q, want it omitted", name, blob)
		}
	}
	if _, ok := files["app/list.txt"]; !ok {
		t.Error("Tracked lost a regular file")
	}
}
