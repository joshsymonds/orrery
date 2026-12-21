package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/planner/guide"
	"github.com/joshsymonds/orrery/internal/store"
)

// The wording tests cover both the shared brief and the detailed guidance.
// Construct that full role in tests only, using only references the planner
// actually receives. Prompt tests check the brief and live sections separately.
var role = fullPlannerRole()

func fullPlannerRole() string {
	parts := []string{brief}
	for _, word := range strings.Fields(brief) {
		if text, ok := guide.Read(word); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func TestPlannerDecisionBrief(t *testing.T) {
	t.Parallel()
	var prefix string
	for i, id := range []string{"created", "answer:Q1", "park:3", "release:1", "ledger:1"} {
		turn := int64(i + 1)
		epic := promptSizeEpic()
		text, err := Prompt(
			epic,
			turn,
			[]store.EpicTrigger{{ID: id, Turn: turn}},
			nil,
			nil,
			Held{},
			store.ParkHistory{},
		)
		if err != nil {
			t.Fatal(err)
		}
		instructions, _, ok := strings.Cut(text, "\n## Reading the Change\n")
		if !ok {
			t.Fatal("missing handoff to live context")
		}
		if i == 0 {
			prefix = instructions
		} else if instructions != prefix {
			t.Errorf("%s: shared planning instructions changed", id)
		}
		for _, need := range []string{"you write nothing", "complete when every Requirement needing a task is claimed",
			"Never call plan_decide as planner", "Only the owner can drop scope", "test_changes", "writer_reason",
			"additional_evidence", "Keep verifier-only fields", "retry_task", "change_get", "planner/actions",
			"planner/files", "planner/planning", "planner/amend",
			"planner/owner", "planner/wait", "planner/release", "planner/repair", "planner/review", "planner/parks"} {
			if !strings.Contains(instructions, need) {
				t.Errorf("%s lacks %q", id, need)
			}
		}
		for _, detail := range []string{
			"retry_node names a node by its id", "Only on older work without a Plan",
			"A release trigger is one whose id", "A ledger trigger is one whose id",
		} {
			if strings.Contains(prefix, detail) {
				t.Errorf("unrelated manual passage carried on every turn: %q", detail)
			}
		}
		t.Logf("%s instructions %d, full input %d", id, len(instructions), len(text))
	}
}
