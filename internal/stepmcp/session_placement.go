package stepmcp

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// WithPlacement exposes history to held conversations and moves to the owner.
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
	if s.held {
		history, e := requestSchema(&v1.SessionHistoryRequest{}, "")
		if e != nil {
			return nil, e
		}
		return append(
			tools,
			Tool{
				Name:        "session_history",
				Description: "Read count prior events of this conversation newest first. Pass before with the last seq for older history.",
				InputSchema: history,
				Handler: func(ctx context.Context, call Call) (ToolResult, error) {
					return deliveryResult(CallDelivery(ctx, s.clock, c.SessionHistory, call.Arguments, nil))
				},
			},
		), nil
	}
	move, err := requestSchema(&v1.MoveRequest{}, "")
	if err != nil {
		return nil, err
	}
	return append(
		tools,
		Tool{
			Name:        "session_move",
			Description: "Owner only. Move id to host with optional harness and model. Supply a stable operation and the inspected expectedGeneration.",
			InputSchema: move,
			Handler: func(ctx context.Context, call Call) (ToolResult, error) {
				return deliveryResult(CallDelivery(ctx, s.clock, c.Move, call.Arguments, nil))
			},
		},
	), nil
}
