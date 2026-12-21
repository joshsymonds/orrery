package planner

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// taskCostEpic returns syntheticEpic with tasks in place of its own.
func taskCostEpic(tasks ...store.ChangeTask) store.ChangeRow {
	epic := syntheticEpic()
	epic.Tasks = tasks
	return epic
}

// taskCostPrompt returns the prompt of a turn that claims triggers and holds held.
func taskCostPrompt(t *testing.T, epic store.ChangeRow, triggers []store.EpicTrigger, held Held) string {
	t.Helper()
	prompt, err := Prompt(epic, 2, triggers, nil, nil, held, store.ParkHistory{})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	return prompt
}

// taskCostTrigger returns the one trigger with id that a turn claimed.
func taskCostTrigger(id string) []store.EpicTrigger {
	return []store.EpicTrigger{{ID: id, Cause: "a cause of " + id, State: "claimed", Turn: 2}}
}

// TestPlannerTaskCostTwoImplementerStepsShowTheirSumAndFiles: a done task with two implementer steps shows, on the line
// after its head, the sum of the two steps' wall times in whole minutes and its file count. The steps are summed from
// the store's rows: a read-only step labeled with the task, an implementer step that has not ended and a step of
// another task count for nothing.
func TestPlannerTaskCostTwoImplementerStepsShowTheirSumAndFiles(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	const purpose = "Implement T1: finished task."
	rows := []store.StepRow{
		{ID: "step-a", Task: "T1", Purpose: purpose, Started: base, Ended: base.Add(9*time.Minute + 40*time.Second)},
		{
			ID: "step-b", Task: "T1", Purpose: purpose, Started: base.Add(time.Hour),
			Ended: base.Add(time.Hour + 4*time.Minute + 20*time.Second),
		},
		{
			ID: "step-r", Task: "T1", Purpose: "Review T1 as floor.", ReadOnly: true, Started: base,
			Ended: base.Add(20 * time.Minute),
		},
		{ID: "step-u", Task: "T1", Purpose: purpose, Started: base.Add(2 * time.Hour)},
		{ID: "step-o", Task: "T2", Purpose: "Implement T2: other task.", Started: base, Ended: base.Add(time.Hour)},
	}
	s := openRunnerStore(t)
	for _, row := range rows {
		add := store.StepAdd{
			ID:       row.ID,
			Epic:     runnerEpicID,
			Task:     row.Task,
			ReadOnly: row.ReadOnly,
			Role:     "implementer",
		}
		if err := s.ApplyEngine(t.Context(), []store.EngineOp{add}, row.Started); err != nil {
			t.Fatal(err)
		}
		if !row.Ended.IsZero() {
			end := store.StepEnd{ID: row.ID, End: "done"}
			if err := s.ApplyEngine(t.Context(), []store.EngineOp{end}, row.Ended); err != nil {
				t.Fatal(err)
			}
		}
	}
	row := store.ChangeRow{ID: runnerEpicID, Tasks: []store.ChangeTask{{Seq: 1}}}
	progress, err := s.DeliveryProgress(t.Context(), row, base.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	times := progress.ImplementTimes
	if times[1] != 14*time.Minute {
		t.Fatalf("T1's implementer time is %v, want the two steps' 14m0s", times[1])
	}
	if _, ok := times[2]; ok {
		t.Fatalf("implementer times %v have an entry for T2, which has no task in the epic", times)
	}
	done := store.ChangeTask{
		Seq: 1, Turn: 1, Title: "finished task", Deliverable: "the finished deliverable", Status: taskDone,
		Files: []string{"internal/a/one.go", "internal/a/two.go", "internal/a/three.go"}, Requirements: []string{"R1"},
		Gate: "check",
	}
	prompt := taskCostPrompt(t, taskCostEpic(done), syntheticTriggers(), Held{Progress: progress})
	want := "- T1 [done] finished task\n  implementer 14 min, 3 files\n"
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt lacks the done task's cost line after its head: %q", want)
	}
}

// TestPlannerTaskCostMinutesAreRoundedToTheNearestWhole: 9 minutes 40 seconds shows as 10 minutes, not 9.
func TestPlannerTaskCostMinutesAreRoundedToTheNearestWhole(t *testing.T) {
	t.Parallel()
	done := store.ChangeTask{
		Seq: 1, Turn: 1, Title: "finished task", Deliverable: "the finished deliverable", Status: taskDone,
		Files: []string{"internal/a/one.go"}, Requirements: []string{"R1"}, Gate: "check",
	}
	held := Held{
		Progress: store.DeliveryProgress{ImplementTimes: map[int64]time.Duration{1: 9*time.Minute + 40*time.Second}},
	}
	prompt := taskCostPrompt(t, taskCostEpic(done), syntheticTriggers(), held)
	want := "- T1 [done] finished task\n  implementer 10 min, 1 files\n"
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt lacks the rounded cost line %q", want)
	}
}

