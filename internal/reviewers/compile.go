package reviewers

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/roles"
)

// agentPrefix starts the name of the inline agent a model reviewer runs under.
const agentPrefix = "orrery-reviewer-"

// Role is the model reviewer's inline role. A named reviewer has no inline role: its step resolves the name
// in the registry and carries any reviewer prompt in the step brief.
func (r Reviewer) Role() roles.Role {
	if r.Model == "" {
		return roles.Role{}
	}
	return roles.Role{
		Name:        r.AgentName(),
		Description: "orrery reviewer " + r.Name,
		Harness:     cmp.Or(r.Harness, roles.HarnessClaude),
		Model:       r.Model,
		Effort:      r.Effort,
		Prompt:      r.Prompt,
		Allow:       slices.Clone(r.Tools),
	}
}

// AgentName is the reviewer's named role or the name of its inline role.
func (r Reviewer) AgentName() string {
	if r.Agent != "" {
		return r.Agent
	}
	return agentPrefix + r.Name
}

// Agents returns the inline definition stored with the step. Only Claude receives --agents and needs
// StructuredOutput added to an explicit tool list. Codex receives the schema separately from the policy.
func (r Reviewer) Agents() (string, error) {
	role := r.Role()
	if role.Name == "" {
		return "", nil
	}
	if role.Harness == roles.HarnessCodex {
		encoded, err := json.Marshal(map[string]roles.Inline{role.Name: role.Inline()})
		if err != nil {
			return "", fmt.Errorf("encode reviewer %s: %w", r.Name, err)
		}
		return string(encoded), nil
	}
	_, agents, err := session.StepAgents(role, true)
	if err != nil {
		return "", fmt.Errorf("render reviewer %s: %w", r.Name, err)
	}
	return agents, nil
}

// Gate is the agent gate that checks the reviewer: its name, the agent it runs, its limit, and its assertions, the
// musts first and then the must_nots, each in its listed order.
func (r Reviewer) Gate() gates.Gate {
	assertions := make([]gates.Assertion, 0, len(r.Must)+len(r.MustNot))
	for _, text := range r.Must {
		assertions = append(assertions, gates.Assertion{Text: text, Kind: gates.KindMust})
	}
	for _, text := range r.MustNot {
		assertions = append(assertions, gates.Assertion{Text: text, Kind: gates.KindMustNot})
	}
	return gates.Gate{
		Name:       r.Name,
		Agent:      r.AgentName(),
		Limit:      time.Duration(r.Limit) * time.Second,
		Assertions: assertions,
	}
}
