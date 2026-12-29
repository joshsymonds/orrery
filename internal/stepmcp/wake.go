package stepmcp

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/joshsymonds/orrery/internal/wake"
)

const (
	wakeWhen    = "wake_when"
	wakeInspect = "wake_inspect"
	wakeCancel  = "wake_cancel"
)

const wakeInstructions = `
To group results or schedule yourself once, use wake_when then yield. Wakes prompt you, grant no authority and need no owner attention.
With an active Goal add a future RFC3339 reconsiderAt to wait for the event or that time. Use wake_inspect for pending waits or pass id for the reason. wake_cancel stops only the wait.`

type inspectWakeArgs struct {
	ID string `json:"id,omitempty"`
}

func (set serverOptions) hasWakes() bool {
	return set.held && set.goals != nil
}

func wakeTools(set serverOptions) ([]Tool, error) {
	if !set.hasWakes() {
		return nil, nil
	}
	when, err := argumentSchema[wake.Request](func(root *jsonschema.Schema) {
		root.Properties["mode"].Enum = []any{"any", "all"}
		root.Properties["outcome"].Enum = []any{"ended", "success", "blocked"}
	})
	if err != nil {
		return nil, err
	}
	inspect, err := argumentSchema[inspectWakeArgs](nil)
	if err != nil {
		return nil, err
	}
	cancel, err := argumentSchema[idArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		wakeTool(
			set,
			wakeWhen,
			when,
			"Wake this session once on selected results, a time or a Design change. Combine alternatives in one request.",
		),
		wakeTool(set, wakeInspect, inspect, "List pending waits or give id for status, reason and result references."),
		wakeTool(set, wakeCancel, cancel, "Cancel a wait by id. Work continues and uncovered results return normally."),
	}, nil
}

// The CLI and MCP share the same closed argument shapes. The controller
// validates the conditions and authority against the authenticated session.
func wakeTool(set serverOptions, name string, schema json.RawMessage, description string) Tool {
	callGoal := goalHandler(set, name)
	return Tool{
		Name: name, Description: description, InputSchema: schema, Step: true,
		Handler: func(ctx context.Context, call Call) (ToolResult, error) {
			if err := checkWakeArgs(name, call.Arguments); err != nil {
				return ToolResult{}, err
			}
			return callGoal(ctx, call)
		},
	}
}

func checkWakeArgs(name string, raw json.RawMessage) error {
	if name == wakeInspect {
		return decodeArguments(raw, new(inspectWakeArgs))
	}
	if name == wakeWhen {
		var req wake.Request
		if err := decodeArguments(raw, &req); err != nil {
			return err
		}
		return requireString("id", strings.TrimSpace(req.ID))
	}
	var args idArgs
	if err := decodeArguments(raw, &args); err != nil {
		return err
	}
	return requireString("id", strings.TrimSpace(args.ID))
}
