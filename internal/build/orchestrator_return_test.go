package build

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

const plainRerun = `{"status":"done","decision":"rerun","writer":"implementer","reason":"a.go:3 answers it"`

func TestOrchestratorScopedReturns(t *testing.T) {
	t.Parallel()
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(OrchestratorSchema), &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	task := openPeer(3, "a.go", "a_test.go").Task
	task.TestChanges = []string{"a_test.go"}
	check := OrchestratorCheck(task, []Peer{openPeer(4)}, recoveryRoles())
	for _, raw := range []string{
		`{"status":"blocked","evidence":"Missing the current agreement"}`,
		plainRerun + `}`,
		plainRerun + `,"remeasure":true}`,
		`{"status":"blocked","evidence":"waiting","remeasure":false}`,
		`{"status":"done","decision":"fail","reason":"x","failure":"x","remeasure":false}`,
		plainRerun + `,"version":{"test_changes":[]}}`,
		`{"status":"done","decision":"fail","failure":"Missing prerequisite","reason":"No task supplies it"}`,
		`{"status":"done","decision":"cannot_meet","failure":"Incompatible APIs","reason":"See api.go:2"}`,
		`{"status":"done","decision":"grant","writer":"implementer","reason":"caller","version":{"files":["b.go"]}}`,
		`{"status":"done","decision":"re_brief","writer":"implementer","reason":"narrow","after_tasks":[4],` +
			`"version":{"remove":["a_test.go"],"test_changes":[]}}`,
		plainRerun + `,"version":{"evidence":{"kind":"test","capture":["./check"],"limit":60,` +
			`"conclusion":"shows result","judge":"judge","tests":["a_test.go"]}}}`,
	} {
		var obj any
		if err := json.Unmarshal([]byte(raw), &obj); err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(obj); err != nil {
			t.Errorf("schema refused %s: %v", raw, err)
		}
		if got := check(t.Context(), json.RawMessage(raw)); len(got) != 0 {
			t.Errorf("check refused %s: %v", raw, got)
		}
	}
	for _, tc := range []struct{ raw, field string }{
		{`{"status":"blocked","evidence":" "}`, "evidence"},
		{`{"status":"blocked","evidence":"x","reason":""}`, "reason"},
		{`{"status":"blocked","evidence":"x","writer":"implementer"}`, "writer"},
		{`{"status":"blocked","evidence":"x","version":{"files":["b.go"]}}`, "version"},
		{`{"status":"done","decision":"rerun","reason":"x"}`, "writer"},
		{`{"status":"done","decision":"fail","reason":"x","failure":"x","after_tasks":[]}`, "after_tasks"},
		{`{"status":"done","decision":"fail","reason":"x","failure":"x","needs_files":["../x"]}`, "needs_files"},
		{`{"status":"done","decision":"cannot_meet","reason":"x","failure":"x","writer":""}`, "writer"},
		{`{"status":"blocked","evidence":"x","remeasure":true}`, "remeasure"},
		{`{"status":"done","decision":"fail","reason":"x","failure":"x","remeasure":true}`, "remeasure"},
		{`{"status":"done","decision":"grant","writer":"implementer","reason":"x","remeasure":true,` +
			`"version":{"files":["b.go"]}}`, "remeasure"},
		{plainRerun + `,"evidence":""}`, "evidence"},
		{plainRerun + `,"failure":""}`, "failure"},
		{plainRerun + `,"question":{}}`, "question"},
		{plainRerun + `,"needs_files":[]}`, "needs_files"},
		{plainRerun + `,"version":{}}`, "version"},
		{plainRerun + `,"version":{"gate":" "}}`, "gate"},
		{plainRerun + `,"version":{"changed":[]}}`, "changed"},
		{plainRerun + `,"version":{"test_changes":["a.go","a.go"]}}`, "test_changes"},
		{`{"status":"done","decision":"re_brief","writer":"implementer","reason":"narrow",` +
			`"version":{"remove":["a_test.go"]}}`, "test_changes"},
	} {
		got := check(t.Context(), json.RawMessage(tc.raw))
		if !strings.Contains(strings.Join(got, " "), tc.field) {
			t.Errorf("check %s = %q, want %s refusal", tc.raw, got, tc.field)
		}
	}
}

