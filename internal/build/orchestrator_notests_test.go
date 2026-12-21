package build

import (
	"strings"
	"testing"
)

// TestOrchestratorRoleChangesACaptureThatRanNoTest: the orchestrator role says that a red or green whose judge reason
// shows its capture ran no test, or not the tests its conclusion names, shows the same when run again, so a decision
// that reruns the task changes its evidence item. Its example of a capture that ran no test names no one language's
// test runner.
func TestOrchestratorRoleChangesACaptureThatRanNoTest(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"Inspect Gate for actual receipts, judge reasons when present and output tails.",
		"If a filter matched no test or missed the tests in the conclusion",
		"correct the capture while preserving the claim before continuing",
		"Use version.evidence on rerun or re_brief",
		"A grant cannot remove files or change proof.",
		"Use re_brief if the correction also needs files.",
	} {
		if !strings.Contains(OrchestratorRole, want) {
			t.Errorf("orchestrator role lacks %q", want)
		}
	}
	for _, runner := range []string{"go test", "[no tests to run]"} {
		if strings.Contains(OrchestratorRole, runner) {
			t.Errorf("orchestrator role names the test runner text %q", runner)
		}
	}
}
