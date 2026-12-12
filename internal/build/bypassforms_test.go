package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// bypassStepID is an invented step id, the step a brief names as the one its previous try's failure came from.
const bypassStepID = "s-implement-7"

// bypassRemovedForms returns the forms of `orrery step` that the step tools replace, which a brief names no longer.
func bypassRemovedForms() []string {
	return []string{"orrery step status", "orrery step check", "orrery step resume"}
}

// TestBypassFormsGoneFromTheBrief: the brief of an implementer whose previous try failed at a step names
// step_status and step_check with their JSON arguments, each reached as the MCP tool or as `orrery tool`, and names
// no removed form.
func TestBypassFormsGoneFromTheBrief(t *testing.T) {
	t.Parallel()
	failure := "checks_failed: gate: gate exited 1; stdout tail: ok  \texample.test/p1\nFAIL\texample.test/p2"
	task := briefTask()
	task.Build.Attempt = 2
	task.Rungs = []store.TaskRung{
		{Rung: 2, Kind: store.RungAttempt, MovedBy: store.MovedByUnit, Cause: failure, Step: bypassStepID},
	}
	got := Brief(briefEpic(), task, briefGate(), store.EvidenceRun{}, nil, nil, failure)

	for _, removed := range bypassRemovedForms() {
		if strings.Contains(got, removed) {
			t.Errorf("brief names the removed form %q:\n%s", removed, got)
		}
	}
	for _, want := range []string{
		`step_status with {"id":"` + bypassStepID + `"} lists them`,
		`step_check with {"id":"` + bypassStepID + `","check":"<check>"} reads one`,
		"the MCP tool of its name, or `orrery tool step_status` or `orrery tool step_check` with that JSON on stdin",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("brief does not say %q:\n%s", want, got)
		}
	}
}
