package enginehost

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
)

// TestGradleEnvironThroughHost makes the Gradle home through a Host that records its calls. The home is made with
// MkdirAll under the state directory, its gradle.properties is written with WriteFile under a name of its own and
// renamed into place with Rename, the machine's settings are
// read through the same Host, and the user's caches are linked in with Symlink. Those are the only calls that change
// the file system, so they are the only ones checked, with the reads of the machine's settings.
func TestGradleEnvironThroughHost(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	user := t.TempDir()
	if err := os.Mkdir(filepath.Join(user, "caches"), 0o700); err != nil {
		t.Fatalf("make the user's caches: %v", err)
	}
	machine := t.TempDir()
	recorder := hostexectest.NewRecorder(hostexec.NewLocal())
	if _, err := GradleEnviron(
		t.Context(),
		recorder,
		[]string{"KEEP=1"},
		stateDir,
		user,
		machine,
		discardGradleLog(),
	); err != nil {
		t.Fatalf("GradleEnviron: %v", err)
	}
	home := filepath.Join(stateDir, gradleHomeName)
	var changes []string
	for _, call := range recorder.Calls() {
		switch call.Op {
		case "MkdirAll", "WriteFile", "Rename", "Remove", "RemoveAll", "Symlink", "ReadFile", "ReadDir":
			changes = append(changes, call.Op+" "+call.Path)
		}
	}
	want := []string{
		"MkdirAll " + home,
		"ReadFile " + filepath.Join(machine, "gradle.properties"),
		"WriteFile " + filepath.Join(home, "gradle.properties.orrery-writing"),
		"Rename " + filepath.Join(home, "gradle.properties"),
		"ReadDir " + filepath.Join(machine, "init.d"),
		"ReadDir " + filepath.Join(home, "init.d"),
		"Symlink " + filepath.Join(home, "caches"),
	}
	if !slices.Equal(changes, want) {
		t.Fatalf("recorded changes = %q, want %q", changes, want)
	}
}
