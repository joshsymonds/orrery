package stepmcp

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
)

// unusedDelivery is a Delivery client no test calls.
type unusedDelivery struct {
	enginev1connect.DeliveryClient
}

// deliverySchemas returns the decoded input schema of each tool of a delivery table, by tool name.
func deliverySchemas(t *testing.T) map[string]map[string]any {
	t.Helper()
	table, err := NewDeliveryTable(unusedDelivery{})
	if err != nil {
		t.Fatalf("NewDeliveryTable: %v", err)
	}
	schemas := map[string]map[string]any{}
	for _, tool := range table.Tools() {
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("decode %s input schema: %v", tool.Name, err)
		}
		resolveLocalSchemas(t, schema, schema)
		schemas[tool.Name] = schema
	}
	return schemas
}

// TestDeliverySchemasSuitEveryProvider checks that no delivery schema has an array type, or a combinator that a provider
// refuses at the root. TestDeliveryTablesOfferEachRoleItsInputs compares the schemas with their requests.
func TestDeliverySchemasSuitEveryProvider(t *testing.T) {
	t.Parallel()
	for name, schema := range deliverySchemas(t) {
		if hasArrayType(schema) {
			t.Errorf("%s has a schema whose type is an array", name)
		}
		for _, combinator := range []string{"oneOf", "anyOf", "allOf"} {
			if _, ok := schema[combinator]; ok {
				t.Errorf("%s has %s at the root, which the Claude API refuses", name, combinator)
			}
		}
	}
}

// choiceSchema is the parts of a delivery input schema that limit what a call chooses.
type choiceSchema struct {
	Required      []string                `json:"required"`
	MinProperties int                     `json:"minProperties"`
	MaxProperties int                     `json:"maxProperties"`
	Enum          []string                `json:"enum"`
	Properties    map[string]choiceSchema `json:"properties"`
}

// TestDeliverySchemasConstrainTheirChoices checks that delivery_act admits its three required fields and one action,
// that delivery_inspect admits the parts of the record alone, and that a subject's kind cannot be unspecified.
func TestDeliverySchemasConstrainTheirChoices(t *testing.T) {
	t.Parallel()
	table, err := NewDeliveryTable(unusedDelivery{})
	if err != nil {
		t.Fatalf("NewDeliveryTable: %v", err)
	}
	schemas := map[string]choiceSchema{}
	for _, tool := range table.Tools() {
		var schema choiceSchema
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatalf("decode %s input schema: %v", tool.Name, err)
		}
		schemas[tool.Name] = schema
	}
	act := schemas["delivery_act"]
	for _, action := range []string{"wait", "ask", "answer"} {
		if action != "answer" && !slices.Contains(act.Properties[action].Required, "detail") {
			t.Errorf("%s omits required reason", action)
		}
		_, ok := act.Properties[action].Properties["requireAcceptance"]
		if ok != (action == "wait") {
			t.Errorf("unexpected acceptance choice on %s: %t", action, ok)
		}
	}
	if got := act.Properties["relate"].Required; !slices.Equal(got, []string{"reason"}) {
		t.Errorf("relate requires %v, so a relation cannot be withdrawn by its ID and a reason alone", got)
	}
	if len(act.Required) != 3 || act.MinProperties != 4 || act.MaxProperties != 4 {
		t.Errorf("delivery_act requires %v and admits %d to %d properties, want three and one action", act.Required,
			act.MinProperties, act.MaxProperties)
	}
	want := []string{
		"index",
		"agreement",
		"work",
		"observations",
		"findings",
		"history",
		"diff",
		"releases", "shipping", "guidance", "source", "search", "files", "patch",
		"attempt",
		"batch",
		"environment",
		"acceptance", "assurance",
		"pressure",
		"verification",
	}
	if got := schemas["delivery_inspect"].Properties["part"].Enum; !slices.Equal(got, want) {
		t.Errorf("part admits %v, want %v", got, want)
	}
	kinds := act.Properties["finding"].Properties["subject"].Properties["kind"].Enum
	if len(kinds) != len(v1.SubjectKind_name)-1 || slices.Contains(kinds, "SUBJECT_KIND_UNSPECIFIED") {
		t.Errorf("a subject's kind admits %v, want each specified kind", kinds)
	}
}

// TestDeliveryPromptStaysSmall bounds what the delivery tools add to every request of a role: their names,
// descriptions, schemas and instructions.
func TestDeliveryPromptStaysSmall(t *testing.T) {
	t.Parallel()
	const instructionsMax, toolsMax = 1000, 6000
	table, err := NewDeliveryTable(unusedDelivery{})
	if err != nil {
		t.Fatalf("NewDeliveryTable: %v", err)
	}
	total := 0
	for _, tool := range table.Tools() {
		total += len(tool.Name) + len(tool.Description) + len(tool.InputSchema)
	}
	t.Logf("the delivery tools take %d bytes and their instructions %d", total, len(deliveryInstructions))
	if total > toolsMax || len(deliveryInstructions) > instructionsMax {
		t.Errorf("the delivery tools take %d bytes and their instructions %d, want at most %d and %d", total,
			len(deliveryInstructions), toolsMax, instructionsMax)
	}
}

