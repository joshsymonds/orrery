package stepmcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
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

// checkSchemaMatches fails unless schema is a closed object that names exactly message's fields, at every depth, and
// requires only fields it names.
func checkSchemaMatches(t *testing.T, path string, schema map[string]any, message protoreflect.MessageDescriptor) {
	t.Helper()
	if schema["type"] != "object" || !closedTopLevel(schema) {
		t.Errorf("%s is not a closed object", path)
	}
	properties, _ := schema["properties"].(map[string]any)
	want := message.Fields().Len()
	switch message.Name() {
	case actRequestName:
		// Two retired actions, and the two that TestDeliveryShipperInputs checks.
		want -= 4
	case "ShippingRelation":
		want -= 2
	case "WaitRequest":
		want--
	case "RolloutDecision":
		want--
	}
	if len(properties) != want {
		t.Errorf("%s has %d properties, want the %d fields of %s", path, len(properties), want,
			message.Name())
	}
	required, _ := schema["required"].([]any)
	if len(required) == 0 {
		t.Errorf("%s requires nothing", path)
	}
	for _, name := range required {
		if _, ok := properties[name.(string)]; !ok {
			t.Errorf("%s requires %v, which it does not name", path, name)
		}
	}
	for i := range message.Fields().Len() {
		field := message.Fields().Get(i)
		property, ok := properties[field.JSONName()].(map[string]any)
		if field.JSONName() == "retryCheck" || field.JSONName() == "retryChecks" ||
			message.Name() == actRequestName && (field.JSONName() == "plan" || field.JSONName() == "assure") ||
			message.Name() == "WaitRequest" && field.JSONName() == "until" ||
			message.Name() == "ShippingRelation" && (field.JSONName() == "id" || field.JSONName() == "actor") ||
			message.Name() == "RolloutDecision" && field.JSONName() == "candidate" {
			if ok {
				t.Errorf("controller or retired field %s still offered", field.JSONName())
			}
			continue
		}
		if !ok {
			t.Errorf("%s does not name %s", path, field.JSONName())
			continue
		}
		if field.IsList() {
			if property["type"] != "array" {
				t.Errorf("%s.%s is not an array", path, field.JSONName())
			}
			property, _ = property["items"].(map[string]any)
		}
		if field.Kind() == protoreflect.MessageKind {
			checkSchemaMatches(t, path+"."+field.JSONName(), property, field.Message())
		}
	}
}

