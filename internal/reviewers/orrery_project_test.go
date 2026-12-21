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
	if rev.Model != "claude-sonnet-5-6[1m]" || !slices.Equal(rev.Tools, []string{"Read", "Bash"}) {
		t.Errorf("test_parsimony model = %q tools = %v, want Sonnet 5.6 with Read and Bash", rev.Model, rev.Tools)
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
	if !strings.Contains(rev.Prompt, "#1") {
		t.Error("test_parsimony prompt omits positional citations")
	}
	if strings.Contains(rev.Prompt, ", over") {
		t.Errorf("test_parsimony prompt says \", over\"; the Gate output section marks no package over")
	}
}

// TestReviewersHaveNoRepository_OrreryProjectTestParsimonyMustNotsHoldTheFormerDefaults: orrery's test_parsimony keeps
// exactly the seven must_nots that were its default before the defaults named no repository.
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
	if !slices.Equal(rev.MustNot, former) {
		t.Errorf("test_parsimony must_nots = %q, want the seven former defaults %q", rev.MustNot, former)
	}
}

// roleSection returns the text of the role file's section under heading, up to the next level-two heading.
func roleSection(t *testing.T, role, heading string) string {
	t.Helper()
	_, rest, found := strings.Cut(role, "\n## "+heading+"\n")
	if !found {
		t.Fatalf("the role file has no %s section", heading)
	}
	section, _, _ := strings.Cut(rest, "\n## ")
	return section
}

// TestRunCostReviewerOrreryProjectHasNoCostMustNot: the engine's run_cost reviewer judges the wall-clock slowdown a
// change makes, so orrery's test_parsimony judges no test CPU cost. None of its must_nots names test CPU cost, the
// test-budget lines or a slow test; its role file's Findings section keeps no clause on test CPU cost; and its Upkeep
// section still reads the test-budget lines.
func TestRunCostReviewerOrreryProjectHasNoCostMustNot(t *testing.T) {
	t.Parallel()
	rev := orreryTestParsimony(t)
	for _, must := range rev.MustNot {
		lower := strings.ToLower(must)
		for _, word := range []string{"cpu", "test-budget", "slow"} {
			if strings.Contains(lower, word) {
				t.Errorf("test_parsimony must_not %q names %q; test CPU cost is the run_cost reviewer's", must, word)
			}
		}
	}
	findings := roleSection(t, rev.Prompt, "Findings")
	for _, word := range []string{"CPU", "slow"} {
		if strings.Contains(findings, word) {
			t.Errorf("test_parsimony Findings section names %q; test CPU cost is the run_cost reviewer's", word)
		}
	}
	upkeep := roleSection(t, rev.Prompt, "Upkeep")
	for _, line := range []string{"test-budget: cost <package> <seconds>", "test-budget: <package> <n> cpu-s > <budget>"} {
		if !strings.Contains(upkeep, line) {
			t.Errorf("test_parsimony Upkeep section does not read the %q lines", line)
		}
	}
}
