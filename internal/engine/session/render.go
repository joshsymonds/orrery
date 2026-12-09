package session

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/joshsymonds/orrery/internal/roles"
)

// structuredOutputTool is the tool claude returns a --json-schema result through. A step that returns its result through a
// schema needs it in its role's tools, or the step ends with no return value.
const structuredOutputTool = "StructuredOutput"

// StepAgents returns the --agent name and the --agents JSON a step runs role under: agent is the claude agent the step
// names, and agents the JSON object of inline agent definitions that defines it. schema reports whether the step returns
// its result through a JSON schema, which needs the role's tools to include StructuredOutput. A role whose harness is not
// claude is an error.
func StepAgents(role roles.Role, schema bool) (agent, agents string, err error) {
	if role.Harness != roles.HarnessClaude {
		return "", "", fmt.Errorf("session role %s: harness %q is not %s", role.Name, role.Harness, roles.HarnessClaude)
	}
	description := role.Description
	if description == "" {
		description = "orrery role " + role.Name
	}
	def := map[string]any{
		"description": description,
		"prompt":      role.Prompt,
	}
	if role.Model != "" {
		def["model"] = role.Model
	}
	if role.Effort != "" {
		def["effort"] = role.Effort
	}
	if role.Allow != nil {
		tools := append([]string{}, role.Allow...)
		if schema && !slices.Contains(tools, structuredOutputTool) {
			tools = append(tools, structuredOutputTool)
		}
		def["tools"] = tools
	}
	if len(role.Deny) > 0 {
		def["disallowedTools"] = append([]string{}, role.Deny...)
	}
	out, err := json.Marshal(map[string]map[string]any{role.Name: def})
	if err != nil {
		return "", "", fmt.Errorf("encode agent %s: %w", role.Name, err)
	}
	return role.Name, string(out), nil
}

// DirectorConfig returns cfg with the options role gives a Director session: the role's effort, prompt and tools are
// set on it, and startModel is the model the Director starts with. The model is startModel when it is set, else the
// role's model.
func DirectorConfig(cfg Config, role roles.Role, startModel string) Config {
	cfg.Model = role.Model
	if startModel != "" {
		cfg.Model = startModel
	}
	cfg.Effort = role.Effort
	cfg.AppendSystemPrompt = role.Prompt
	cfg.Tools = role.Allow
	cfg.DisallowedTools = role.Deny
	return cfg
}
