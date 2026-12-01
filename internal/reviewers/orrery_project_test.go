package reviewers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// orreryRoot is the root of this repository. The package's directory is two levels below it, and the root holds the
// project file that declares orrery's own reviewers.
func orreryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the repository root: %v", err)
	}
	return root
}

// orreryMerged merges the default reviewers with the project file at the repository's root, read on a local host.
func orreryMerged(t *testing.T) []Reviewer {
	t.Helper()
	root := orreryRoot(t)
	project, err := Project(context.Background(), hostexec.NewLocal(), root, noMachineFile(t))
	if err != nil {
		t.Fatalf("Project(%s): %v", root, err)
	}
	merged, err := Merge(Defaults(), project)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	return merged
}

// orreryTestParsimonyName is the name of orrery's own reviewer that judges the tests a change adds.
const orreryTestParsimonyName = "test_parsimony"

// orreryTestParsimony returns the merged test_parsimony reviewer.
func orreryTestParsimony(t *testing.T) Reviewer {
	t.Helper()
	for _, rev := range orreryMerged(t) {
		if rev.Name == orreryTestParsimonyName {
			return rev
		}
	}
	t.Fatalf("the merged reviewers name no %s reviewer", orreryTestParsimonyName)
	return Reviewer{}
}

func TestReviewersHaveNoRepository_OrreryProjectTestParsimonyIsEpicGateOutputReviewer(t *testing.T) {
	t.Parallel()
	rev := orreryTestParsimony(t)
	if !rev.Enabled {
		t.Errorf("test_parsimony is disabled")
	}
	if !slices.Equal(rev.Stage, []string{StageEpic}) {
		t.Errorf("test_parsimony stage = %v, want [epic]", rev.Stage)
	}
	if !rev.GateOutput {
		t.Errorf("test_parsimony gate_output = false, want true")
	}
	if rev.Model != "sonnet" || !slices.Equal(rev.Tools, []string{"Read", "Bash"}) {
		t.Errorf("test_parsimony model = %q tools = %v, want sonnet with Read and Bash", rev.Model, rev.Tools)
	}
}

func TestReviewersHaveNoRepository_OrreryProjectTestParsimonyPromptIsItsRoleFile(t *testing.T) {
	t.Parallel()
	role, err := os.ReadFile(filepath.Join(orreryRoot(t), ".orrery", "reviewers", "test_parsimony.md"))
	if err != nil {
		t.Fatalf("read the role file: %v", err)
	}
	rev := orreryTestParsimony(t)
	if rev.Prompt != string(role) {
		t.Errorf("test_parsimony prompt is not the text of .orrery/reviewers/test_parsimony.md")
	}
	if !strings.Contains(rev.Prompt, "scripts/check-changed.sh") {
		t.Errorf("test_parsimony prompt does not name scripts/check-changed.sh")
	}
	if strings.Contains(rev.Prompt, ", over") {
		t.Errorf("test_parsimony prompt says \", over\"; the Gate output section marks no package over")
	}
}

// TestReviewersHaveNoRepository_OrreryProjectTestParsimonyMustNotsHoldTheFormerDefaults: orrery's test_parsimony keeps
// the seven must_nots that were its default before the defaults named no repository, then its eighth, which reads the
// gate output in place of the marked-over mark.
func TestReviewersHaveNoRepository_OrreryProjectTestParsimonyMustNotsHoldTheFormerDefaults(t *testing.T) {
	t.Parallel()
	former := []string{
		"The change adds a test that uses a real wait or a real clock.",
		"The change adds a test that starts its own real resource where a shared one exists.",
		"The change adds a test in a package that unrelated changes will select.",
		"The change adds a redundant or tautological test.",
		"The change adds an unjustified golden suite.",
		"The change adds a test that asserts wall-clock timing.",
		"The change adds a test that checks model output deterministically.",
	}
	rev := orreryTestParsimony(t)
	if len(rev.MustNot) != 8 {
		t.Fatalf("test_parsimony has %d must_nots, want 8", len(rev.MustNot))
	}
	if !slices.Equal(rev.MustNot[:7], former) {
		t.Errorf("test_parsimony must_nots 1 to 7 = %q, want %q", rev.MustNot[:7], former)
	}
	if strings.Contains(rev.MustNot[7], "marked over") {
		t.Errorf("test_parsimony must_not 8 %q still carries a marked-over mark", rev.MustNot[7])
	}
}
