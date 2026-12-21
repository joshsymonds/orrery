package build

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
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

func TestOrchestratorPromptCheckEvidence(t *testing.T) {
	t.Parallel()
	step := &store.StepRow{ID: "writer-1", End: endChecksFailed, Checks: []store.StepCheck{
		{Name: gateCheck, Round: 1, OK: true, Stdout: "earlier pass"},
		{Name: gateCheck, Round: 2, Detail: "exit 1", Stderr: "failure-marker"},
	}}
	gates := (&Runner{}).gateLines(t.Context(), store.ChangeTask{Gate: "check"}, step)
	prompt := strings.Join(append(returnLines(step), gates...), "\n")
	if strings.Count(prompt, "failure-marker") != 1 || !strings.Contains(prompt, "earlier pass") ||
		!strings.Contains(prompt, `step_check {"id":"writer-1","check":"gate","round":2}`) {
		t.Errorf("expected one failure, previous pass and a keyed read: %s", prompt)
	}
	row := store.StepRow{ID: "ruling", Schema: OrchestratorSchema, End: endChecksFailed, Result: plainRerun + `}`}
	history := historyOf([]store.StepRow{row}, store.ChangeTask{Seq: 1})
	if len(history) != 1 || !strings.Contains(history[0], "no decision") {
		t.Errorf("failed check became a ruling: %q", history)
	}
}

func TestOrchestratorBranchCorrections(t *testing.T) {
	t.Parallel()
	check := OrchestratorCheck(openPeer(3, "a.go").Task, nil, recoveryRoles())
	question := askQuestion()
	question["why"] = "  "
	question["text"] = " "
	question["choices"] = []map[string]string{{"id": "edit", "does": " "}, {"id": "end", "does": "end it"}}
	raw := orchReturn(t, map[string]any{"decision": decisionAsk, "question": question})
	got := strings.Join(check(t.Context(), json.RawMessage(raw)), " ")
	for _, field := range []string{"question.text", "question.why", "question.choices[0].does"} {
		if !strings.Contains(got, field) {
			t.Errorf("missing %s in %q", field, got)
		}
	}
	got = strings.Join(check(t.Context(), json.RawMessage(plainRerun+`,"evidence":""}`)), " ")
	if !strings.Contains(got, "evidence: omit") {
		t.Errorf("empty field correction must request omission: %s", got)
	}
}
