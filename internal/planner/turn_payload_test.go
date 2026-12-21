package planner

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

const ordinaryAnswer = `{"status":"done","decisions":[],"tasks":[],"questions":[],"actions":[],"outcome":"complete"}`

func TestPlannerTurnPayload(t *testing.T) {
	t.Parallel()
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal([]byte(Schema), &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"outline", "question_calls", "unresolvable"} {
		if schema.Properties[name] != nil {
			t.Errorf("ordinary schema asks for %s", name)
		}
	}
	for _, name := range []string{"status", "decisions", "tasks", "questions", "actions", "outcome"} {
		if !slices.Contains(schema.Required, name) {
			t.Errorf("missing mandatory %s", name)
		}
	}
	check := returnCheck(t.Context(), selectionEpic(), store.Review{}, testResolver{}, false, nil)
	if got := check(t.Context(), json.RawMessage(ordinaryAnswer)); got != nil {
		t.Errorf("no new work should retain the previous selection: %q", got)
	}
	task := strings.Replace(string(selectionReturn(t, true, "")), `,"verification":""`, "", 1)
	if got := check(t.Context(), json.RawMessage(task)); !strings.Contains(strings.Join(got, " "), "verification") {
		t.Errorf("new work without a selection: %q", got)
	}
}

func TestPlannerTurnOutline(t *testing.T) {
	t.Parallel()
	raw := strings.Replace(string(actionPlan(store.ActionRetryTask, `{"task":2}`)), `"outline":"o",`, "", 1)
	ret, err := Parse(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	plan := planOf(ret)
	if !strings.Contains(plan.Outline, "retry_task T2") || len(plan.Decisions) != 0 || plan.Actions[0].Reason != "r" {
		t.Errorf("missing action summary or repeated reasoning: %+v", plan)
	}
	old, err := Parse(json.RawMessage(validPlan))
	if err != nil || planOf(old).Outline != "one task" {
		t.Errorf("historical outline lost: %q, %v", old.Outline, err)
	}
}

func TestPlannerTurnRoleBoundaries(t *testing.T) {
	t.Parallel()
	for _, triggers := range [][]store.EpicTrigger{{{ID: "created"}}, {{ID: "kick"}}} {
		prompt, err := Prompt(store.ChangeRow{}, 1, triggers, nil, nil, Held{}, store.ParkHistory{})
		if err != nil {
			t.Fatal(err)
		}
		for _, old := range []string{"outline:", "question_calls", "unresolvable", "each one goes in decisions", "Leave every unused field empty"} {
			if strings.Contains(prompt, old) {
				t.Errorf("%s prompt still requests %q", triggers[0].ID, old)
			}
		}
		for _, want := range []string{"independent choices", "verifier-only", "send_back", "writer_reason", "omit verification"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s prompt missing %q", triggers[0].ID, want)
			}
		}
	}
}

func TestPlannerTurnShowsChoiceEffects(t *testing.T) {
	t.Parallel()
	question := store.EpicQuestion{State: questionOpen, Turn: 1, Seq: 1, Choices: []store.EpicChoice{
		{ID: "later", Does: "After the other Change", Waits: `{"for":"merge","until":[{"epic":"other"}]}`},
		{ID: "now", Does: "Proceed", Releases: true},
	}}
	lines := strings.Join(questionLines([]store.EpicQuestion{question}), "\n")
	for _, want := range []string{question.Choices[0].Waits, "now: Proceed (resumes release)"} {
		if !strings.Contains(lines, want) {
			t.Errorf("open choice missing %s: %s", want, lines)
		}
	}
}