func TestOrchestratorScopedVersionEffects(t *testing.T) {
	t.Parallel()
	view := orchView(0, orchDone(plainRerun+`}`))
	view.Task.TestChanges = []string{"a.go"}
	if got := Decide(view); got.Kind != ActDecide || got.Version.TestChanges != nil {
		t.Fatalf("omission should retain tests: %+v", got)
	}
	view.Step = orchDone(plainRerun + `,"version":{"test_changes":[],"deliverable":"new"}}`)
	got := Decide(view)
	if got.Kind != ActDecide || got.Version.TestChanges == nil || len(*got.Version.TestChanges) != 0 ||
		got.Version.Deliverable == nil || *got.Version.Deliverable != "new" {
		t.Fatalf("explicit replacements lost: %+v", got)
	}
	view.Step = orchDone(plainRerun + `,"version":{"evidence":{"kind":"capture","capture":["./check"],` +
		`"limit":60,"conclusion":"claim","judge":"judge"}}}`)
	if got := Decide(view); got.Next.Stage != StageRed || got.Version.Evidence == nil {
		t.Fatalf("proof replacement skipped red: %+v", got)
	}
	view.Step = orchDone(`{"status":"done","decision":"grant","reason":"need the caller","writer":"implementer",` +
		`"version":{"files":["b.go"]}}`)
	if got := Decide(view); !slices.Equal(got.Version.Files, []string{"b.go"}) {
		t.Fatal(got)
	}
	view.Task.Files = append(view.Task.Files, "b.go")
	if got := Decide(view); got.Kind != ActMove || got.Decision != nil || len(got.Version.Files) != 0 {
		t.Fatalf("stale grant acted on: %+v", got)
	}
}

func TestOrchestratorScopedRepeat(t *testing.T) {
	t.Parallel()
	view := orchView(0, orchDone(plainRerun+`}`))
	// Recorded by the prior schema with after_tasks: [] and an empty version.
	const previous = "13b9f6c1dc8561364204e6261002da1d4e53a50c04545a2ab8c732d1815746eb"
	view.Task.Build.Decided = withSeen("", "before", previous)
	if got := Decide(view); got.Kind != ActPark || !strings.Contains(got.Reason, "before") {
		t.Fatalf("omitting placeholders defeated no-progress comparison: %+v", got)
	}
}

func TestOrchestratorScopedCatalogs(t *testing.T) {
	t.Parallel()
	f := newRequestFixture(t)
	start := f.lastStart()
	row := store.StepRow{ID: start.ID, Epic: start.Epic, Task: start.Task, Schema: start.Schema}
	restored, err := ReadoptCheck(f.store, nil, func() (roles.File, error) { return roles.Read(f.getenv) })(f.ctx, row)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []func(context.Context, json.RawMessage) []string{start.ReturnCheck, restored} {
		const proof = `"evidence":{"kind":"capture","capture":["./check"],"limit":1,"conclusion":"x","judge":`
		for _, tc := range []struct{ change, refusal string }{
			{`"gate":"check",` + proof + `"verifier"}`, ""},
			{`"gate":"review"`, "version.gate: choose a command gate"},
			{`"gate":"absent"`, "version.gate:"},
			{proof + `"absent"}`, "version.evidence.judge:"},
		} {
			got := check(f.ctx, json.RawMessage(plainRerun+`,"version":{`+tc.change+`}}`))
			if (len(got) == 0) != (tc.refusal == "") || !strings.Contains(strings.Join(got, " "), tc.refusal) {
				t.Errorf("change %s: got %q, want %q", tc.change, got, tc.refusal)
			}
		}
	}
}

