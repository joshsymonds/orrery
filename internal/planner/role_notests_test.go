package planner

import (
	"strings"
	"testing"
)

// TestRoleSaysACaptureThatRanNoTestIsChangedNotRetried asserts that the role text names where a failure carries the
// judge's reason, and says a failure whose capture ran no test, or not the tests its conclusion names, is settled by
// amend_evidence for a Requirement and by change_approach's item for a task, never by retrying it as written.
func TestRoleSaysACaptureThatRanNoTestIsChangedNotRetried(t *testing.T) {
	t.Parallel()
	role := fullPlannerRole()
	for _, stale := range []string{"not green at the stored base", "not yet green"} {
		if strings.Contains(role, stale) {
			t.Errorf("role expects integration to capture Requirement proof: %q", stale)
		}
	}
	for _, want := range []string{
		"a task's `green not met: exit <n>, verdict <v>: <reason>`",
		"`R<n> is claimed by no task a passed batch integrated`",
		"`the reproduction of R<n> did not complete`",
		"the independent reviewer needs its output",
		"A failure whose judge reason shows that its capture ran no test",
		"or not the tests its conclusion names, is not fixed by running that capture again",
		"For a Requirement, propose an item whose capture runs the tests its conclusion names.",
		"Route it to the Director for planned work; return amend_evidence only without a Plan.",
		"For a task, change its evidence item through change_approach's item",
		"Never retry either as written, by retry_node, retry_epic, send_back or a task with the same item.",
	} {
		if !strings.Contains(role, want) {
			t.Errorf("role text lacks %q", want)
		}
	}
}
