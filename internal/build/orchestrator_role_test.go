package build

import (
	"strings"
	"testing"
)

func TestOrchestratorScopedRole(t *testing.T) {
	t.Parallel()
	for _, stale := range []string{
		"Leave every field", "changed names", "in evidence.", "retry_epic", "every grant that adds files",
		"the same decision with the same version twice", "no other task holds", "4,000 bytes",
	} {
		if strings.Contains(OrchestratorRole, stale) {
			t.Errorf("stale instruction %q", stale)
		}
	}
	for _, want := range []string{
		"only status and evidence", "status, decision and reason", "Omit version", "test_changes", "version.evidence",
		"question.catastrophe", "retry_task", "writer", "after_tasks", "needs_files", "gate_changes", "plan_decide",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("missing guidance %q", want)
		}
	}
}
