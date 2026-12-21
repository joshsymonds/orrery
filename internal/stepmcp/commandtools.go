package stepmcp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const commandNext = "next"

// WithCommands connects both MCP servers to the session's command service.
func WithCommands(client enginev1connect.CommandsClient) Option {
	return func(o *serverOptions) { o.commands = client }
}

type commandArgs struct {
	Related [][]string `json:"related,omitempty" jsonschema:"Writers may propose exact future argv lists in order for Warden review on the first command only. Submit each separately without related after the previous command exits. Stay in this turn at the worktree root with the same limit and all four estimates. Omit for proofs or secrets."`
	Argv    []string   `json:"argv"              jsonschema:"Executable and arguments. Use paths relative to the checkout for project tools in argv and related. Use bash -c for pipelines."`
	Dir     string     `json:"dir"               jsonschema:"Absolute working directory on this session's host."`
	Limit   int64      `json:"limit"             jsonschema:"Positive runtime limit in seconds excluding admission."`
	Cores   *float64   `json:"cores,omitempty"   jsonschema:"Estimated CPU cores."`
	Memory  *int64     `json:"memory,omitempty"  jsonschema:"Estimated peak RAM bytes."`
	Gpus    *int64     `json:"gpus,omitempty"    jsonschema:"Estimated GPU devices."`
	Vram    *int64     `json:"vram,omitempty"    jsonschema:"Estimated VRAM bytes."`
}

func commandTools(client enginev1connect.CommandsClient) ([]Tool, error) {
	start, err := argumentSchema[commandArgs](nil)
	if err != nil {
		return nil, err
	}
	id, err := argumentSchema[idArgs](nil)
	if err != nil {
		return nil, err
	}
	result, err := argumentSchema[commandResultArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name:        "command_start",
			Step:        true,
			InputSchema: start,
			Description: "Schedule permitted builds, suites and substantial or uncertain loads once unless the owner explicitly authorizes direct execution. Use the shell for lightweight queries when permitted. Placement may vary. Estimates do not cap usage. Returns an id. Continue independent work or call command_wait.",
			Handler:     startCommand(client),
		},
		{
			Name:        "command_wait",
			Step:        true,
			InputSchema: id,
			Description: "Block on your command until it ends. Returns status immediately if already ended. Canceling the wait leaves the command running.",
			Handler:     readCommand(client, true),
		},
		{
			Name:        "command_result",
			Step:        true,
			InputSchema: result,
			Description: "Read your command's status, retained output and physical attempt accounting after command_end or command_wait. Returns immediately. Do not poll.",
			Handler:     readCommand(client, false),
		},
	}, nil
}

func startCommand(client enginev1connect.CommandsClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if client == nil {
			return toolFailure(errors.New("command service unavailable")), nil
		}
		var a commandArgs
		if err := json.Unmarshal(call.Arguments, &a, json.RejectUnknownMembers(true)); err != nil {
			return ToolResult{}, errors.New("invalid command arguments")
		}
		req := &v1.RunCommandRequest{Argv: a.Argv, Dir: a.Dir, Limit: a.Limit}
		if a.Cores != nil || a.Memory != nil || a.Gpus != nil || a.Vram != nil {
			req.Estimate = fleet.Dimensions{
				CPUCores:  a.Cores,
				RAMBytes:  a.Memory,
				GPUCount:  a.Gpus,
				VRAMBytes: a.Vram,
			}.Wire()
			if !fleet.ValidSubmission(req.Estimate) {
				return ToolResult{}, errors.New("invalid resource estimate")
			}
		}
		start := connect.NewRequest(&v1.StartCommandRequest{Run: req})
		if len(a.Related) > 0 {
			value, err := protocol.EncodeRelated(a.Related)
			if err != nil {
				return ToolResult{}, fmt.Errorf("encode related commands: %w", err)
			}
			start.Header().Set(protocol.HeaderCommandRelated, value)
		}
		resp, err := client.StartCommand(ctx, start)
		if err != nil {
			return toolFailure(err), nil
		}
		return textResult(
			map[string]string{
				"id":        resp.Msg.GetId(),
				commandNext: "Continue independent work until command_end or block with command_wait. Read command_result for output. Do not duplicate an active request. Reconcile uncertain execution first.",
			},
		)
	}
}

type commandResultArgs struct {
	ID     string `json:"id"`
	Offset *int64 `json:"offset,omitempty" jsonschema:"Absolute byte offset in both streams. Defaults to the last page."`
}

func readCommand(client enginev1connect.CommandsClient, wait bool) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if client == nil {
			return toolFailure(errors.New("command service unavailable")), nil
		}
		var a commandResultArgs
		if err := json.Unmarshal(call.Arguments, &a, json.RejectUnknownMembers(true)); err != nil {
			return ToolResult{}, fmt.Errorf("decode command read: %w", err)
		}
		if a.ID == "" || a.Offset != nil && (wait || *a.Offset < 0) {
			return ToolResult{}, errors.New("expected command id and optional nonnegative result offset")
		}
		resp, err := client.ReadCommand(
			ctx,
			connect.NewRequest(&v1.ReadCommandRequest{Id: a.ID, Wait: wait, Offset: a.Offset}),
		)
		if err != nil {
			return toolFailure(err), nil
		}
		if wait {
			return textResult(
				map[string]any{
					"id":        resp.Msg.GetId(),
					"state":     resp.Msg.GetState(),
					"exit":      resp.Msg.Exit,
					"reason":    resp.Msg.GetReason(),
					commandNext: "Use command_result for output.",
				},
			)
		}
		return protoResult(resp.Msg)
	}
}
