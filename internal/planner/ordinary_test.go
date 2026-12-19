package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// ordinaryEpic is an epic of the private ordinary delivery: one Done gate and one Requirement naming a test item.
func ordinaryEpic() store.ChangeRow {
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

// ordinaryReturn is a planner return proposing tasks, or none, with verification as its selection.
func ordinaryReturn(t *testing.T, tasks bool, verification string) json.RawMessage {
	t.Helper()
	ret := map[string]any{"status": "done", "outcome": "complete", "verification": verification, "tasks": []any{}}
	if tasks {
		ret["tasks"] = []any{map[string]any{"title": "T", "requirements": []string{"R1"}}}
	}
	raw, err := json.Marshal(ret)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestOrdinarySchemaRequiresTheSelectionBeforeUnresolvable: the ordinary planner return carries verification as a
// required string, so the model always emits it, placed so that unresolvable stays the only optional property, last.
func TestOrdinarySchemaRequiresTheSelectionBeforeUnresolvable(t *testing.T) {
	t.Parallel()
	schema := OrdinarySchema()
	var fields struct {
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if err := json.Unmarshal([]byte(schema), &fields); err != nil {
		t.Fatalf("OrdinarySchema is not JSON: %v", err)
	}
	if !slices.Contains(fields.Required, "verification") {
		t.Errorf("required %q lacks verification", fields.Required)
	}
	names, values := orderedMembers(t, "ordinary.properties", fields.Properties)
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
	checkOptionalLast(t, "ordinary schema", json.RawMessage(schema))
	if strings.Contains(Schema, "verification") {
		t.Error("the public Schema names verification")
	}
}

// TestStepContractHoldsTheOrdinaryReturnToItsSelection: an ordinary planner step is held to OrdinarySchema and its
// return check refuses a return that proposes tasks with no selection or one the integrate run would not settle as
// chosen, so the planner corrects it in its turn. The public step is held to Schema and its check alone.
func TestStepContractHoldsTheOrdinaryReturnToItsSelection(t *testing.T) {
	t.Parallel()
	base := func(context.Context, json.RawMessage) []string { return nil }
	schema, public := stepContract(false, ordinaryEpic(), base)
	if schema != Schema || public(t.Context(), ordinaryReturn(t, true, "")) != nil {
		t.Errorf("the public contract changed: schema %t", schema == Schema)
	}
	schema, check := stepContract(true, ordinaryEpic(), base)
	if schema != OrdinarySchema() {
		t.Error("the ordinary step is not held to OrdinarySchema")
	}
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
		if got := check(t.Context(), ordinaryReturn(t, tc.tasks, tc.verification)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: refusals %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := check(t.Context(), json.RawMessage(`{"tasks":[{"title":"T"}],"verification":true}`)); len(got) != 1 ||
		!strings.HasPrefix(got[0], "verification: ") {
		t.Errorf("a verification that is not a string: refusals %q, want one verification line", got)
	}
}

// TestSelectionSectionNamesEachDoneGate: the ordinary prompt gives the planner the owner's dated words on judgment and
// verification, tells it the selection is final and the plan closes on the batch's receipts with no second turn, what
// the selection decides, and the epic's Done gates it must each name. It asks for no Requirement capture.
func TestSelectionSectionNamesEachDoneGate(t *testing.T) {
	t.Parallel()
	section := selectionSection(true, ordinaryEpic())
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
	if public := selectionSection(false, ordinaryEpic()); public != "" {
		t.Errorf("the public prompt gained %q", public)
	}
}
