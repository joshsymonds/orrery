package enginehost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func TestBlueprintIngestion(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	if err := os.Symlink("README", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	stepGitTestRun(t, repo, "add", "link")
	const path = "demo/first frame.svg"
	pin := stepGitTestCommit(t, repo, map[string]string{path: "original\n"})
	tree := stepGitTestRun(t, repo, "rev-parse", pin+"^{tree}")
	stepGitTestRun(t, repo, "rm", path)
	stepGitTestRun(t, repo, "commit", "-qm", "remove demonstration")
	stepGitTestWrite(t, repo, "uncommitted", "never pinned")
	contract := epicTestRequest(repo).Contract
	scenario := &v1.BlueprintScenario{Id: "pause", Stimulus: "Pause", Expected: "Freeze", Requirements: []string{"R1"}}
	ref := &v1.EvidenceSource{Commit: pin, Path: path}
	contract.Blueprints = []*v1.DesignBlueprint{{
		Id: "stage", Revision: 1, Title: "On stage",
		References: []*v1.EvidenceSource{ref}, Scenarios: []*v1.BlueprintScenario{scenario},
	}}
	check := func() error {
		return checkContractBody(t.Context(), hostexec.NewLocal(), contract, epicTestGetenv)
	}
	if err := check(); err != nil {
		t.Fatalf("pin missing at HEAD but present at original commit: %v", err)
	}
	for _, tc := range []struct{ commit, path string }{
		{pin, "uncommitted"}, {pin, "demo"}, {pin, "link"}, {pin, "demo/*"},
		{tree, path}, {strings.Repeat("a", 40), path}, {"HEAD", "README"},
	} {
		ref.Commit, ref.Path = tc.commit, tc.path
		var field *epicFieldError
		if err := check(); !errors.As(err, &field) || !strings.HasPrefix(field.field, "blueprints[0].references[0]") {
			t.Errorf("expected reference refusal for %s:%s, got %v", tc.commit, tc.path, err)
		}
	}
	ref.Commit, ref.Path = pin, path
	scenario.Requirements = nil
	if err := check(); err == nil || !strings.Contains(err.Error(), "scenarios[0].requirements") {
		t.Errorf("missing mapping: %v", err)
	}
}
