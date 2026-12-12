package build

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// declaredFileItem is the bullet that record.go, which the implementer declared with its reason, takes in the prompts
// of a task's reviewers and verifier.
const declaredFileItem = "internal/enginehost/record.go: the gate reads the record it changes"

// declaredFileTask is briefTask with one file its implementer declared beyond its owned files.
func declaredFileTask() store.ChangeTask {
	task := briefTask()
	task.DeclaredFiles = []store.DeclaredFile{
		{Path: "internal/enginehost/record.go", Reason: "the gate reads the record it changes"},
	}
	return task
}

// TestDeclaredFilesBriefAndReviewerText: the brief names declared_files and no longer tells the implementer to stop and
// ask for a file beyond its list; the review and verifier prompts list each declared file with its reason under a
// heading of their own; and the orchestrator and planner role texts no longer say a file outside the list is granted by
// rule or stops the implementer.
func TestDeclaredFilesBriefAndReviewerText(t *testing.T) {
	t.Parallel()
	t.Run("the brief names declared_files and no longer says to stop for a file", func(t *testing.T) {
		t.Parallel()
		got := Brief(briefEpic(), briefTask(), briefGate(), store.EvidenceRun{}, nil, nil, "")
		if !strings.Contains(got, "declared_files") {
			t.Errorf("brief does not name declared_files:\n%s", got)
		}
		if !strings.Contains(got, "declare that file in declared_files with its reason") {
			t.Errorf("brief does not say the gate-needed file is declared in declared_files:\n%s", got)
		}
		for _, old := range []string{"stop and return", "needs_files", "Do not edit any other file"} {
			if strings.Contains(got, old) {
				t.Errorf("brief still says %q:\n%s", old, got)
			}
		}
	})
	t.Run("ReviewPrompt lists a declared file with its reason under its own heading", func(t *testing.T) {
		t.Parallel()
		got := ReviewPrompt(briefEpic(), declaredFileTask(), "floor", "base1", "rev1", store.StepCheck{}, nil)
		items, ok := bulletsUnder(got, reviewDeclaredFilesHeading)
		if !ok || !slices.Equal(items, []string{declaredFileItem}) {
			t.Errorf("review prompt lists %q under its declared files heading (present %t), want %q; prompt:\n%s",
				items, ok, declaredFileItem, got)
		}
	})
	t.Run("VerifierPrompt lists a declared file with its reason under its own heading", func(t *testing.T) {
		t.Parallel()
		got := VerifierPrompt(verifierEpic(), declaredFileTask(), "base1", "rev1", verifierFinding(), nil)
		items, ok := bulletsUnder(got, reviewDeclaredFilesHeading)
		if !ok || !slices.Equal(items, []string{declaredFileItem}) {
			t.Errorf("verifier prompt lists %q under its declared files heading (present %t), want %q; prompt:\n%s",
				items, ok, declaredFileItem, got)
		}
	})
	t.Run("the orchestrator role says a declared file is the task's own", func(t *testing.T) {
		t.Parallel()
		for _, want := range []string{
			"declared_files",
			"that file becomes the task's own",
			"did not declare it in declared_files",
		} {
			if !strings.Contains(OrchestratorRole, want) {
				t.Errorf("orchestrator role does not say %q", want)
			}
		}
		if strings.Contains(OrchestratorRole, "orreryd grants a needs_context return the files it names by rule") {
			t.Errorf("orchestrator role still grants a needs_context return's files by rule")
		}
	})
	t.Run("the planner role says the implementer declares a file its deliverable needs", func(t *testing.T) {
		t.Parallel()
		text, err := os.ReadFile(filepath.Join("..", "planner", "role.md"))
		if err != nil {
			t.Fatalf("read the planner role text: %v", err)
		}
		role := string(text)
		if !strings.Contains(role, "changes it and declares it") {
			t.Errorf("planner role does not say an implementer changes and declares a file beyond its list")
		}
		for _, old := range []string{"asks for it and is given it", "stops and asks for it"} {
			if strings.Contains(role, old) {
				t.Errorf("planner role still says %q", old)
			}
		}
	})
}
