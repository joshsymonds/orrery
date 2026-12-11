package planner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/store"
)

// otherProject is a project file that defines only other, a gate lint is not.
const otherProject = "[gates]\n[gates.other]\nargv = [\"/opt/tools/other\"]\nlimit = 60\n"

// TestProjectGatesAtBasePlanCheckResolvesFromBase asserts the plan check resolves a gate the base's project file
// defines, though the checkout's working tree is on a branch without it or its project file is edited.
func TestProjectGatesAtBasePlanCheckResolvesFromBase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label string
		// change leaves the working tree without lint, by a branch or by an uncommitted edit.
		change func(t *testing.T, repo string)
	}{
		{"the branch removes the project file", func(t *testing.T, repo string) {
			t.Helper()
			scratchGit(t, repo, "switch", "-q", "-c", "without-lint")
			if err := os.Remove(filepath.Join(repo, ".orrery", "project.toml")); err != nil {
				t.Fatal(err)
			}
			commitScratch(t, repo, "")
		}},
		{"the branch removes the gate", func(t *testing.T, repo string) {
			t.Helper()
			scratchGit(t, repo, "switch", "-q", "-c", "without-lint")
			commitScratch(t, repo, otherProject)
		}},
		{"the edit drops the gate", func(t *testing.T, repo string) {
			t.Helper()
			writeScratchFile(t, filepath.Join(repo, ".orrery", "project.toml"), otherProject)
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			t.Parallel()
			epic, environ := scratchEpic(t)
			epic.Base = commitScratch(t, epic.Repository, projectLint)
			tc.change(t, epic.Repository)

			if err := NewResolver(environ, "", nil).Gate(context.Background(), epic, "lint"); err != nil {
				t.Fatalf("Gate(lint) = %v, want nil: the base's project file defines lint", err)
			}
		})
	}
}

// TestProjectGatesAtBasePlanCheckRefusesWorkingTreeOnlyGate asserts the plan check refuses a gate only the working
// tree's project file defines, since the base's project file does not define it.
func TestProjectGatesAtBasePlanCheckRefusesWorkingTreeOnlyGate(t *testing.T) {
	t.Parallel()
	epic, environ := scratchEpic(t)
	writeScratchFile(t, filepath.Join(epic.Repository, ".orrery", "project.toml"), projectLint)

	err := NewResolver(environ, "", nil).Gate(context.Background(), epic, "lint")
	if !errors.Is(err, gates.ErrUnknown) {
		t.Fatalf("Gate(lint) = %v, want an error wrapping gates.ErrUnknown: only the working tree defines lint", err)
	}
}

// TestProjectGatesAtBasePlanCheckContractGateWins asserts an epic gate takes the name over the base's project file:
// the base defines review as a command gate, and the epic's review is an agent gate, which the check refuses.
func TestProjectGatesAtBasePlanCheckContractGateWins(t *testing.T) {
	t.Parallel()
	review := store.EpicGate{Name: "review", Agent: "reviewer", Limit: 60, Must: []string{"the diff is correct"}}
	epic, environ := scratchEpic(t, review)
	epic.Base = commitScratch(t, epic.Repository, "[gates]\n[gates.review]\nargv = [\"/opt/tools/run\"]\nlimit = 60\n")

	err := NewResolver(environ, "", nil).Gate(context.Background(), epic, "review")
	const want = `gate "review" is an agent gate, not a command gate`
	if err == nil || err.Error() != want {
		t.Fatalf("Gate(review) = %v, want %q: the epic's gate wins over the base's", err, want)
	}
}
