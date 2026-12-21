package planner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
)

func TestRoleEvidenceExampleDecodesAsTask(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	_, tail, found := strings.Cut(role, "Example before encoding: `")
	if !found {
		t.Fatal("role lacks the evidence string example")
	}
	example, _, _ := strings.Cut(tail, "`")
	raw, err := json.Marshal(map[string]string{"evidence": example})
	if err != nil {
		t.Fatal(err)
	}
	var task Task
	if err := json.Unmarshal(raw, &task); err != nil {
		t.Fatalf("decode example: %v", err)
	}
	if problems := evidence.CheckTask(task.Evidence); len(problems) > 0 {
		t.Errorf("role example fails task evidence validation: %v", problems)
	}
	if task.EvidenceError != "" || task.Writer != "<profile>" || task.WriterReason != "<why>" ||
		task.Evidence.Limit != 60 || task.Evidence.Judge != "<judge>" || len(task.AdditionalEvidence) != 0 {
		t.Fatalf("planner evidence example decoded incorrectly: %+v", task)
	}
}

func TestRoleWriterAndEvidenceForOutcomesAndSplits(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, want := range []string{
		"For every task, including each split descendant, choose writer from Writer profiles",
		"writer_reason says why that profile fits this task",
		`{"writer":"<profile>","writer_reason":"<why>","primary":{"kind":"capture","capture":["./check"],` +
			`"limit":60,"conclusion":"check prints saved once","judge":"<judge>"},"additional_evidence":[]}`,
		"capture[0] must be an executable path containing /",
		"Prefer a repository launcher", "where the capture runs",
		"additional_evidence is an array of further evidence items, [] for none",
		"In a split, writer and writer_reason are fields of each descendant",
		"evidence is the primary item object and additional_evidence is an array of objects",
		"Closure evidence stands alone",
		"Read the exact Requirement and its evidence with change_get",
		"sources", "afterRelease", "numeric limit",
	} {
		assertRoleHasSentence(t, want)
	}
	if strings.Contains(role, "Each Requirement in the contract shows its evidence item in this form") {
		t.Error("the planner still expects captures in the contract summary")
	}
}

// TestRoleEvidenceWrittenAsString asserts that the prompt tells the planner a task's evidence is one object written as a
// JSON string, as args is, and no longer says it is an object with its fields.
func TestRoleEvidenceWrittenAsString(t *testing.T) {
	t.Parallel()
	prompt := promptOf(t, syntheticEpic(), 2, syntheticTriggers())
	const want = "A task's evidence is one object, written as a JSON string as args is,"
	const old = "A task's evidence is one object with kind"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt does not say a task's evidence is written as a JSON string, as args is: want %q", want)
	}
	if strings.Contains(prompt, old) {
		t.Errorf("prompt still says a task's evidence is one object with kind: %q", old)
	}
}

func TestPlannerSeparatesBaselineFromRequiredWitness(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"advisory reproduction", "refactor, rename or removal", "task-witness", "each required test and subtest must fail on the base",
		"earlier command", "passing controls", "test overlay",
	} {
		assertRoleHasSentence(t, want)
	}
}
