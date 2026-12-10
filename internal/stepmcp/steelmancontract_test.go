package stepmcp

import (
	"encoding/json"
	"testing"
)

// TestDesignSteelmanToolForwardsContract checks that design_steelman's input schema names the contract a pass tests, and
// that the call forwards the contract it names to Steelman, so a design of more than one contract or draft is
// steelmanned on the one the call names.
func TestDesignSteelmanToolForwardsContract(t *testing.T) {
	t.Parallel()
	fake := &steelmanFake{}
	tools, err := stageTools(fake)
	if err != nil {
		t.Fatalf("stageTools: %v", err)
	}
	var steelman Tool
	for _, tool := range tools {
		if tool.Name == "design_steelman" {
			steelman = tool
		}
	}
	if steelman.Name == "" {
		t.Fatal("stage tools hold no design_steelman")
	}

	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(steelman.InputSchema, &schema); err != nil {
		t.Fatalf("decode design_steelman's schema: %v", err)
	}
	if _, ok := schema.Properties["contract"]; !ok {
		t.Error("design_steelman's schema does not name contract")
	}

	callTool(t, tools, "design_steelman", `{"design":"design-1","contract":"contract-b"}`)
	if got := fake.last(t); got.GetDesign() != "design-1" || got.GetContract() != "contract-b" {
		t.Fatalf("Steelman request = %v, want design-1 on contract-b", got)
	}
}
