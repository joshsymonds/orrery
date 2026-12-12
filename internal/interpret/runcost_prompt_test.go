package interpret

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// The number of tasks costPromptFixture gives the test epic, each of which changes its own file in package p, and the
// size in bytes of the change of about 2 kB and of about 2 MB that the same-length test compares.
const (
	costPromptTasks = 10
	costPromptSmall = 2_000
	costPromptLarge = 2_000_000
)

// costPromptFile returns the file task n changes, which lies in package p.
func costPromptFile(n int) string {
	return fmt.Sprintf("p/task%d.txt", n)
}

// costPromptTitle returns the title of task n.
func costPromptTitle(n int) string {
	return fmt.Sprintf("Change p task %d", n)
}

// costPromptLines returns the lines of the change to task n's file, about size bytes long, where size is positive.
// Each line names the file and its number, so no line of one file is a line of another.
func costPromptLines(n, size int) []string {
	var lines []string
	for written := 0; written < size; {
		line := fmt.Sprintf("change %d of %s", len(lines)+1, costPromptFile(n))
		lines = append(lines, line)
		written += len(line) + 1
	}
	return lines
}

// costPromptFixture seeds the test epic as costReviewerSetup does, with a candidate that changes costPromptTasks files
// in package p, and with a task for each file, so the gate and TestSlow in package p both name every task. Each file's
// change is about size bytes long, in all. It returns the store, the epic as the store holds it, and the candidate.
func costPromptFixture(t *testing.T, size int) (*store.Store, store.ChangeRow, string) {
	t.Helper()
	s, path := openNodeStore(t)
	repo, base, _ := runCostRepo(t, "[run_cost]\ngate_floor = 5\n")
	tasks := make([]store.ChangeTask, 0, costPromptTasks)
	for n := 1; n <= costPromptTasks; n++ {
		nodeWrite(t, repo, costPromptFile(n), strings.Join(costPromptLines(n, size/costPromptTasks), "\n")+"\n")
		tasks = append(tasks, store.ChangeTask{
			Seq: int64(n), Title: costPromptTitle(n), Files: []string{costPromptFile(n)},
		})
	}
	nodeGit(t, repo, "add", "-A")
	nodeGit(t, repo, "commit", "-q", "-m", "candidate in p")
	candidate := nodeGit(t, repo, "rev-parse", "HEAD")
	runCostSetup(t, s, path, repo, base, candidate)
	runCostSeed(t, s, repo)
	epic := epicOf(t, s)
	epic.Intent = "Keep the test gate cheap as it grows."
	epic.Tasks = tasks
	return s, epic, candidate
}

// TestCostPromptHoldsNoDiff: the cost reviewer's prompt, built by costReviewerStart, lists each task that a slowdown
// names once by its number and title, then one line that points to each task's files and its diff command, names each
// slowdown's tasks by number, and holds no file list and no line of the change. A change of about 2 kB and one of
// about 2 MB give prompts of the same length.
func TestCostPromptHoldsNoDiff(t *testing.T) {
	t.Parallel()
	s, epic, candidate := costPromptFixture(t, costPromptSmall)
	prompt := costReviewerStartOf(t, s, epic, candidate).Prompt

	t.Run("each_task_once_then_the_pointer", func(t *testing.T) {
		t.Parallel()
		for n := 1; n <= costPromptTasks; n++ {
			entry := fmt.Sprintf("- task %d %q\n", n, costPromptTitle(n))
			if got := strings.Count(prompt, entry); got != 1 {
				t.Errorf("prompt holds the entry %q %d times, want once:\n%s", entry, got, prompt)
			}
			if strings.Contains(prompt, costPromptFile(n)) {
				t.Errorf("prompt lists task %d's file %s, want only the pointer:\n%s", n, costPromptFile(n), prompt)
			}
		}
		pointer := fmt.Sprintf("- task %d %q\n%s", costPromptTasks, costPromptTitle(costPromptTasks),
			costTasksPointer(epic.ID, epic.Base, candidate))
		if !strings.HasSuffix(prompt, pointer) {
			t.Errorf("prompt does not end with the last task and the pointer %q:\n%s", pointer, prompt)
		}
	})

	t.Run("blocks_name_tasks_by_number", func(t *testing.T) {
		t.Parallel()
		numbers := make([]string, 0, costPromptTasks)
		for n := 1; n <= costPromptTasks; n++ {
			numbers = append(numbers, fmt.Sprint(n))
		}
		want := "Tasks that touch it: " + strings.Join(numbers, ", ")
		var blocks int
		for _, line := range strings.Split(prompt, "\n") {
			if !strings.HasPrefix(line, "Tasks that touch it:") {
				continue
			}
			blocks++
			if line != want {
				t.Errorf("block line %q, want %q", line, want)
			}
		}
		if blocks != 2 {
			t.Errorf("prompt has %d blocks naming tasks, want 2, one for the gate and one for TestSlow:\n%s",
				blocks, prompt)
		}
	})

	t.Run("no_diff_line", func(t *testing.T) {
		t.Parallel()
		for _, marker := range []string{"+++ ", "--- a/", "@@ "} {
			if strings.Contains(prompt, marker) {
				t.Errorf("prompt holds the diff marker %q:\n%s", marker, prompt)
			}
		}
		for n := 1; n <= costPromptTasks; n++ {
			lines := costPromptLines(n, costPromptSmall/costPromptTasks)
			for _, line := range []string{lines[0], lines[len(lines)-1]} {
				if strings.Contains(prompt, line) {
					t.Errorf("prompt holds the added line %q of the change:\n%s", line, prompt)
				}
			}
		}
	})

	t.Run("same_length_2kB_and_2MB", func(t *testing.T) {
		t.Parallel()
		largeS, largeEpic, largeCandidate := costPromptFixture(t, costPromptLarge)
		large := costReviewerStartOf(t, largeS, largeEpic, largeCandidate).Prompt
		t.Logf("prompt of the 2 kB change: %d bytes", len(prompt))
		t.Logf("prompt of the 2 MB change: %d bytes", len(large))
		if len(prompt) != len(large) {
			t.Errorf("prompt of the 2 MB change is %d bytes, want %d as the 2 kB change's", len(large), len(prompt))
		}
	})
}
