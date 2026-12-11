package stepmcp

import (
	"encoding/json"
	"testing"
)

// TestSteelmanStandaloneToolPassesContract checks that design_steelman's input schema lists contract, and that a call
// naming a contract sends it in SteelmanRequest.contract, with fresh set or with a delta.
func TestSteelmanStandaloneToolPassesContract(t *testing.T) {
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
		t.Fatal("design_steelman's schema does not name contract")
	}

	callTool(t, tools, "design_steelman", `{"design":"design-1","contract":"contract-b","fresh":true}`)
	if got := fake.last(t); got.GetContract() != "contract-b" || !got.GetFresh() {
		t.Fatalf("Steelman request = %v, want contract-b with fresh set", got)
	}

	callTool(t, tools, "design_steelman", `{"design":"design-1","contract":"contract-a","delta":"R1 changed."}`)
	if got := fake.last(t); got.GetContract() != "contract-a" || got.GetDelta() != "R1 changed." {
		t.Fatalf("Steelman request = %v, want contract-a with its delta", got)
	}
}
