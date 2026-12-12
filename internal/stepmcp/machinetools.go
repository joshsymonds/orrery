package stepmcp

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// machineUnavailableText is the text of the tool error every machine tool answers with when there is no Machines
// client.
const machineUnavailableText = "orrery machine reads are unavailable: there is no orreryd connection"

// machineNowArgs is the arguments of machine_now, described for its input schema. The handler decodes the arguments
// with protojson, which refuses an unknown key, so the struct is never decoded into.
type machineNowArgs struct {
	Machine string `json:"machine" jsonschema:"the machine to read: the name of a heard host, or of a class's instance"`
}

// machineHistoryArgs is the arguments of machine_history, described for its input schema as machineNowArgs is.
type machineHistoryArgs struct {
	Machine string `json:"machine"            jsonschema:"the machine to read: the name of a heard host, or of a class's instance"`
	Minutes int64  `json:"minutes,omitempty"  jsonschema:"the window's length in minutes, counted back from now; used when fromMs and toMs are not given"`
	FromMs  int64  `json:"fromMs,omitempty"   jsonschema:"the window's start in unix milliseconds; 0 to count back from toMs or from now"`
	ToMs    int64  `json:"toMs,omitempty"     jsonschema:"the window's end in unix milliseconds; 0 for now"`
}

// commandMetricsArgs is the arguments of command_metrics, described for its input schema as machineNowArgs is.
type commandMetricsArgs struct {
	Grant   string   `json:"grant,omitempty"   jsonschema:"the grant whose command is read; empty to read the command by argv and project instead"`
	Argv    []string `json:"argv,omitempty"    jsonschema:"the argv of the command read; used with project when grant is empty"`
	Project string   `json:"project,omitempty" jsonschema:"the project the command runs in; used with argv when grant is empty"`
	Count   int64    `json:"count,omitempty"   jsonschema:"the most runs to list, newest first"`
}

// machineTools returns the machine tools, each calling machines. A nil machines answers each call with a tool error.
func machineTools(machines enginev1connect.MachinesClient) ([]Tool, error) {
	nowInput, err := argumentSchema[machineNowArgs](nil)
	if err != nil {
		return nil, err
	}
	historyInput, err := argumentSchema[machineHistoryArgs](nil)
	if err != nil {
		return nil, err
	}
	metricsInput, err := argumentSchema[commandMetricsArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name: "machine_now",
			Step: true,
			Description: "How a machine is doing now, by its name: a heard host's, or a class's instance's. It returns " +
				"the machine's class and size, its readings with their age when it has any, and the granted runs on it, " +
				"each with its pulse when it has one; the pulse holds the run's processes. A class's instance has no " +
				"readings yet, so no_readings says why.",
			InputSchema: nowInput,
			Handler:     machineNowHandler(machines),
		},
		{
			Name: "machine_history",
			Step: true,
			Description: "How a machine has done over a window: its readings in buckets, oldest first, each with the " +
				"low, mean and high of the CPUs in use, the memory in use and the cores the granted runs keep busy; and " +
				"the granted runs that loaded it in the window, each with the machine's load when it started and ended. " +
				"The window is the last minutes from now, or the span from fromMs to toMs in unix milliseconds. note " +
				"says what the history could not show.",
			InputSchema: historyInput,
			Handler:     machineHistoryHandler(machines),
		},
		{
			Name: "command_metrics",
			Step: true,
			Description: "How a command has run in a project, by grant, or by argv and project when no grant is given: " +
				"its newest runs, up to count, newest first, each with how it ended, its exit, the resources it used and " +
				"the machine's load; and the rulings made on the grants of those runs, newest first.",
			InputSchema: metricsInput,
			Handler:     commandMetricsHandler(machines),
		},
	}, nil
}

// machineUnavailable is the tool error of a machine tool with no Machines client.
func machineUnavailable() ToolResult {
	return toolFailure(errors.New(machineUnavailableText))
}

// machineNowHandler answers machine_now with the MachineNow answer for the machine it names.
func machineNowHandler(machines enginev1connect.MachinesClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if machines == nil {
			return machineUnavailable(), nil
		}
		var req v1.MachineNowRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		now, err := machines.MachineNow(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(now.Msg)
	}
}

// machineHistoryHandler answers machine_history with the MachineHistory answer for the machine and window it names.
func machineHistoryHandler(machines enginev1connect.MachinesClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if machines == nil {
			return machineUnavailable(), nil
		}
		var req v1.MachineHistoryRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		history, err := machines.MachineHistory(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(history.Msg)
	}
}

// commandMetricsHandler answers command_metrics with the CommandMetrics answer for the command it names.
func commandMetricsHandler(machines enginev1connect.MachinesClient) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if machines == nil {
			return machineUnavailable(), nil
		}
		var req v1.CommandMetricsRequest
		if err := decodeProto(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		metrics, err := machines.CommandMetrics(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(metrics.Msg)
	}
}
