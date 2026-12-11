package build

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/largeepictest"
)

// TestDecisionsSummaryOrchestrator: the orchestrator of T1 on an epic of 300 decisions and 40 turns is given the
// owner's and the conversation's decisions, every answer and every decision about T1 whole, the records of other tasks
// and orreryd's other records cut to their first sentence, the latest deciding turn whole and older turns cut, and
// the read commands once.
func TestDecisionsSummaryOrchestrator(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	epic := f.epic()
	large := largeepictest.Epic(epic.ID)
	epic.Decisions, epic.Questions, epic.Turns = large.Decisions, large.Questions, large.Turns
	task := f.task()
	if label := taskLabel(task.Seq); label != "T1" {
		t.Fatalf("fixture task is %s, want T1", label)
	}
	prompt, err := f.runner.orchestratorPrompt(context.Background(), hostexec.NewLocal(), epic, View{Task: task}, nil)
	if err != nil {
		t.Fatalf("orchestratorPrompt: %v", err)
	}
	largeepictest.CheckDecisions(t, prompt, largeepictest.Summary{ID: epic.ID, Task: "T1", Turns: true})
}
