package stepmcp

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/goal"
)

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
		"goal_set":     "Establish an explicit owner Goal. Quote ownerInstruction verbatim. Duration is elapsed wall time (2h), deadline RFC3339. Token budget includes cached input and output. Use a stable operationId.",
		"goal_update":  "Report progress, complete with evidence, waiting with dependency step ID or blocked with reason. Supply operationId.",
		"goal_control": "Pause, resume, cancel or extend by action and operationId. Quote a new ownerInstruction verbatim for your session.",
		"goal_get":     "Inspect current Goal and history by session.",
		"goal_list":    "List visible Goals.",
	} {
		tools = append(tools, Tool{Name: name, Description: description, InputSchema: schema, Step: true, Handler: func(ctx context.Context, call Call) (ToolResult, error) {
			response, e := set.goals.ApplyGoal(ctx, connect.NewRequest(&v1.ApplyGoalRequest{Tool: name, Arguments: string(call.Arguments)}))
			if e != nil {
				return toolFailure(fmt.Errorf("%s: %w", name, e)), nil
			}
			return deliveryResult(response.Msg.Result, nil)
		}})
	}
	return tools, nil
}
