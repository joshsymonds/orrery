package enginehost

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/engine/codex"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/roles"
)

// ListStepModels reads the same files as a launch, even when MCP runs on another node.
func (s *stepService) ListStepModels(
	_ context.Context,
	req *connect.Request[v1.ListStepModelsRequest],
) (*connect.Response[v1.ListStepModelsResponse], error) {
	if err := s.ready(req.Header().Get(protocol.HeaderSession)); err != nil {
		return nil, err
	}
	routing, err := roles.LoadRouting(s.getenv)
	if err != nil {
		return nil, errors.Join(
			connect.NewError(connect.CodeFailedPrecondition, errors.New("check controller routing.toml")),
		)
	}
	result := &v1.ListStepModelsResponse{CodexModels: []string{codex.SolDaybreak}}
	file, err := roles.Read(s.getenv)
	if err != nil {
		result.AgentsUnavailable = "check controller role-definitions.toml"
	} else {
		result.Agents = stepAgents(file, routing)
	}
	return connect.NewResponse(result), nil
}

func stepAgents(file roles.File, routing roles.Routing) []*v1.StepAgent {
	var agents []*v1.StepAgent
	for _, name := range file.Names() {
		r := file.Roles[name]
		h, model, routeErr := routeStep(routing, r.Harness, r.Model, false)
		if routeErr != nil {
			continue
		}
		agents = append(agents, &v1.StepAgent{Agent: name, Harness: h, Model: model, Effort: r.Effort})
	}
	return agents
}

// A role that can no longer launch must not prevent readoption of an existing holder.
var errImplicitDaybreak = fmt.Errorf(
	"%w for Daybreak, specify harness codex and model %s explicitly",
	roles.ErrNoRole,
	codex.SolDaybreak,
)

// Only an explicit inline selection may enable Daybreak. Preserve it across routing changes on respawn.
func routeStep(routing roles.Routing, harness, model string, inline bool) (string, string, error) {
	if solDaybreak(harness, model) {
		if inline {
			return harness, model, nil
		}
		return "", "", errImplicitDaybreak
	}
	h, m, err := routing.Route(harness, model)
	if solDaybreak(h, m) {
		return "", "", errImplicitDaybreak
	}
	return h, m, errors.Join(err)
}
