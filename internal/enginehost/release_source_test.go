package enginehost

import (
	"reflect"
	"slices"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// storedReleaseSources returns the source of each release step of the epic epicServiceID as the store holds it, in
// order.
func storedReleaseSources(t *testing.T, st *store.Store) []string {
	t.Helper()
	row, err := st.Epic(t.Context(), epicServiceID)
	if err != nil {
		t.Fatalf("store Epic %s: %v", epicServiceID, err)
	}
	sources := make([]string, 0, len(row.ReleaseSteps))
	for _, step := range row.ReleaseSteps {
		sources = append(sources, step.Source)
	}
	return sources
}

// TestReleaseKindsGenericSourceRecorded: the steps CreateEpic takes from the project file are stored with the project
// source, and the steps a contract names itself are stored with the contract source, even when the project file also
// holds a release.
func TestReleaseKindsGenericSourceRecorded(t *testing.T) {
	t.Parallel()
	t.Run("project file", func(t *testing.T) {
		t.Parallel()
		st := epicTestStore(t)
		client := newEpicsClient(t, startEpicServer(t, st))
		repo := stepGitTestRepo(t)
		stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": releaseProjectFile})

		createEpicOK(t, st, client, noReleaseEpicCreate(repo))

		want := []string{store.ReleaseSourceProject, store.ReleaseSourceProject}
		if got := storedReleaseSources(t, st); !slices.Equal(got, want) {
			t.Fatalf("stored release sources = %q, want %q", got, want)
		}
	})
	t.Run("contract", func(t *testing.T) {
		t.Parallel()
		st := epicTestStore(t)
		client := newEpicsClient(t, startEpicServer(t, st))
		repo := stepGitTestRepo(t)
		stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": releaseProjectFile})
		req := fullEpicRequest(repo, epicServiceID)
		req.Contract.ReleaseSteps = []*v1.EpicReleaseStep{
			{Step: "Synthetic own step.", Target: "Synthetic own target.", Undo: "Synthetic own undo."},
		}
		req.Contract.ReleaseThen = "Synthetic own then."

		createEpicOK(t, st, client, req)

		want := []string{store.ReleaseSourceContract}
		if got := storedReleaseSources(t, st); !slices.Equal(got, want) {
			t.Fatalf("stored release sources = %q, want %q", got, want)
		}
	})
}

// TestReleaseKindsGenericProjectStepsAtCommit: ProjectReleaseSteps reads the project file at the commit, so a change in
// the working tree does not change what it returns, and a commit with no release returns found false.
func TestReleaseKindsGenericProjectStepsAtCommit(t *testing.T) {
	t.Parallel()
	t.Run("the commit's release", func(t *testing.T) {
		t.Parallel()
		repo := stepGitTestRepo(t)
		stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": releaseProjectFile})
		stepGitTestWrite(t, repo, ".orrery/project.toml", "[release]\n"+
			"then = \"Synthetic working tree line.\"\n\n"+
			"[[release.steps]]\n"+
			"step = \"Synthetic working tree step.\"\n"+
			"target = \"Synthetic working tree target.\"\n"+
			"undo = \"Synthetic working tree undo.\"\n")

		steps, then, found, err := ProjectReleaseSteps(t.Context(), hostexec.NewLocal(), repo, "HEAD")
		if err != nil {
			t.Fatalf("ProjectReleaseSteps: %v", err)
		}
		if !found {
			t.Fatal("found = false, want the release at the commit")
		}
		want := []store.EpicReleaseStep{
			{
				Step: "Synthetic project step one.", Target: "Synthetic target one.", Undo: "Synthetic undo one.",
				Source: store.ReleaseSourceProject,
			},
			{
				Step: "Synthetic project step two.", Target: "Synthetic target two.", Undo: "Synthetic undo two.",
				Source: store.ReleaseSourceProject,
			},
		}
		if !reflect.DeepEqual(steps, want) || then != "Synthetic project release line." {
			t.Fatalf(
				"ProjectReleaseSteps = %+v, %q, want %+v, %q",
				steps,
				then,
				want,
				"Synthetic project release line.",
			)
		}
	})
	t.Run("no release at the commit", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			files map[string]string
		}{
			{name: "no project file"},
			{
				name: "no release table",
				files: map[string]string{
					".orrery/project.toml": "[gates.project_check]\nargv = [\"scripts/check\"]\nlimit = 60\n",
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo := stepGitTestRepo(t)
				if tc.files != nil {
					stepGitTestCommit(t, repo, tc.files)
				}

				steps, then, found, err := ProjectReleaseSteps(t.Context(), hostexec.NewLocal(), repo, "HEAD")
				if err != nil {
					t.Fatalf("ProjectReleaseSteps: %v", err)
				}
				if found || steps != nil || then != "" {
					t.Fatalf("ProjectReleaseSteps = %+v, %q, %v; want none and found false", steps, then, found)
				}
			})
		}
	})
}

// TestReleaseKindsGenericProjectStepsAtCommitRefusesRemovedKind: a project file at the commit that names a removed
// kind is refused by ProjectReleaseSteps at that step's kind, with the line that names the kind.
func TestReleaseKindsGenericProjectStepsAtCommitRefusesRemovedKind(t *testing.T) {
	t.Parallel()
	for _, kind := range removedReleaseKinds() {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			repo := stepGitTestRepo(t)
			stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": "[release]\n" +
				"[[release.steps]]\n" +
				"step = \"Synthetic.\"\n" +
				"target = \"Synthetic target.\"\n" +
				"undo = \"Synthetic undo.\"\n" +
				"kind = \"" + kind + "\"\n"})

			_, _, _, err := ProjectReleaseSteps(t.Context(), hostexec.NewLocal(), repo, "HEAD")
			want := "release.steps[0].kind: " + removedKindLine(kind)
			if err == nil || err.Error() != want {
				t.Fatalf("ProjectReleaseSteps error = %v, want %q", err, want)
			}
		})
	}
}