// This return used every required field, including a placeholder test_changes.
// Its change list alone determines whether the previous tests are replaced.
const flatRerun = `{"status":"done","decision":"rerun","reason":"verified caller","writer":"implementer",
"evidence":"a.go:3","failure":"","needs_files":[],"after_tasks":[],
"question":{"label":"","text":"","choices":[],"recommended":"","why":"","confidence":"","catastrophe":""},
"version":{"changed":["deliverable"],"deliverable":"fix caller","files":[],"remove":[],"test_changes":[],"gate":"",
"evidence":{"kind":"","capture":[],"limit":0,"artifacts":[],"supplied":[],"conclusion":"","judge":"","tests":[]}}}`

type orchestratorRows struct{ fakeEpics }

func (orchestratorRows) NodeRuns(context.Context, string) ([]store.NodeRun, error) { return nil, nil }

func TestOrchestratorHistoricalReturn(t *testing.T) {
	t.Parallel()
	const original = "af6343cd12d5edb16c28df5793a4f6748fa0c9b7a79cb9f430aea62ecb044216"
	if fmt.Sprintf("%x", sha256.Sum256([]byte(flatOrchestratorSchema))) != original {
		t.Fatal("stored schema identity changed")
	}
	view := orchView(0, orchDone(flatRerun))
	view.Task.TestChanges = []string{"a.go"}
	view.Step.Schema, view.Step.Task, view.Step.Epic = flatOrchestratorSchema, "T3", view.Epic
	rows := orchestratorRows{fakeEpics{view.Epic: {Tasks: []store.ChangeTask{view.Task}}}}
	restore := ReadoptCheck(rows, nil, func() (roles.File, error) { return recoveryRoles(), nil })
	check, err := restore(t.Context(), *view.Step)
	if err != nil || check == nil {
		t.Fatalf("restore historical row without role: %v", err)
	}
	if got := check(t.Context(), json.RawMessage(flatRerun)); len(got) > 0 {
		t.Fatal(got)
	}
	for _, changed := range []string{`[]`, `["deliverable","deliverable"]`} {
		bad := strings.Replace(flatRerun, `["deliverable"]`, changed, 1)
		if got := check(t.Context(), json.RawMessage(bad)); len(got) == 0 {
			t.Errorf("accepted inconsistent historical changes %s", changed)
		}
	}
	got := Decide(view)
	if got.Kind != ActDecide || got.Version.TestChanges != nil ||
		got.Version.Deliverable == nil || *got.Version.Deliverable != "fix caller" {
		t.Fatalf("historical changes misread: %+v", got)
	}
	current := *view.Step
	current.Schema, current.Result = OrchestratorSchema, plainRerun+`}`
	check, err = restore(t.Context(), current)
	if err != nil || check == nil || len(check(t.Context(), json.RawMessage(flatRerun))) == 0 {
		t.Errorf("new step accepted the previous offer: %v", err)
	}
	history := historyOf([]store.StepRow{current, *view.Step}, view.Task)
	if !slices.Contains(history, "  version: changes deliverable") ||
		!strings.Contains(strings.Join(history, " "), "did not carry it out") {
		t.Fatalf("mixed history lost the old rerun: %q", history)
	}
}

func TestOrchestratorHistoricalProofKey(t *testing.T) {
	t.Parallel()
	view := orchView(0, orchDone(flatRerun))
	view.Step.Schema = flatOrchestratorSchema
	view.Step.Result = strings.Replace(flatRerun, `"changed":["deliverable"],"deliverable":"fix caller"`,
		`"changed":["evidence"],"deliverable":""`, 1)
	view.Step.Result = strings.Replace(view.Step.Result, `"kind":"","capture":[],"limit":0`,
		`"kind":"capture","capture":["./check"],"limit":1`, 1)
	view.Step.Result = strings.Replace(view.Step.Result, `"conclusion":"","judge":""`,
		`"conclusion":"claim","judge":"judge"`, 1)
	view.Task.Build.Decided = Decide(view).Next.Decided
	view.Step = orchDone(plainRerun + `,"version":{"evidence":{"kind":"capture","capture":["./check"],` +
		`"limit":1,"conclusion":"claim","judge":"judge"}}}`)
	if got := Decide(view); got.Kind != ActPark {
		t.Errorf("omitting empty proof lists bypassed repeat detection: %v", got.Kind)
	}
}
