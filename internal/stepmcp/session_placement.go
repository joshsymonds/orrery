package stepmcp

import (
	"context"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
)

// WithPlacement exposes placement controls and a held conversation’s own history.
func WithPlacement(c enginev1connect.SessionPlacementClient, held bool) Option {
	return func(s *serverOptions) { s.placement = c; s.held = held }
}

func placementTools(s serverOptions) ([]Tool, error) {
	c := s.placement
	if c == nil {
		return nil, nil
	}
	inspect, err := requestSchema(&v1.InspectSessionRequest{}, "")
	if err != nil {
		return nil, err
	}
	tools := []Tool{
		{
			Name:        "session_inspect",
			Description: "Read actual and desired placement by id, including operation, generation and blocker.",
			InputSchema: inspect,
			Handler: func(ctx context.Context, call Call) (ToolResult, error) {
				return deliveryResult(CallDelivery(ctx, s.clock, c.InspectSession, call.Arguments, nil))
			},
		},
	}
	description := "Move id to host with optional harness and model. Supply a stable operation and the inspected expectedGeneration."
	var check func(*v1.MoveRequest) error
	if s.held {
		description += " Only this conversation. Cite the latest direct owner message verbatim in ownerInstruction."
		check = func(r *v1.MoveRequest) error {
			return requireString(instructionField, r.OwnerInstruction)
		}
		history, e := requestSchema(&v1.SessionHistoryRequest{}, "")
		if e != nil {
			return nil, e
		}
		tools = append(
			tools,
			Tool{
				Name:        "session_history",
				Description: "Read count prior events of this conversation newest first. Pass before with the last seq for older history.",
				InputSchema: history,
				Handler: func(ctx context.Context, call Call) (ToolResult, error) {
					return deliveryResult(CallDelivery(ctx, s.clock, c.SessionHistory, call.Arguments, nil))
				},
			},
		)
	}
	move, err := requestSchema(&v1.MoveRequest{}, "")
	if err != nil {
		return nil, err
	}
	return append(
		tools,
		Tool{
			Name:        "session_move",
			Description: description,
			InputSchema: move,
			Handler: func(ctx context.Context, call Call) (ToolResult, error) {
				return deliveryResult(CallDelivery(ctx, s.clock, c.Move, call.Arguments, check))
			},
		},
	), nil
}