// TestDeliverySchemasAreTheClosedRequests checks that each delivery tool's schema is its request message and nothing
// more, closed at every depth, with no array type and no combinator a provider refuses at the root.
func TestDeliverySchemasAreTheClosedRequests(t *testing.T) {
	t.Parallel()
	schemas := deliverySchemas(t)
	for name, message := range map[string]protoreflect.MessageDescriptor{
		"delivery_act":     (&v1.ActRequest{}).ProtoReflect().Descriptor(),
		"delivery_inspect": (&v1.InspectRequest{}).ProtoReflect().Descriptor(),
	} {
		schema := schemas[name]
		checkSchemaMatches(t, name, schema, message)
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
		"releases", "shipping", "source", "search",
		"attempt",
		"batch",
		"environment",
		"acceptance",
		"assurance",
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

func TestDeliveryRoleInputs(t *testing.T) {
	t.Parallel()
	for _, role := range []string{"Implementer", "Engineer", "Director", "Reviewer"} {
		raw, err := requestSchema(&v1.ActRequest{}, role)
		if err != nil {
			t.Fatal(err)
		}
		var act choiceSchema
		if err = json.Unmarshal(raw, &act); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"change", "questionId"} {
			if _, ok := act.Properties["ask"].Properties[name]; ok {
				t.Errorf("ask offers %s", name)
			}
		}
		for name, want := range map[string]bool{"release": role == "Director", "destination": role == "Director", "revision": role == "Engineer"} {
			if _, ok := act.Properties["capture"].Properties[name]; ok != want {
				t.Errorf("%s capture %s offered %t", role, name, ok)
			}
		}
	}
}

// A Shipper's own table offers what the shared one leaves out. The whole of it, with its instructions, stays as small
// as the shared one must. The fields are written out here, so that a filter of the schema cannot hide its own mistake.
func TestDeliveryShipperInputs(t *testing.T) {
	t.Parallel()
	const instructionsMax, toolsMax = 1000, 6000
	table, err := NewDeliveryTable(unusedDelivery{}, WithDeliveryRole("Shipper"))
	if err != nil {
		t.Fatal(err)
	}
	instructions, _ := servedToolsAndInstructions(t, table.Server())
	total, schemas := 0, map[string]map[string]any{}
	for _, tool := range table.Tools() {
		total += len(tool.Name) + len(tool.Description) + len(tool.InputSchema)
		var schema map[string]any
		if err = json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		resolveLocalSchemas(t, schema, schema)
		schemas[tool.Name] = schema
	}
	t.Logf("a Shipper's tools take %d bytes and their instructions %d", total, len(instructions))
	if len(schemas) != 2 || total > toolsMax || len(instructions) > instructionsMax {
		t.Errorf("a Shipper's %d tools take %d bytes and their instructions %d", len(schemas), total, len(instructions))
	}
	act := nested(schemas["delivery_act"])
	for path, want := range map[string]struct{ fields, required []string }{
		"plan": {
			[]string{"claims", "outcome", "reason", "steps"}, []string{"claims", "outcome", "steps"},
		},
		"plan.steps":  {[]string{"action", "id", "requires", "resources"}, []string{"action", "id", "resources"}},
		"plan.claims": {[]string{"expected", "id"}, []string{"expected", "id"}},
		"assure": {
			[]string{"claim", "explanation", "observations", "standing"}, []string{"claim", "explanation", "standing"},
		},
		"wait": {
			[]string{"change", "detail", "event", "requireAcceptance", "until"}, []string{"detail", "event"},
		},
	} {
		schema := act[path]
		if schema == nil {
			t.Errorf("%s is not offered to a Shipper", path)
			continue
		}
		fields, _ := schema["properties"].(map[string]any)
		names, _ := schema["required"].([]any)
		required := make([]string, 0, len(names))
		for _, name := range names {
			required = append(required, fmt.Sprint(name))
		}
		slices.Sort(required)
		if got := slices.Sorted(maps.Keys(fields)); !slices.Equal(got, want.fields) ||
			!slices.Equal(required, want.required) || !closedTopLevel(schema) {
			t.Errorf("%s offers %v and requires %v (closed %t), want %v",
				path, got, required, closedTopLevel(schema), want)
		}
	}
	for _, role := range []string{"", "Director", "Engineer", "Implementer", "Reviewer"} {
		raw, schemaErr := requestSchema(&v1.ActRequest{}, role)
		if schemaErr != nil {
			t.Fatal(schemaErr)
		}
		var other choiceSchema
		if err = json.Unmarshal(raw, &other); err != nil {
			t.Fatal(err)
		}
		_, plans := other.Properties["plan"]
		_, assures := other.Properties["assure"]
		_, until := other.Properties["wait"].Properties["until"]
		if plans || assures || until {
			t.Errorf("role %q is offered what only a Shipper does", role)
		}
	}
}

// nested returns every object below a schema by its path. An array's path is that of its elements.
func nested(schema map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	properties, _ := schema["properties"].(map[string]any)
	for name, value := range properties {
		child, _ := value.(map[string]any)
		if items, ok := child["items"].(map[string]any); ok {
			child = items
		}
		if child["type"] != "object" {
			continue
		}
		out[name] = child
		for path, deeper := range nested(child) {
			out[name+"."+path] = deeper
		}
	}
	return out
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