// TestPlannerTaskCostZeroMinutesForDoneTaskWithNoImplementer: a done task with no implementer step shows 0 min.
func TestPlannerTaskCostZeroMinutesForDoneTaskWithNoImplementer(t *testing.T) {
	t.Parallel()
	done := store.ChangeTask{
		Seq: 2, Turn: 1, Title: "untouched task", Deliverable: "the deliverable", Status: taskDone,
		Files: []string{"internal/a/one.go", "internal/a/two.go"}, Requirements: []string{"R2"}, Gate: "check",
	}
	prompt := taskCostPrompt(t, taskCostEpic(done), syntheticTriggers(), Held{})
	want := "- T2 [done] untouched task\n  implementer 0 min, 2 files\n"
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt lacks the zero cost line %q", want)
	}
}

// TestPlannerTaskCostNoLineForOpenTask: an open task shows no cost line, even when the epic holds an implementer time
// for it: its head is followed by its files.
func TestPlannerTaskCostNoLineForOpenTask(t *testing.T) {
	t.Parallel()
	open := store.ChangeTask{
		Seq: 3, Turn: 1, Title: "open task", Deliverable: "the deliverable", Status: taskOpen,
		Files: []string{"internal/c/open.go"}, Requirements: []string{"R3"}, Gate: "check",
	}
	held := Held{Progress: store.DeliveryProgress{ImplementTimes: map[int64]time.Duration{3: 5 * time.Minute}}}
	prompt := taskCostPrompt(t, taskCostEpic(open), syntheticTriggers(), held)
	if !strings.Contains(prompt, "- T3 [open] open task\n  files: internal/c/open.go\n") {
		t.Fatalf("prompt does not show the open task's files directly after its head")
	}
	if strings.Contains(prompt, "implementer 5 min") {
		t.Fatalf("prompt shows a cost line for the open task")
	}
}

// TestPlannerTaskCostFullViewOfTriggeredDoneTaskShowsTheLine: a done task a trigger names renders in full, and its
// cost line follows its head there too.
func TestPlannerTaskCostFullViewOfTriggeredDoneTaskShowsTheLine(t *testing.T) {
	t.Parallel()
	done := store.ChangeTask{
		Seq: 1, Turn: 1, Title: "finished task", Deliverable: "the finished deliverable", Status: taskDone,
		Files: []string{"internal/a/one.go"}, Requirements: []string{"R1"}, Gate: "check",
	}
	held := Held{Progress: store.DeliveryProgress{ImplementTimes: map[int64]time.Duration{1: 5 * time.Minute}}}
	prompt := taskCostPrompt(t, taskCostEpic(done), taskCostTrigger("T1-gap"), held)
	want := "- T1 [done] finished task\n  implementer 5 min, 1 files\n  "
	if !strings.Contains(prompt, want) {
		t.Fatalf("prompt lacks the full view's cost line after the head of the named done task: %q", want)
	}
}

// TestPlannerTaskCostRoleGuidance: the role text sizes tasks by the owner's dated words on parallel fan-out, with the
// cost of another dependency on the critical path. Each slice owns the outcome and the tests and docs it changes.
func TestPlannerTaskCostRoleGuidance(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	t.Run("sized by the owner's words and the critical path", func(t *testing.T) {
		t.Parallel()
		for _, want := range []string{
			"The owner said on 2026-12-11: \"Creating epics in parallel with interfaces and structures first, and " +
				"then everything fanning out afterwards.\" Size each task by that.",
			"Each dependency can put another build, gate, review and integration on the critical path.",
			"Use current evidence for cost and timing.",
		} {
			if !strings.Contains(role, want) {
				t.Errorf("role text lacks %q", want)
			}
		}
		if strings.Contains(brief, "$3.50") || strings.Contains(brief, "about 17 minutes") {
			t.Error("old pipeline measurements are not estimates for a new Change")
		}
		if strings.Contains(role, "9 files or fewer") || strings.Contains(role, "keep tasks small") {
			t.Errorf("role text still holds the file-count rule")
		}
	})
	t.Run("plan by outcome including tests and docs", func(t *testing.T) {
		t.Parallel()
		for _, want := range []string{
			"Plan full outcomes", "coherent, independently verifiable slices", "any number of Requirements",
			"no size target or limit", "shared interfaces and structures first", "in parallel",
			"Keep related tests and documentation in the same task", "name each changed test and what it asserts after",
		} {
			assertRoleHasSentence(t, want)
		}
		for _, old := range []string{
			"Restating existing tests that a change moves is its own task", "keep the task small",
		} {
			if strings.Contains(role, old) {
				t.Errorf("role text still says %q", old)
			}
		}
	})
}
