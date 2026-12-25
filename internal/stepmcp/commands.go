package stepmcp

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// WithCommands enables durable commands for a conversation.
func WithCommands(client enginev1connect.CommandsClient) Option {
	return func(s *serverOptions) { s.runs = client }
}

func commandTools(set serverOptions) ([]Tool, error) {
	if set.runs == nil {
		return nil, nil
	}
	schema, err := requestSchema(&v1.RunCommandRequest{}, "")
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name:        "run_command",
			Description: "Run literal argv on an explicitly authorized host. Supply stable operationId, host and argv. Cross-host Git copies are disposable. Use operationId alone to retrieve, await or cancel.",
			InputSchema: schema,
			Handler: func(ctx context.Context, call Call) (ToolResult, error) {
				return deliveryResult(CallDelivery(ctx, set.clock, set.runs.RunCommand, call.Arguments, nil))
			},
		},
	}, nil
}
