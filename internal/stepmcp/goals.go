package stepmcp

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/goal"
)

const controlGoalTool = "goal_control"
const startStepTool = "step_start"

// WithGoals enables the native Goal tools.
func WithGoals(client enginev1connect.GoalsClient) Option {
	return func(s *serverOptions) { s.goals = client }
}

func goalTools(set serverOptions) ([]Tool, error) {
	if set.goals == nil {
		return nil, nil
	}
	schema, err := argumentSchema[goal.Command](nil)
	if err != nil {
		return nil, err
	}
	var tools []Tool
	for name, description := range map[string]string{
		"goal_set":      "Establish an explicit owner Goal. Quote ownerInstruction verbatim. Duration is elapsed wall time (2h), deadline RFC3339. Token budget includes cached input and output. Use a stable operationId.",
		"goal_update":   "Report progress, complete with evidence or blocked with reason. For waiting choose reconsiderAt (RFC3339) and optionally wakeId or dependency step ID. Supply operationId.",
		controlGoalTool: "Pause, resume, cancel or extend by action and operationId. Quote a new ownerInstruction verbatim for your session.",
		"goal_get":      "Inspect current Goal and history by session.",
		"goal_list":     "List visible Goals.",
	} {
		tools = append(
			tools,
			Tool{
				Name:        name,
				Description: description,
				InputSchema: schema,
				Step:        true,
				Handler:     goalHandler(set, name),
			},
		)
	}
	return tools, nil
}

func goalHandler(set serverOptions, name string) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		response, e := set.goals.ApplyGoal(
			ctx,
			connect.NewRequest(&v1.ApplyGoalRequest{Tool: name, Arguments: string(call.Arguments)}),
		)
		if e != nil {
			return toolFailure(fmt.Errorf("%s: %w", name, e)), nil
		}
		return deliveryResult(response.Msg.Result, nil)
	}
}

// WithInvestigations lets the Director commission bounded read-only investigations.
func WithInvestigations(steps enginev1connect.StepsClient) Option {
	return func(s *serverOptions) { s.investigations = steps }
}

func directorGoals(set serverOptions) ([]Tool, error) {
	if set.investigations == nil {
		return nil, nil
	}
	steps, err := stepTools(set.investigations, set.clock)
	if err != nil {
		return nil, err
	}
	reports, err := goalTools(set)
	if err != nil {
		return nil, err
	}
	var tools []Tool
	for _, tool := range steps {
		if tool.Name == startStepTool {
			tool.Description = "Commission a bounded read-only investigation within this Design. Supply goal with duration or deadline."
			tools = append(tools, tool)
		}
	}
	for _, tool := range reports {
		if tool.Name == "goal_get" || tool.Name == "goal_list" || tool.Name == controlGoalTool {
			tools = append(tools, tool)
		}
	}
	return tools, nil
}
