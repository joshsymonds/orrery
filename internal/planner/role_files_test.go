package planner

import (
	"strings"
	"testing"
)

// roleTestFilesSentence is the sentence role.md gives the planner about the existing tests a task's files include.
const roleTestFilesSentence = "A task's files also include the existing test files that assert the behavior the task " +
	"changes, found by searching the tests for the symbols the task changes."

// roleReplacementFilesSentence is the sentence role.md gives the planner about the files of a task that replaces a
// failed one.
const roleReplacementFilesSentence = "A task that replaces a failed one also puts in its files the files that its " +
	"predecessor's failure reason or its implementer named."

// roleCallersSentence is the sentence role.md gives the planner about the callers of a changed signature among a task's
// files.
const roleCallersSentence = "A task's files also include every caller of a function, method or type whose signature " +
	"the task changes, found by searching the repository for its name."

// roleRegeneratedSentence is the sentence role.md gives the planner about the files a changed proto, query or schema
// regenerates among a task's files.
const roleRegeneratedSentence = "A task's files also include every file that a proto, query or schema the task " +
	"changes regenerates, such as the code the repository's generator writes from it."

// assertRoleHasSentence asserts that the embedded role text contains sentence.
func assertRoleHasSentence(t *testing.T, sentence string) {
	t.Helper()
	if !strings.Contains(role, sentence) {
		t.Errorf("role text lacks the sentence %q", sentence)
	}
}

// TestPlannerRoleFilesIncludeTheExistingTestsThatAssertAChangedBehaviour asserts that the role text tells the planner
// to put in a task's files the existing test files that assert the behavior the task changes, found by searching the
// tests for the symbols it changes.
func TestPlannerRoleFilesIncludeTheExistingTestsThatAssertAChangedBehaviour(t *testing.T) {
	t.Parallel()
	assertRoleHasSentence(t, roleTestFilesSentence)
}

// TestPlannerRoleFilesGiveAReplacementTheFilesItsPredecessorNamed asserts that the role text tells the planner to give a
// task that replaces a failed one the files its predecessor's failure reason or its implementer named.
func TestPlannerRoleFilesGiveAReplacementTheFilesItsPredecessorNamed(t *testing.T) {
	t.Parallel()
	assertRoleHasSentence(t, roleReplacementFilesSentence)
}

// TestPlannerPromptsTightened asserts that the role text tells the planner to name the callers of a changed signature
// and the files a changed proto, query or schema regenerates among a task's files, and that the planner prompt labels
// the epic's exclusions Must Not Ship.
func TestPlannerPromptsTightened(t *testing.T) {
	t.Parallel()
	t.Run("the planner role names callers of a changed signature among a task's files", func(t *testing.T) {
		t.Parallel()
		assertRoleHasSentence(t, roleCallersSentence)
	})
	t.Run("the planner role names regenerated files among a task's files", func(t *testing.T) {
		t.Parallel()
		assertRoleHasSentence(t, roleRegeneratedSentence)
	})
	t.Run("the planner prompt says Must Not Ship", func(t *testing.T) {
		t.Parallel()
		prompt := promptOf(t, syntheticEpic(), 2, syntheticTriggers())
		if !strings.Contains(prompt, "\nMust Not Ship:\n- no routing\n") {
			t.Errorf("prompt has no Must Not Ship line followed by the entry %q", "- no routing")
		}
		if strings.Contains(prompt, "Exclusions:") {
			t.Errorf("prompt has an Exclusions line")
		}
	})
}

// TestPlannerRoleFilesIncludeWhatTheChangeReaches asserts that the role text tells the planner to put in a task's files
// the implementations and fakes of a changed interface, the lists the repository keeps by hand of what the task adds or
// removes, the tests that observe the moved behavior's timing, and the documents that name a renamed or removed symbol,
// and says why.
func TestPlannerRoleFilesIncludeWhatTheChangeReaches(t *testing.T) {
	t.Parallel()
	// The sentences role.md gives the planner about the files a task's change reaches beyond the ones its
	// deliverable names, which an implementer changes and declares rather than stopping to ask for them.
	sentences := map[string]string{
		"implementations and fakes of a changed interface": "A task's files also include every implementation and " +
			"every fake of an interface whose methods the task adds or changes, found by searching the repository for " +
			"the interface's name and for types that declare its methods.",
		"lists the repository keeps by hand": "A task's files also include every list the repository keeps by hand of " +
			"the kind of thing the task adds, renames or removes, such as a test that names every table, kind or field, " +
			"found by searching for an existing member of that list.",
		"tests that observe the moved behavior's timing": "A task's files also include the existing tests that observe " +
			"the behavior the task moves by when or where it happens, such as a test that reads its effect right after " +
			"the call that causes it or waits on a timer the task removes, found by searching the tests for the calls " +
			"that cause it.",
		"documents that name a renamed or removed symbol": "A task's files also include every document that names a " +
			"symbol the task renames or removes, found by searching the repository's documentation for that name.",
		"why the files belong to the task": "These files are as much the task's as the ones its deliverable names. An " +
			"implementer changes and declares any file its Deliverable needs that its list lacks, so files are named to " +
			"show the scope of the outcome and keep its reviewers informed.",
	}
	for name, sentence := range sentences {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertRoleHasSentence(t, sentence)
		})
	}
}
