package stepmcp

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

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
