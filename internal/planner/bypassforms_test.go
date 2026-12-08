package planner

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// bypassStepID is an invented step id, the held step and the step a rung's failure came from.
const bypassStepID = "s-implement-7"

// bypassRemovedForms returns the forms of `orrery step` that the step tools replace, which the planner's texts name no
// longer.
func bypassRemovedForms() []string {
	return []string{"orrery step status", "orrery step check", "orrery step resume"}
}

// TestBypassFormsGoneFromThePlannerPrompt: the planner prompt names step_status and step_check with their JSON
// arguments, each reached as the MCP tool or as `orrery tool`, and names no removed form.
func TestBypassFormsGoneFromThePlannerPrompt(t *testing.T) {
	t.Parallel()
	prompt := summaryPartsPrompt(t)

	for _, removed := range bypassRemovedForms() {
		if strings.Contains(prompt, removed) {
			t.Errorf("planner prompt names the removed form %q:\n%s", removed, prompt)
		}
	}
	for _, want := range []string{
		`step_status with {"id":"<step>"} lists them`,
		`step_check with {"id":"<step>","check":"<check>"} reads one`,
		"the MCP tool of its name, or `orrery tool step_status` or `orrery tool step_check` with that JSON on stdin",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("planner prompt does not say %q:\n%s", want, prompt)
		}
	}
}

// TestBypassFormsGoneFromTheAttentionLine: the notice of a stuck limit that holds a step names step_resume with the
// step's id as its JSON argument, reached as the MCP tool or as `orrery tool`, and names no removed form.
func TestBypassFormsGoneFromTheAttentionLine(t *testing.T) {
	t.Parallel()
	row := store.DueResume{Kind: "step", Target: bypassStepID, Account: "acct-invented", Chain: 2, Stuck: true}
	body := stuckLimitBody("", row)

	for _, removed := range bypassRemovedForms() {
		if strings.Contains(body, removed) {
			t.Errorf("attention line names the removed form %q: %q", removed, body)
		}
	}
	for _, want := range []string{
		`step_resume with {"id":"` + bypassStepID + `"} resumes it`,
		"as the MCP tool or as orrery tool step_resume with that JSON on stdin",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("attention line does not say %q: %q", want, body)
		}
	}
}
