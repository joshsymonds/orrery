package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// failedTaskEpic is syntheticEpic with a second task, T2, that failed with failure and named needsFiles as needed
// beyond its owned list. T1 stays open.
func failedTaskEpic(failure string, needsFiles []string) store.ChangeRow {
	epic := syntheticEpic()
	epic.Tasks = append(epic.Tasks, store.ChangeTask{
		Seq: 2, Turn: 1, Title: "a failed task", Deliverable: "a failed deliverable",
		Files: []string{"internal/planner/prompt.go"}, Requirements: []string{"R1"}, Gate: "check",
		Evidence: evidence.Item{
			Capture: []string{"scripts/check"}, Limit: 60, Conclusion: "the failed task is done", Judge: "a judge",
		},
		Status: "failed", Build: store.TaskBuild{Failure: failure}, NeedsFiles: needsFiles,
	})
	return epic
}

func TestFailedTaskContextShowsTheFailureReasonUnderItsLine(t *testing.T) {
	t.Parallel()
	failure := "checks_failed: owned: changed paths outside owned: internal/other/x.go, internal/other/y.go"
	epic := failedTaskEpic(failure, nil)
	triggers := append(syntheticTriggers(), store.EpicTrigger{
		ID: "T2-failed", Cause: "task T2 failed: " + failure, State: "claimed", Turn: 2,
	})
	prompt := promptOf(t, epic, 2, triggers)
	inOrder(t, prompt,
		"- T2 [failed] a failed task\n",
		"  evidence: ",
		"\n  failure: "+failure+"\n",
		"  files the next task may need: None.\n",
	)
}

// The first planner turn of an assigned Change is a recovery. It reads the failure and the whole of each note, with no
// earlier turn made up for the assignment.
func TestFirstTurnAfterAnAssignmentReadsItsFailureAndNotes(t *testing.T) {
	t.Parallel()
	const failure, note = "red: the test passed on the base", "T1 stopped. Its host kept the worktree."
	epic := failedTaskEpic(failure, nil)
	epic.Tasks = epic.Tasks[1:]
	epic.Tasks[0].Seq, epic.Tasks[0].Turn = 1, 0
	epic.Turns = []store.EpicTurn{{Seq: 1, State: "running"}}
	epic.Questions = nil
	epic.Decisions = []store.EpicDecision{
		{Seq: 1, ID: "T1-stop", Text: note, Maker: store.Maker{By: store.MakerOrreryd}},
	}
	inOrder(t, promptOf(t, epic, 1, claimedOf("T1-failed")),
		"\n## New notes\n- T1-stop (by orreryd): "+note+"\n",
		"- T1 [failed] a failed task\n",
		"\n  failure: "+failure+"\n",
		"\n## Failed turns\nNone.\n",
	)
}

func TestFailedTaskContextOpenTaskShowsNeitherFailureNorNeededFiles(t *testing.T) {
	t.Parallel()
	epic := syntheticEpic()
	// T1 is open on its second attempt: the failure of its first attempt and a path its implementer named are stored,
	// but a task that has not failed shows neither.
	epic.Tasks[0].Build.Failure = "checks_failed: gate: lint failed"
	epic.Tasks[0].NeedsFiles = []string{"internal/other/a.go"}
	prompt := promptOf(t, epic, 2, syntheticTriggers())
	if strings.Contains(prompt, "  failure: ") {
		t.Errorf("open task shows a failure line:\n%s", prompt)
	}
	if strings.Contains(prompt, "files the next task may need") {
		t.Errorf("open task shows its needed files:\n%s", prompt)
	}
}

func TestNeedsFilesPromptListsThePathsUnderTheFailedTask(t *testing.T) {
	t.Parallel()
	epic := failedTaskEpic("returned needs_context: the spec names another file",
		[]string{"internal/other/a.go", "internal/other/b.go"})
	prompt := promptOf(t, epic, 2, syntheticTriggers())
	inOrder(t, prompt,
		"- T2 [failed] a failed task\n",
		"\n  failure: returned needs_context: the spec names another file\n",
		"  files the next task may need: internal/other/a.go, internal/other/b.go\n",
	)
}
