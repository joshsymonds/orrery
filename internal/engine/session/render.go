package session

import (
	"errors"

	"github.com/joshsymonds/orrery/internal/roles"
)

// errRenderNotImplemented is returned by the rendering functions whose bodies are not written yet.
var errRenderNotImplemented = errors.New("session: role rendering not implemented")

// StepAgents returns the --agent name and the --agents JSON a step runs role under: agent is the claude agent the step
// names, and agents the JSON object of inline agent definitions that defines it. schema reports whether the step returns
// its result through a JSON schema, which needs the role's tools to include StructuredOutput.
func StepAgents(_ roles.Role, _ bool) (agent, agents string, err error) {
	return "", "", errRenderNotImplemented
}

// DirectorConfig returns cfg with the options role gives a Director session: the role's effort, prompt and tools are
// set on it, and startModel is the model the Director starts with.
func DirectorConfig(_ Config, _ roles.Role, _ string) Config {
	return Config{}
}
