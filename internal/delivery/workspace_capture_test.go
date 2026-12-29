package delivery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestLocalSnapshotRejectsFilterWithoutRunningIt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	roleGit(t, dir, "init", "-q", "-b", "main")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitattributes", "tracked filter=marker\n")
	write("tracked", "before\n")
	roleGit(t, dir, "add", ".")
	roleGit(
		t,
		dir,
		"-c",
		"user.name=Fixture",
		"-c",
		"user.email=test@example.test",
		"-c",
		"commit.gpgsign=false",
		"commit",
		"-qm",
		"Base",
	)
	roleGit(t, dir, "config", "filter.marker.clean", "tee .git/ran")
	write("tracked", "edited\n")
	n := &v1.Schedule{Selected: true, Edits: []string{"tracked"}}
	_, _, err := captureCheckout(t.Context(), dir, n, "", filepath.Join(t.TempDir(), "pack"), false)
	if !errors.Is(err, transport.ErrNonportable) {
		t.Errorf("filtered capture: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("clean driver ran during capture: %v", err)
	}
}
