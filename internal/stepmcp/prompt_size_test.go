package stepmcp

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestPromptSizeStepObjectCarriesRoleBytesAndSections checks that the step object returned by step_status carries a
// step's role, the bytes of its prompt and its largest sections, each section as its name and bytes.
func TestPromptSizeStepObjectCarriesRoleBytesAndSections(t *testing.T) {
	t.Parallel()
	row := store.StepRow{
		ID:          "s1",
		Agent:       "claude",
		Role:        "invented-role",
		PromptBytes: 4096,
		PromptSections: []store.PromptSection{
			{Name: "invented-plan", Bytes: 3000},
			{Name: "invented-rules", Bytes: 900},
		},
	}
	p := newPeer(t, startDaemon(t, &fakeSteps{row: row}))
	outcome := p.tool("step_status", `{"id":"s1"}`)
	if outcome.isError {
		t.Fatalf("step_status: %s", outcome.text)
	}
	got := decodeObject(t, outcome.text)
	if got["role"] != "invented-role" || got["promptBytes"] != float64(4096) {
		t.Errorf("StepObject role = %v, promptBytes = %v, want invented-role and 4096: %s",
			got["role"], got["promptBytes"], outcome.text)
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
	p := newPeer(t, startDaemon(t, &fakeSteps{row: store.StepRow{ID: "s2", Agent: "claude"}}))
	outcome := p.tool("step_status", `{"id":"s2"}`)
	if outcome.isError {
		t.Fatalf("step_status: %s", outcome.text)
	}
	got := decodeObject(t, outcome.text)
	for _, key := range []string{"role", "promptBytes", "promptSections"} {
		if _, ok := got[key]; ok {
			t.Errorf("StepObject carries %q for a step with none: %s", key, outcome.text)
		} else {
			t.Logf("StepObject omits %q for a step with none", key)
		}
	}
}
