package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// ErrUnknownTool is wrapped by the error Table.Call returns for a name that no tool of the table has. Such a call
// reaches no service.
var ErrUnknownTool = errors.New("unknown tool")

// ErrBadArguments identifies a call rejected before the handler because the arguments are not a JSON object.
var ErrBadArguments = errors.New("tool arguments must be a JSON object")

// Table is the set of tools orrery serves over MCP, each calling the service it was built with. Its servers serve the
// tools, and a caller that runs one without a connection calls it through Call. Its tools are in name order, the order
// tools/list lists them.
type Table struct {
	tools []Tool
	// instructions and stepInstructions are the texts Server and StepServer send in their initialize replies.
	instructions     string
	stepInstructions string
}

// NewTable returns the table of every tool the orrery MCP server serves: its step tools call steps, and the options set
// the service the cron tools call and the clock retries wait on. A tool name that two tools share is an error.
func NewTable(steps enginev1connect.StepsClient, opts ...Option) (*Table, error) {
	set := serverOptions{clock: rpcretry.SystemClock{}}
	for _, opt := range opts {
		opt(&set)
	}
	stepList, err := stepTools(steps, set.clock)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	cronList, err := cronTools(set.crons)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	conversation, err := conversationTools(set)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	goals, err := goalTools(set)
	if err != nil {
		return nil, err
	}
	wakes, err := wakeTools(set)
	if err != nil {
		return nil, err
	}
	runs, err := commandTools(set)
	if err != nil {
		return nil, err
	}
	placement, err := placementTools(set)
	if err != nil {
		return nil, err
	}
	schedules, err := scheduleTools(set)
	if err != nil {
		return nil, err
	}
	instructions := serverInstructions
	if len(runs) > 0 {
		instructions += commandInstructions + "\nFor Director evidence add designId and generation."
	}
	forStep := stepInstructions
	if len(wakes) > 0 {
		instructions += "\nSteps and async commands report back by default." + wakeInstructions
		forStep += wakeInstructions +
			"\nUse child steps or time here. Commands and Designs require a conversation. " +
			"While waiting, yield without a final structured return. A final return retires waits."
	}
	return sortedTable(
		slices.Concat(stepList, cronList, conversation, goals, wakes, runs, placement, schedules),
		instructions,
		forStep,
	)
}

// sortedTable returns the table of tools in name order, whose servers send instructions and stepInstructions.
func sortedTable(tools []Tool, instructions, stepInstructions string) (*Table, error) {
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if names[tool.Name] {
			return nil, fmt.Errorf("new orrery server: duplicate tool name %q", tool.Name)
		}
		names[tool.Name] = true
	}
	// The SDK lists a server's tools sorted by name, so the table keeps that order and every server it builds agrees.
	slices.SortFunc(tools, func(a, b Tool) int { return strings.Compare(a.Name, b.Name) })
	return &Table{tools: tools, instructions: instructions, stepInstructions: stepInstructions}, nil
}

// Tools returns the table's tools in the order tools/list lists them, which is by name.
func (table *Table) Tools() []Tool {
	return slices.Clone(table.tools)
}

// Lookup returns the tool named name and whether the table has one.
func (table *Table) Lookup(name string) (Tool, bool) {
	for _, tool := range table.tools {
		if tool.Name == name {
			return tool, true
		}
	}
	return Tool{}, false
}

// Call resolves name and runs Tool.Call. An unknown name returns an error wrapping ErrUnknownTool.
func (table *Table) Call(ctx context.Context, name string, args json.RawMessage) (ToolResult, error) {
	tool, ok := table.Lookup(name)
	if !ok {
		return ToolResult{}, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	return tool.Call(ctx, args)
}

// Call runs a resolved tool. Empty arguments mean {}. Other inputs must be JSON objects or the call
// returns an error wrapping ErrBadArguments. Handler errors become tool results as they do over MCP.
func (tool Tool) Call(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !isJSONObject(args) {
		return ToolResult{}, fmt.Errorf("%s: %w", tool.Name, ErrBadArguments)
	}
	result, err := tool.Handler(ctx, Call{Arguments: args})
	if err != nil {
		return toolFailure(err), nil
	}
	return result, nil
}

// Server returns the server that serves every tool of the table, with the table's instructions.
func (table *Table) Server() *Server {
	return &Server{tools: table.tools, instructions: table.instructions}
}

// StepServer returns the server a step session is served: the Step-marked tools of the table, in table order, with the
// table's step instructions.
func (table *Table) StepServer() *Server {
	tools := slices.DeleteFunc(slices.Clone(table.tools), func(tool Tool) bool { return !tool.Step })
	return &Server{tools: tools, instructions: table.stepInstructions}
}
