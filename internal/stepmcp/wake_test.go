package stepmcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

func TestWakeTools(t *testing.T) {
	t.Parallel()
	table, err := NewTable(nil, WithPlacement(nil, true), WithGoals(newHeldDaemon()),
		WithCommands(struct{ enginev1connect.CommandsClient }{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, server := range []*Server{table.Server(), table.StepServer()} {
		instructions, names := servedToolsAndInstructions(t, server)
		if len(instructions) > maxInstructionsBytes || !strings.Contains(instructions, "wake_when") ||
			!strings.Contains(instructions, "reconsiderAt") {
			t.Errorf("wake instructions (%d bytes) %q", len(instructions), instructions)
		}
		for _, name := range []string{"wake_when", "wake_inspect", "wake_cancel"} {
			if !slices.Contains(names, name) {
				t.Errorf("missing %s in %v", name, names)
			}
		}
	}
	for _, name := range []string{"wake_when", "wake_inspect", "wake_cancel"} {
		tool, ok := table.Lookup(name)
		if !ok {
			continue
		}
		root := resolvedSchema(t, tool.InputSchema)
		if !closedTopLevel(root) || hasArrayType(root) {
			t.Errorf("invalid schema for %s", name)
		}
		var s choiceSchema
		if err := json.Unmarshal(tool.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(s.Required, "id") != (name != "wake_inspect") {
			t.Errorf("%s requires %v", name, s.Required)
		}
		if name == "wake_when" {
			modes, outcomes := s.Properties["mode"].Enum, s.Properties["outcome"].Enum
			slices.Sort(modes)
			slices.Sort(outcomes)
			if !slices.Equal(modes, []string{"all", "any"}) ||
				!slices.Equal(outcomes, []string{"blocked", "ended", "success"}) {
				t.Errorf("unexpected choices %s", tool.InputSchema)
			}
		} else if len(s.Properties) != 1 {
			t.Errorf("%s should only accept id, got %s", name, tool.InputSchema)
		}
	}
}
