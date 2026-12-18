package stepmcp

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// machineUnavailableText is the text of the tool error every machine tool answers with when there is no Machines
// client.
const machineUnavailableText = "orrery machine reads are unavailable: there is no orreryd connection"

// machineNowArgs is the arguments of machine_now, described for its input schema. The handler decodes the arguments
// with protojson, which refuses an unknown key, so the struct is never decoded into.
type machineNowArgs struct {
	Machine string         `json:"machine"           jsonschema:"the machine to read: the name of a heard host, or of a class's instance"`
	Page    signalPageArgs `json:"page,omitempty"`
	Request string         `json:"request,omitempty" jsonschema:"request id"`
	Grant   string         `json:"grant,omitempty"   jsonschema:"grant id"`
	Part    string         `json:"part,omitempty"    jsonschema:"detail section to read"`
}

// machineHistoryArgs is the arguments of machine_history, described for its input schema as machineNowArgs is.
type machineHistoryArgs struct {
	Machine string         `json:"machine"           jsonschema:"the machine to read: the name of a heard host, or of a class's instance"`
	Minutes int64          `json:"minutes,omitempty" jsonschema:"the window's length in minutes, counted back from now; used when fromMs and toMs are not given"`
	FromMs  int64          `json:"fromMs,omitempty"  jsonschema:"the window's start in unix milliseconds; 0 to count back from toMs or from now"`
	ToMs    int64          `json:"toMs,omitempty"    jsonschema:"the window's end in unix milliseconds; 0 for now"`
	Page    signalPageArgs `json:"page,omitempty"`
	Request string         `json:"request,omitempty" jsonschema:"request id"`
	Grant   string         `json:"grant,omitempty"   jsonschema:"grant id"`
	Part    string         `json:"part,omitempty"    jsonschema:"detail section to read"`
	Signals []string       `json:"signals,omitempty" jsonschema:"metric paths to include"`
}

// commandMetricsArgs is the arguments of command_metrics, described for its input schema as machineNowArgs is.
type commandMetricsArgs struct {
	Grant   string         `json:"grant,omitempty"   jsonschema:"the grant whose command is read; empty to read the command by argv and project instead"`
	Argv    []string       `json:"argv,omitempty"    jsonschema:"the argv of the command read; used with project when grant is empty"`
	Project string         `json:"project,omitempty" jsonschema:"the project the command runs in; used with argv when grant is empty"`
	Count   int64          `json:"count,omitempty"   jsonschema:"the most runs to list, newest first"`
	Page    signalPageArgs `json:"page,omitempty"`
	Request string         `json:"request,omitempty" jsonschema:"request id"`
	Part    string         `json:"part,omitempty"    jsonschema:"detail section to read"`
}

type signalPageArgs struct {
	Snapshot string `json:"snapshot,omitempty" jsonschema:"snapshot returned by the first page"`
	Cursor   string `json:"cursor,omitempty"   jsonschema:"nextCursor for the same snapshot and filters"`
	Limit    int64  `json:"limit,omitempty"    jsonschema:"maximum rows"`
}

type wardenBoardArgs struct {
	Page    signalPageArgs `json:"page,omitempty"`
	Request string         `json:"request,omitempty" jsonschema:"request id"`
	Grant   string         `json:"grant,omitempty"   jsonschema:"grant id"`
	Part    string         `json:"part,omitempty"    jsonschema:"detail section to read"`
	Key     string         `json:"key,omitempty"     jsonschema:"detail key from the board"`
	Machine string         `json:"machine,omitempty" jsonschema:"machine name"`
}

type runEstimatesArgs struct {
	FromMs      *int64         `json:"fromMs,omitempty"      jsonschema:"Command window start in Unix milliseconds, inclusive"`
	ToMs        *int64         `json:"toMs,omitempty"        jsonschema:"Command window end in Unix milliseconds, exclusive"`
	Machine     string         `json:"machine,omitempty"     jsonschema:"Optional machine for a command window"`
	Page        signalPageArgs `json:"page,omitempty"`
	Request     string         `json:"request,omitempty"     jsonschema:"request id"`
	Grant       string         `json:"grant,omitempty"       jsonschema:"grant id"`
	Project     string         `json:"project,omitempty"     jsonschema:"authorized project filter"`
	Workload    string         `json:"workload,omitempty"    jsonschema:"workload identity"`
	Environment string         `json:"environment,omitempty" jsonschema:"environment identity"`
	Scope       string         `json:"scope,omitempty"       jsonschema:"self or project for history, self or authorized fleet for command windows"`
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
	board, err := argumentSchema[wardenBoardArgs](nil)
	if err != nil {
		return nil, err
	}
	estimates, err := argumentSchema[runEstimatesArgs](nil)
	if err != nil {
		return nil, err
	}
	return []Tool{
		{
			Name:        "warden_board",
			Step:        true,
			Description: "Page the authorized fleet snapshot by request, grant or machine. Read part=argv directly with request or grant. Use part and key for guidance, ruling or dump.",
			InputSchema: board,
			Handler:     signalHandler(machines, enginev1connect.MachinesClient.WardenBoard),
		},
		{
			Name:        "run_estimates",
			Step:        true,
			Description: "Page authorized estimates and actuals. With fromMs and toMs, summarize whole command attempts and top CPU consumers once per physical attempt.",
			InputSchema: estimates,
			Handler:     signalHandler(machines, enginev1connect.MachinesClient.RunEstimates),
		},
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

// Malformed scalar values and unknown field names can themselves be secrets.
// Do not echo the protobuf decoder's input in a refusal.
func decodeSignal(raw []byte, msg proto.Message) error {
	if err := decodeProto(raw, msg); err != nil {
		return errors.New("decode arguments: invalid signal read")
	}
	return nil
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
		if err := decodeSignal(call.Arguments, &req); err != nil {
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
		if err := decodeSignal(call.Arguments, &req); err != nil {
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
		if err := decodeSignal(call.Arguments, &req); err != nil {
			return ToolResult{}, err
		}
		metrics, err := machines.CommandMetrics(ctx, connect.NewRequest(&req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(metrics.Msg)
	}
}

func signalHandler[Query, Reply any, Input interface {
	*Query
	proto.Message
}, Output interface {
	*Reply
	proto.Message
}](
	machines enginev1connect.MachinesClient,
	read func(enginev1connect.MachinesClient, context.Context, *connect.Request[Query]) (*connect.Response[Reply], error),
) ToolHandler {
	return func(ctx context.Context, call Call) (ToolResult, error) {
		if machines == nil {
			return machineUnavailable(), nil
		}
		req := new(Query)
		if err := decodeSignal(call.Arguments, Input(req)); err != nil {
			return ToolResult{}, err
		}
		res, err := read(machines, ctx, connect.NewRequest(req))
		if err != nil {
			return toolFailure(err), nil
		}
		return protoResult(Output(res.Msg))
	}
}
