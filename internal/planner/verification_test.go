package planner

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// selectionEpic has one Done gate and one Requirement naming a test item.
func selectionEpic() store.ChangeRow {
	return store.ChangeRow{
		DoneGates: []string{"check"},
		Requirements: []store.ChangeRequirement{
			{
				ID:   "R1",
				Item: evidence.Item{Kind: evidence.KindTest, Tests: []string{"a_test.go"}, Conclusion: "it works"},
			},
		},
	}
}

// selectionReturn is a planner return proposing tasks, or none, with verification as its selection.
func selectionReturn(t *testing.T, tasks bool, verification string) json.RawMessage {
	t.Helper()
	ret := map[string]any{
		"status": "done", "decisions": []string{}, "tasks": []any{}, "outline": "o", "questions": []any{},
		"actions": []any{}, "question_calls": "", "outcome": "complete", "verification": verification,
	}
	if tasks {
		ret["tasks"] = []any{map[string]any{
			"title": "T", "deliverable": "d", "files": []string{"a.go"}, "requirements": []string{"R1"},
			"contributes": []string{}, "test_changes": []string{}, "depends_on": "",
			"gate": "check", "evidence": json.RawMessage(runnerProof),
		}}
	}
	raw, err := json.Marshal(ret)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestSchemaRequiresTheSelectionBeforeUnresolvable: the planner return carries verification as a
// required string, so the model always emits it, placed so that unresolvable stays the only optional property, last.
func TestSchemaRequiresTheSelectionBeforeUnresolvable(t *testing.T) {
	t.Parallel()
	var fields struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if err := json.Unmarshal([]byte(Schema), &fields); err != nil {
		t.Fatalf("Schema is not JSON: %v", err)
	}
	if !slices.Contains(fields.Required, "verification") {
		t.Errorf("required %q lacks verification", fields.Required)
	}
	names, values := orderedMembers(t, "schema.properties", fields.Properties)
	at := slices.Index(names, "verification")
	if at < 0 || at != len(names)-2 || names[len(names)-1] != "unresolvable" {
		t.Errorf("properties %q, want verification just before unresolvable, last", names)
	} else {
		var property map[string]any
		if err := json.Unmarshal(values[at], &property); err != nil ||
			!reflect.DeepEqual(property, map[string]any{"type": "string"}) {
			t.Errorf("verification is %s, want a string", values[at])
		}
	}
}

// A planner can correct an invalid selection before the turn ends.
func TestReturnCheckHoldsThePlannerToItsSelection(t *testing.T) {
	t.Parallel()
	check := returnCheck(t.Context(), selectionEpic(), store.Review{}, testResolver{}, false, nil)
	chosen := `{"gates":[{"gate":"check","run":true,"reason":"Go changed"}],` +
		`"reproductions":[{"requirement":"R1","run":true,"reason":"show the defect"}]}`
	capturing := `{"gates":[{"gate":"check","run":true,"reason":"Go changed"}],` +
		`"requirements":[{"requirement":"R1","capture":true,"reason":"T claims it"}]}`
	skipEvery := `{"gates":[{"gate":"check","run":true,"reason":"Go changed"}],` +
		`"reproductions":[{"requirement":"R1","run":false,"reason":"nothing shifts"}]}`
	for _, tc := range []struct {
		name         string
		tasks        bool
		verification string
		want         []string
	}{
		{"tasks with a selection", true, chosen, nil},
		{"no task and no selection", false, "", nil},
		{"tasks with no selection", true, " ", []string{
			"verification: the return proposes tasks and selects no verification; return a JSON object written as a " +
				"string with the Done gates to run and the reproductions to run or skip",
		}},
		{"a selection leaving the Done gate out", true, `{"gates":[]}`, []string{
			"verification: Done gate check is not named: say whether it runs and why",
		}},
		{"a selection choosing a capture no one reads", true, capturing, []string{
			"verification: requirement R1 cannot be chosen: integration captures no Requirement, and the release " +
				"proves each on the integrated candidate; leave requirements out",
		}},
		{"a selection the reviewer could never judge", true, skipEvery, []string{
			"verification: every test item's reproduction is skipped (R1), and the independent reviewer judges a " +
				"reproduction's output, so the release could never be reviewed: run at least one of them",
		}},
		{"an unreadable selection with no task", false, "everything", []string{
			"verification: the return does not decode: invalid character 'e' looking for beginning of value",
		}},
	} {
		if got := check(t.Context(), selectionReturn(t, tc.tasks, tc.verification)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: refusals %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, raw := range []string{`{"tasks":[]}`, `{"tasks":[],"verification":null}`, `{"tasks":[],"verification":true}`} {
		if got := check(t.Context(), json.RawMessage(raw)); len(got) != 1 || !strings.Contains(got[0], "verification") {
			t.Errorf("check(%s) = %q, want a single verification refusal", raw, got)
		}
	}
	if got := check(
		t.Context(),
		json.RawMessage(`{`),
	); len(got) != 1 ||
		!strings.HasPrefix(got[0], "planner return: ") {
		t.Errorf("malformed return = %q, want just the parse error", got)
	}
}

// TestSelectionSectionNamesEachDoneGate: the prompt gives the planner the owner's dated words on judgment and
// verification, tells it the selection is final and the plan closes on the batch's receipts with no second turn, what
// the selection decides, and the epic's Done gates it must each name. It asks for no Requirement capture.
func TestSelectionSectionNamesEachDoneGate(t *testing.T) {
	t.Parallel()
	section := selectionSection(selectionEpic())
	for _, want := range []string{
		"## Verification", "`verification`", "`check`", "release",
		"\"Intelligence over deterministic decision making, with my priorities explicitly provided\" (11 December 2026)",
		"\"We should only test deltas that we believe might have shifted\" (17 December 2026)",
		"independent review of the integrated candidate",
		"final selection", "no planner turn confirms a clean integration", "the plan closes on the batch's receipts",
		"Name no Requirement to capture", "run at least one", "before any diff exists",
		"sees each skip and its reason, and checks it against the actual diff",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("section lacks %q:\n%s", want, section)
		}
	}
}

func TestParseRetainsVerificationForPlanReaders(t *testing.T) {
	t.Parallel()
	const selection = `{"gates":[]}`
	ret, err := Parse(selectionReturn(t, true, selection))
	if err != nil || ret.Verification == nil || *ret.Verification != selection {
		t.Fatalf("lost selection: %+v, %v", ret, err)
	}
	partial, err := Parse(json.RawMessage(`{"tasks":[{"title":"Read me"}]}`))
	if err != nil || len(partial.Tasks) != 1 || partial.Tasks[0].Title != "Read me" || partial.Verification != nil {
		t.Fatalf("cannot inspect a partial return: %+v, %v", partial, err)
	}
}

func TestRoleIncludesVerificationInReturnInstructions(t *testing.T) {
	t.Parallel()
	for _, text := range []string{role, creationRole} {
		if !strings.Contains(text, "verification: the required string described in the Verification section") {
			t.Error("return instructions omit verification")
		}
	}
}

func TestPlannerChecksEncodedDecisionsBeforeSettlement(t *testing.T) {
	t.Parallel()
	check := returnCheck(t.Context(), selectionEpic(), store.Review{}, testResolver{}, false, nil)
	const chosen = `{"gates":[{"gate":"check","run":true,"reason":"changed"}],` +
		`"reproductions":[{"requirement":"R1","run":true,"reason":"show the defect"}]}`
	for _, tc := range []struct{ from, to, field string }{
		{`"run":true`, `"run":true,"run":false`, "run"},
		{`"run":true`, `"Run":true`, "Run"},
		{`"run":true`, `"run":true,"capture":true`, "capture"},
		{`"gates"`, `"reproduction":[],"gates"`, "reproduction"},
	} {
		raw := selectionReturn(t, true, strings.Replace(chosen, tc.from, tc.to, 1))
		failures := strings.Join(check(t.Context(), raw), " ")
		if !strings.Contains(failures, "verification") || !strings.Contains(failures, tc.field) {
			t.Errorf("verification should identify %s, got %q", tc.field, failures)
		}
	}
	raw := selectionReturn(t, true, chosen)
	if failures := check(t.Context(), raw); len(failures) != 0 {
		t.Fatalf("unmodified planner return rejected: %v", failures)
	}
	for _, tc := range []struct{ from, to, field string }{
		{`\"writer\":`, `\"writer\":\"review\",\"writer\":`, "writer"},
		{`\"limit\":`, `\"limit\":10,\"limit\":`, "limit"},
		{`\"limit\":`, `\"afterRelease\":null,\"limit\":`, "afterRelease"},
	} {
		bad := strings.Replace(string(raw), tc.from, tc.to, 1)
		failures := strings.Join(check(t.Context(), json.RawMessage(bad)), " ")
		if !strings.Contains(failures, "tasks[0]") || !strings.Contains(failures, tc.field) {
			t.Errorf("task proof should identify %s, got %q", tc.field, failures)
		}
	}
}
