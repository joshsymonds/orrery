package build

import (
	"strings"
	"testing"
)

// TestOrchestratorRoleVersionGivesTheFilesItsChangeReaches: the orchestrator role says that a version that changes the
// deliverable also gives the task the files that change reaches beyond the ones it names (callers, implementations and
// fakes of a changed interface, tests that assert or time the moved behavior, hand-kept lists, and documents that name
// a renamed or removed symbol), and that the orchestrator searches for each before it says a change fits inside the
// task's own files.
func TestOrchestratorRoleVersionGivesTheFilesItsChangeReaches(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"A version that changes the deliverable also gives the task the files that change reaches beyond the ones " +
			"it names:",
		"every caller of a signature it changes",
		"every implementation and fake of an interface whose methods it changes",
		"the tests that assert the behavior it moves or observe when or where it happens",
		"every list the repository keeps by hand of the kind of thing it adds, renames or removes",
		"every document that names a symbol it renames or removes",
		"Search the repository for each before you say a change fits inside the task's own files, and name what " +
			"you searched in evidence.",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("orchestrator role lacks %q", want)
		}
	}
}
