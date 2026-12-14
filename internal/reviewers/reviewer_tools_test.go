package reviewers

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestDefaultReviewerToolsCompiled asserts each Claude reviewer's compiled agent runs under exactly Read, Bash and
// StructuredOutput: the tools the defaults name, with StructuredOutput added because a review step returns its verdict
// through it. Grep and Glob are absent from the list.
func TestDefaultReviewerToolsCompiled(t *testing.T) {
	t.Parallel()
	want := []string{"Read", "Bash", "StructuredOutput"}
	for _, r := range mergedDefaults(t) {
		agents, err := r.Agents()
		if err != nil {
			t.Fatalf("%s: Agents: %v", r.Name, err)
		}
		var decoded map[string]struct {
			Model  string   `json:"model"`
			Effort string   `json:"effort"`
			Prompt string   `json:"prompt"`
			Tools  []string `json:"tools"`
		}
		if err := json.Unmarshal([]byte(agents), &decoded); err != nil {
			t.Fatalf("%s: Agents() = %q is not JSON: %v", r.Name, agents, err)
		}
		agent := r.Gate().Agent
		def, ok := decoded[agent]
		if !ok {
			t.Fatalf("%s: Agents() has no gate agent %q", r.Name, agent)
		}
		if def.Model != r.Model || def.Effort != r.Effort || def.Prompt != r.Prompt {
			t.Errorf("%s: gate definition does not match the reviewer's model, effort and prompt: %s", r.Name, agents)
		}
		if r.Harness == "codex" {
			if def.Tools != nil {
				t.Errorf("%s: unexpected Claude tools", r.Name)
			}
			continue
		}
		if !slices.Equal(def.Tools, want) {
			t.Errorf("%s: compiled tools = %q, want %q", r.Name, def.Tools, want)
		}
	}
}
