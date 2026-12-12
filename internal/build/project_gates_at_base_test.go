package build

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// lintProject is a project file that defines lint with the argv /opt/tools/lint.
const lintProject = "[gates]\n[gates.lint]\nargv = [\"/opt/tools/lint\"]\nlimit = 60\n"

// lintArgvAtBase returns the argv the base's project file gives lint.
func lintArgvAtBase() []string {
	return []string{"/opt/tools/lint"}
}

// projectGatesAtBaseEpic returns an epic whose repository's base commit holds lintProject, with the base set.
func projectGatesAtBaseEpic(t *testing.T) store.ChangeRow {
	t.Helper()
	epic, _ := readoptEpic(t)
	epic.Base = readoptCommit(t, epic.Repository, lintProject)
	return epic
}

func TestProjectGatesAtBaseResolveGateReadsBase(t *testing.T) {
	t.Parallel()
	path := func(epic store.ChangeRow) string {
		return filepath.Join(epic.Repository, ".orrery", "project.toml")
	}
	for _, tc := range []struct {
		label string
		// change leaves the working tree without lint, by a branch or by an edit.
		change func(t *testing.T, epic store.ChangeRow)
	}{
		{"the branch removes the project file", func(t *testing.T, epic store.ChangeRow) {
			t.Helper()
			buildRun(t, epic.Repository, "switch", "-q", "-c", "without-lint")
			if err := os.Remove(path(epic)); err != nil {
				t.Fatal(err)
			}
			readoptCommit(t, epic.Repository, "")
		}},
		{"the branch removes the gate", func(t *testing.T, epic store.ChangeRow) {
			t.Helper()
			buildRun(t, epic.Repository, "switch", "-q", "-c", "without-lint")
			readoptCommit(t, epic.Repository, "[gates]\n[gates.other]\nargv = [\"/opt/tools/other\"]\nlimit = 5\n")
		}},
		{"the edit changes the argv", func(t *testing.T, epic store.ChangeRow) {
			t.Helper()
			writeReadoptFile(t, path(epic), "[gates]\n[gates.lint]\nargv = [\"/opt/tools/edited\"]\nlimit = 60\n")
		}},
		{"the edit drops the gate", func(t *testing.T, epic store.ChangeRow) {
			t.Helper()
			writeReadoptFile(t, path(epic), "[gates]\n[gates.other]\nargv = [\"/opt/tools/other\"]\nlimit = 5\n")
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			epic := projectGatesAtBaseEpic(t)
			tc.change(t, epic)

			got, err := ResolveGate(context.Background(), hostexec.NewLocal(), epic, "lint")
			if err != nil {
				t.Fatalf("ResolveGate(lint) = %v, want the base's lint gate", err)
			}
			if got.Name != "lint" || !slices.Equal(got.Argv, lintArgvAtBase()) {
				t.Errorf("ResolveGate(lint) = %+v, want the base's argv %q", got, lintArgvAtBase())
			}
		})
	}
}
