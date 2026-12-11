package stepmcp

import (
	"encoding/json"
	"reflect"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// TestPromptSizeStepObjectCarriesRoleBytesAndSections checks that the step object orrery step status prints carries a
// step's role, the bytes of its prompt and its largest sections, each section as its name and bytes.
func TestPromptSizeStepObjectCarriesRoleBytesAndSections(t *testing.T) {
	t.Parallel()
	step := &v1.Step{
		Id:          "s1",
		Agent:       "claude",
		Role:        "invented-role",
		PromptBytes: 4096,
		PromptSections: []*v1.StepPromptSection{
			{Name: "invented-plan", Bytes: 3000},
			{Name: "invented-rules", Bytes: 900},
		},
	}
	text, err := StepObject(step)
	if err != nil {
		t.Fatalf("StepObject: %v", err)
	}
	got := decodeObject(t, string(text))
	if got["role"] != "invented-role" || got["promptBytes"] != float64(4096) {
		t.Errorf("StepObject role = %v, promptBytes = %v, want invented-role and 4096: %s",
			got["role"], got["promptBytes"], text)
	} else {
		t.Logf("StepObject role = %v, promptBytes = %v", got["role"], got["promptBytes"])
	}
	wantSections := []any{
		map[string]any{"name": "invented-plan", "bytes": float64(3000)},
		map[string]any{"name": "invented-rules", "bytes": float64(900)},
	}
	if !reflect.DeepEqual(got["promptSections"], wantSections) {
		t.Errorf("StepObject promptSections = %v, want %v", got["promptSections"], wantSections)
	} else {
		t.Logf("StepObject promptSections = %v", got["promptSections"])
	}
}

// TestPromptSizeStepObjectOmitsAnEmptyPromptSize checks that a step with no role, prompt bytes or sections has none of
// the three keys in its step object, so the object keeps its state-only shape.
func TestPromptSizeStepObjectOmitsAnEmptyPromptSize(t *testing.T) {
	t.Parallel()
	text, err := StepObject(&v1.Step{Id: "s2", Agent: "claude"})
	if err != nil {
		t.Fatalf("StepObject: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(text, &got); err != nil {
		t.Fatalf("StepObject %q is not a JSON object: %v", text, err)
	}
	for _, key := range []string{"role", "promptBytes", "promptSections"} {
		if _, ok := got[key]; ok {
			t.Errorf("StepObject carries %q for a step with none: %s", key, text)
		} else {
			t.Logf("StepObject omits %q for a step with none", key)
		}
	}
}
