package suite

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

func TestFindingProjectRequiresVerifiedCLIReview(t *testing.T) {
	t.Parallel()
	const path = ".orrery/project.toml"
	d := findingDelivery()
	entries, err := reviewers.ParseProject(path, []byte(d.files[path]))
	if err != nil {
		t.Fatal(err)
	}
	roster, err := reviewers.Merge(entries)
	if err != nil {
		t.Fatal(err)
	}
	task := reviewers.ForStage(roster, reviewers.StageTask)
	if len(task) != 1 || task[0].AgentName() != findingCLIRole || !task[0].Verify {
		t.Fatalf("want one independently verified CLI reviewer, got %+v", task)
	}
	prompt := gates.Prompt(task[0].Gate(), "Task T1")
	if !strings.Contains(prompt, "\n1. must: "+findingAssertion+"\n") {
		t.Fatalf("the reviewer was not asked to check CLI output: %s", prompt)
	}
}

func TestFindingReleaseNeedsCorrectedReceipts(t *testing.T) {
	t.Parallel()
	brief := ordinaryWriterBrief{base: findingBaseRev, receipt: "0123456789abcdef0123456789abcdef"}
	const green = "123456789abcdef0123456789abcdef0"
	redLine := "red receipt " + brief.receipt + " at " + brief.base + ": exit 1, ran earlier\n"
	greenLine := "green receipt " + green + " at " + findingFixedRev + ": exit 0, ran later\n"
	check := func(evidence string) bool {
		return findingReceipts(evidence, brief, findingFixedRev)
	}
	if !check(redLine + greenLine) {
		t.Fatal("rejected the original baseline and corrected candidate")
	}
	for name, evidence := range map[string]string{
		"another baseline":   strings.Replace(redLine, brief.receipt, green, 1) + greenLine,
		"another base":       strings.Replace(redLine, brief.base, findingSeededRev, 1) + greenLine,
		"red passed":         strings.Replace(redLine, "exit 1", "exit 0", 1) + greenLine,
		"missing correction": redLine,
		"stale green":        redLine + strings.Replace(greenLine, findingFixedRev, findingSeededRev, 1),
		"both greens":        redLine + strings.Replace(greenLine, findingFixedRev, findingSeededRev, 1) + greenLine,
		"correction failed":  redLine + strings.Replace(greenLine, "exit 0", "exit 1", 1),
	} {
		if check(evidence) {
			t.Errorf("accepted %s", name)
		}
	}
}
