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

// ErrBadArguments is wrapped by the error Table.Call returns for arguments that are not a JSON object. Such a call
// reaches no handler.
var ErrBadArguments = errors.New("tool arguments must be a JSON object")

// Table is the set of tools orrery serves over MCP, each calling the service it was built with. Its servers serve the
// tools, and a caller that runs one without a connection calls it through Call. Its tools are in name order, the order
// tools/list lists them.
type Table struct {
	tools []Tool
}

// NewTable returns the table of every tool the orrery MCP server serves: its step tools call steps, its epic tools call
// epics, its contract tools call contracts, its evidence tools call evidence, and the options set the other services.
// A tool name that two tools share is an error.
func NewTable(
	steps enginev1connect.StepsClient,
	epics enginev1connect.EpicsClient,
	contracts enginev1connect.ContractsClient,
	evidence enginev1connect.EvidenceClient,
	opts ...Option,
) (*Table, error) {
	set := serverOptions{clock: rpcretry.SystemClock{}}
	for _, opt := range opts {
		opt(&set)
	}
	return assembleTable(steps, epics, contracts, evidence, set, set.clock)
}

// newTable returns the table that newServer builds: its step tools call steps and time their retries on clock, and the
// other tools call the clients they are given.
func newTable(
	steps enginev1connect.StepsClient,
	epics enginev1connect.EpicsClient,
	contracts enginev1connect.ContractsClient,
	evidence enginev1connect.EvidenceClient,
	crons enginev1connect.CronsClient,
	designs enginev1connect.DesignsClient,
	stage enginev1connect.StageClient,
	clock rpcretry.Clock,
) (*Table, error) {
	return assembleTable(steps, epics, contracts, evidence, serverOptions{
		crons: crons, designs: designs, stage: stage,
	}, clock)
}

// assembleTable returns the table that NewTable and newTable build from set: its step tools call steps and time their
// retries on clock, and the other tools call the clients they are given. A tool name that two tools share is an error.
func assembleTable(
	steps enginev1connect.StepsClient,
	epics enginev1connect.EpicsClient,
	contracts enginev1connect.ContractsClient,
	evidence enginev1connect.EvidenceClient,
	set serverOptions,
	clock rpcretry.Clock,
) (*Table, error) {
	stepList, err := stepTools(steps, clock)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	epicList, err := epicTools(epics)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	contractList, err := contractTools(contracts)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	evidenceList, err := evidenceTools(evidence, clock)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	cronList, err := cronTools(set.crons)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	designList, err := designTools(set.designs)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	stageList, err := stageTools(set.stage)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	recordList, err := recordTools(set.stage, contracts)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	failureList, err := failureTools(set.failures)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	commands, err := commandTools(set.commands)
	if err != nil {
		return nil, fmt.Errorf("command tools: %w", err)
	}
	machineList, err := machineTools(set.machines)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	planList, err := planTools(set.delivery)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	lookup, err := lookupTools(set)
	if err != nil {
		return nil, err
	}
	tools := slices.Concat(stepList, epicList, contractList, evidenceList, cronList, designList, stageList, recordList,
		failureList, commands, machineList, planList, lookup)
	if set.delivery != nil {
		tools = slices.DeleteFunc(tools, standaloneTool)
	}
	return sortedTable(tools)
}

func sortedTable(tools []Tool) (*Table, error) {
	names := make(map[string]bool, len(tools))
	for _, tool := range tools {
		if names[tool.Name] {
			return nil, fmt.Errorf("new orrery server: duplicate tool name %q", tool.Name)
		}
		names[tool.Name] = true
	}
	// The SDK lists a server's tools sorted by name, so the table keeps that order and every server it builds agrees.
	slices.SortFunc(tools, func(a, b Tool) int { return strings.Compare(a.Name, b.Name) })
	return &Table{tools: tools}, nil
}

const (
	contractAcceptTool = "contract_accept"
	changeCreateTool   = "change_create"
)

// The owner begins an agreement and its Plan together. Neither standalone
// operation can succeed through a delivery-enabled daemon.
func standaloneTool(tool Tool) bool {
	return tool.Name == contractAcceptTool || tool.Name == changeCreateTool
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

// Call runs the tool named name with args under ctx, and returns its result. Empty args reach the handler as an empty
// object. Args that are not a JSON object are an error wrapping ErrBadArguments, and a name that no tool has is an
// error wrapping ErrUnknownTool; neither runs a handler. A handler error is the result, with IsError set and its text
// the error's, as the server reports it.
func (table *Table) Call(ctx context.Context, name string, args json.RawMessage) (ToolResult, error) {
	tool, ok := table.Lookup(name)
	if !ok {
		return ToolResult{}, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !isJSONObject(args) {
		return ToolResult{}, fmt.Errorf("%s: %w", name, ErrBadArguments)
	}
	result, err := tool.Handler(ctx, Call{Arguments: args})
	if err != nil {
		return toolFailure(err), nil
	}
	return result, nil
}

// Server returns the server that serves every tool of the table, with the instructions of instructions.txt.
func (table *Table) Server() *Server {
	return &Server{tools: table.tools, instructions: serverInstructions}
}

// StepServer returns the server a step session is served: the Step-marked tools of the table, in table order, with the
// instructions of step_instructions.txt.
func (table *Table) StepServer() *Server {
	tools := slices.DeleteFunc(slices.Clone(table.tools), func(tool Tool) bool { return !tool.Step })
	return &Server{tools: tools, instructions: stepInstructions}
}

func lookupTools(set serverOptions) ([]Tool, error) {
	trace, err := proofTool(set.proofs)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	receipt, err := fleetReceiptTool(set.receipts)
	if err != nil {
		return nil, fmt.Errorf("new orrery server: %w", err)
	}
	return []Tool{receipt, trace}, nil
}
