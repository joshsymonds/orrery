package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// chainShapeTask returns an epic task numbered seq, with its status and the seqs it depends on.
func chainShapeTask(seq int64, status string, dependsOn ...int64) store.ChangeTask {
	return store.ChangeTask{
		Seq: seq, Turn: 1, Title: "task", Status: status, DependsOn: dependsOn,
	}
}

// chainShapeBranching returns syntheticEpic with a branching plan: T1 feeds T2 and T3, T2 feeds T4, and T4 feeds T9.
// T10 failed and T12 split, both on T9, and T11 and T13 depend on them, so the longest chain runs through neither.
func chainShapeBranching() store.ChangeRow {
	epic := syntheticEpic()
	epic.Tasks = []store.ChangeTask{
		chainShapeTask(1, taskDone),
		chainShapeTask(2, taskOpen, 1),
		chainShapeTask(3, taskOpen, 1),
		chainShapeTask(4, taskOpen, 2),
		chainShapeTask(9, taskOpen, 4),
		chainShapeTask(10, taskFailed, 9),
		chainShapeTask(11, taskOpen, 10),
		chainShapeTask(12, store.TaskSplit, 9),
		chainShapeTask(13, taskOpen, 12),
	}
	return epic
}

// chainShapeCounts returns syntheticEpic with five open tasks and a done one whose batch has not claimed it. T2 is
// building, T3 is held waiting for after_tasks though started, T4 waits on T2, which is not integrated, and T5 starts
// at once on T1, which is. T7 waits on T6, which is done but unclaimed, so it is not integrated either.
func chainShapeCounts() store.ChangeRow {
	epic := syntheticEpic()
	epic.Tasks = []store.ChangeTask{
		{Seq: 1, Turn: 1, Title: "task", Status: taskDone, Batch: "integrate-1"},
		{
			Seq:       2,
			Turn:      1,
			Title:     "task",
			Status:    taskOpen,
			DependsOn: []int64{1},
			Build:     store.TaskBuild{Stage: "implement"},
		},
		{
			Seq:    3,
			Turn:   1,
			Title:  "task",
			Status: taskOpen,
			Build:  store.TaskBuild{Stage: "red", Held: heldWaiting, After: "2"},
		},
		chainShapeTask(4, taskOpen, 2),
		chainShapeTask(5, taskOpen, 1),
		{Seq: 6, Turn: 1, Title: "task", Status: taskDone},
		chainShapeTask(7, taskOpen, 6),
	}
	return epic
}

// TestPlannerChainShapeLongestChain asserts that the Plan shape section of a branching plan names its longest depends_on
// chain: the path that runs through the branch of T2 and T4, not the longer chains through a failed or split task.
func TestPlannerChainShapeLongestChain(t *testing.T) {
	t.Parallel()
	prompt := promptOf(t, chainShapeBranching(), 2, syntheticTriggers())
	inOrder(t, prompt,
		"\n## Tasks\n",
		"\n## Plan shape\nLongest depends_on chain: 4 (T1 -> T2 -> T4 -> T9)\n",
		"\n## Unclaimed requirements\n",
	)
}

// TestPlannerChainShapeCounts asserts that the Plan shape section counts the open tasks building, the started ones not
// held waiting, against the open tasks waiting on after_tasks or on a depends_on entry not yet integrated.
func TestPlannerChainShapeCounts(t *testing.T) {
	t.Parallel()
	prompt := promptOf(t, chainShapeCounts(), 2, syntheticTriggers())
	inOrder(t, prompt,
		"\n## Plan shape\n",
		"Longest depends_on chain: 3 (T1 -> T2 -> T4)\n",
		"Building: 1; waiting: 3\n",
		"\n## Unclaimed requirements\n",
	)
}

// TestPlannerChainShapeNone asserts that the Plan shape section says None. when the epic has no tasks.
func TestPlannerChainShapeNone(t *testing.T) {
	t.Parallel()
	epic := syntheticEpic()
	epic.Tasks = nil
	prompt := promptOf(t, epic, 2, syntheticTriggers())
	if !strings.Contains(prompt, "\n## Plan shape\nNone.\n\n## Unclaimed requirements\n") {
		t.Fatalf("prompt does not say None. under Plan shape; prompt is:\n%s", prompt)
	}
}

// TestPlannerChainShapeRoleText asserts that the role text says what depends_on is for, that sharing a file is not a
// dependency, and that a long chain serializes the epic.
func TestPlannerChainShapeRoleText(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for name, want := range map[string]string{
		"depends_on_is_for_a_base":           "depends_on is for a base a task cannot compile or test without",
		"sharing_a_file_is_not_a_dependency": "sharing a file is not a dependency",
		"a_long_chain_serializes_the_change": "a long chain serializes the Change",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if !strings.Contains(role, want) {
				t.Errorf("role text lacks %q", want)
			}
		})
	}
}