// TestDeliveryServersSendTheDeliveryInstructions checks that both servers of a delivery table send the delivery
// instructions, which name no step tool, and serve the same tools.
func TestDeliveryServersSendTheDeliveryInstructions(t *testing.T) {
	t.Parallel()
	stored, err := os.ReadFile("delivery_instructions.txt")
	if err != nil {
		t.Fatalf("read delivery_instructions.txt: %v", err)
	}
	table, err := NewDeliveryTable(unusedDelivery{})
	if err != nil {
		t.Fatalf("NewDeliveryTable: %v", err)
	}
	for name, server := range map[string]*Server{"server": table.Server(), "step server": table.StepServer()} {
		instructions, served := servedToolsAndInstructions(t, server)
		if instructions != string(stored) || strings.Contains(instructions, "step_") {
			t.Errorf("the %s sends %q, want delivery_instructions.txt", name, instructions)
		}
		if want := []string{"delivery_act", "delivery_inspect"}; !slices.Equal(served, want) {
			t.Errorf("the %s serves %v, want %v", name, served, want)
		}
	}
}

// Expand local references before checking every nested object against its
// protobuf descriptor. An absent or external target is a test failure.
func resolveLocalSchemas(t *testing.T, root, obj map[string]any) {
	t.Helper()
	for key, value := range obj {
		nested, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if ref, ok := nested["$ref"].(string); ok {
			if !strings.HasPrefix(ref, "#/") || len(nested) != 1 {
				t.Fatal("invalid schema reference", ref)
			}
			target := root
			for _, name := range strings.Split(ref[2:], "/") {
				target, ok = target[name].(map[string]any)
				if !ok {
					t.Fatal("missing schema", ref)
				}
			}
			obj[key] = target
		} else {
			resolveLocalSchemas(t, root, nested)
		}
	}
}

func TestReviewDiffInputs(t *testing.T) {
	t.Parallel()
	for _, req := range []*v1.InspectRequest{
		{DesignId: "d", Part: "comparison", Cursor: 2},
		{DesignId: "d", Part: "files"}, {DesignId: "d", Part: "patch", Id: "a%20b", Cursor: 1024},
	} {
		if err := checkInspect(req); err != nil {
			t.Error(err)
		}
	}
	for _, role := range []string{"Reviewer", "discovery", "materiality", "closure", "Engineer"} {
		raw, err := requestSchema(&v1.InspectRequest{}, role)
		if err != nil {
			t.Fatal(err)
		}
		var inspect choiceSchema
		if err := json.Unmarshal(raw, &inspect); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"files", "patch"} {
			_, cursor := inspect.Properties["cursor"]
			offered := slices.Contains(inspect.Properties["part"].Enum, part)
			if offered != (role != "Engineer") || offered && !cursor {
				t.Errorf("%s %s offered=%t cursor=%t", role, part, offered, cursor)
			}
		}
	}
}

func TestScopeReviewGuidance(t *testing.T) {
	t.Parallel()
	scope := servedTable(t, "scope").instructions
	before, after, found := strings.Cut(scope, "comparison")
	if !found || !strings.Contains(before, "expectations") || !strings.Contains(after, "scopeReport") {
		t.Errorf("missing ordered scope handoff in %q", scope)
	}
	for _, phrase := range []string{"cursor", "diff", "Candidate only", "@design", `"concerns":[]`} {
		if !strings.Contains(scope, phrase) {
			t.Errorf("scope instructions omit %q", phrase)
		}
	}
	if !strings.Contains(servedTable(t, "arbitration").instructions, "disputed") {
		t.Error("arbitration must address only disputed obligations")
	}
	for _, role := range []string{"materiality", "assessment"} {
		act, _ := servedTable(t, role).Lookup("delivery_act")
		if !strings.Contains(string(act.InputSchema), "canonical correct") {
			t.Errorf("%s lacks guidance on when to give expected", role)
		}
	}
	submit, _ := servedTable(t, "Director").Lookup("delivery_submit")
	guidance := submit.Description + string(submit.InputSchema)
	if strings.Contains(strings.ToLower(guidance), "closure") {
		t.Error("Director still offered optional Closure")
	}
	for _, phrase := range []string{"await", "deliberation again", "retryScope:true", "interrupted", "scopeResolution", "concerns"} {
		if !strings.Contains(guidance, phrase) {
			t.Errorf("Director guidance omits %q", phrase)
		}
	}
}

// CLI help includes the tool and schema descriptions without the server instructions.
func TestScopeReviewToolHelp(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ role, tool, guidance string }{
		{"scope", "delivery_act", "before reading"},
		{"scope", "delivery_inspect", "Candidate only"},
		{"arbitration", "delivery_act", "disputed"},
	} {
		tool, _ := servedTable(t, tc.role).Lookup(tc.tool)
		if !strings.Contains(tool.Description+string(tool.InputSchema), tc.guidance) {
			t.Errorf("%s %s help omits %q", tc.role, tc.tool, tc.guidance)
		}
	}
}
