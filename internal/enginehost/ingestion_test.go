package enginehost

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gates"
)

func TestOfferedSchemaClosesUpkeepAndPreservesIDs(t *testing.T) {
	t.Parallel()
	schema := `{"type":"object","additionalProperties":false,"required":["status","id"],
		"properties":{"status":{"type":"string"},"id":{"type":"integer","enum":[9007199254740993]}}}`
	for _, original := range []string{schema, memberSchema, gates.VerdictSchema} {
		offered, err := offeredSchema(original, "change", true)
		if err != nil {
			t.Fatal(err)
		}
		if original == schema && !strings.Contains(offered, "9007199254740993") {
			t.Error("upkeep changed the allowed numeric ID")
		}
		root, err := schemaCompile(offered)
		if err != nil {
			t.Fatal(err)
		}
		upkeep, _ := schemaProperty(root, upkeepKey)
		items, _ := upkeep["items"].(map[string]any)
		if items["additionalProperties"] != false {
			t.Error("open upkeep items disqualify the step from strict structured output")
		}
	}
	if err := validateReturn(schema, []byte(`{"status":"done","id":9007199254740992}`)); err == nil ||
		!strings.Contains(err.Error(), "$.id") {
		t.Errorf("adjacent unoffered ID passed the enum check: %v", err)
	}
}

func TestStepReturnRejectsAmbiguousValues(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"1.0", "1e0", "9007199254740992.1", "9223372036854775808"} {
		raw := strings.Replace(memberWait, "[1]", "["+bad+"]", 1)
		err := validateReturn(memberSchema, []byte(raw))
		if err == nil || !strings.Contains(err.Error(), "$.decisions[0].rows[0]") {
			t.Errorf("row %s cannot decode as an integer, got %v", bad, err)
		}
	}
	raw := strings.Replace(memberWait, `"place":0`, `"place":1,"place":0`, 1)
	if err := validateReturn(memberSchema, []byte(raw)); err == nil || !strings.Contains(err.Error(), "place") {
		t.Errorf("duplicate placement did not name the field: %v", err)
	}
	if err := validateReturn(memberSchema, []byte(memberWait+" {}")); err == nil {
		t.Error("accepted trailing data")
	}
}
