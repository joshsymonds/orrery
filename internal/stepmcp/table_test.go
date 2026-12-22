package stepmcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
)

// tableSteps is the Steps service of the table tests. It records the id of each StepStatus call and answers with a step
// of invented data. The embedded client is nil, so a call to any other method panics rather than reaching a daemon.
type tableSteps struct {
	enginev1connect.StepsClient

	mu  sync.Mutex
	ids []string
}

func (s *tableSteps) StepStatus(
	_ context.Context,
	req *connect.Request[v1.StepStatusRequest],
) (*connect.Response[v1.StepStatusResponse], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, req.Msg.GetId())
	return connect.NewResponse(&v1.StepStatusResponse{
		Step: &v1.Step{Id: req.Msg.GetId(), Agent: "invented-agent", Status: "running"},
	}), nil
}

// callCount returns how many StepStatus calls the service has seen.
func (s *tableSteps) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.ids)
}

// newTableForTest returns the table that calls steps, with its step tools timing their retries on a fake clock.
func newTableForTest(t *testing.T, steps enginev1connect.StepsClient) *Table {
	t.Helper()
	table, err := newTable(steps, nil, nil, nil, nil, nil, nil, newTestClock())
	if err != nil {
		t.Fatalf("newTable: %v", err)
	}
	return table
}

// stepMarkedNames returns the names of the Step-marked tools of table, in table order.
func stepMarkedNames(table *Table) []string {
	tools := table.Tools()
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Step {
			names = append(names, tool.Name)
		}
	}
	return names
}

// servedToolsAndInstructions serves server over pipes and completes the handshake. It returns the instructions the
// initialize reply carries and the names tools/list serves, in order.
func servedToolsAndInstructions(t *testing.T, server *Server) (string, []string) {
	t.Helper()
	p, _ := servePipes(t, server)
	reply := p.call("initialize", map[string]any{
		"protocolVersion": "2025-11-25",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "test", "version": "1"},
	})
	if reply.Error != nil {
		t.Fatalf("initialize: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var initialized struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(reply.Result, &initialized); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	p.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})

	reply = p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	return initialized.Instructions, names
}

// TestToolTableCallRunsANamedTool checks that Call runs the tool it names, which calls its service, and returns the
// tool's text as its one text block.
func TestToolTableCallRunsANamedTool(t *testing.T) {
	t.Parallel()
	steps := &tableSteps{}
	table := newTableForTest(t, steps)

	result, err := table.Call(t.Context(), "step_status", json.RawMessage(`{"id":"step-7"}`))
	if err != nil {
		t.Fatalf("Call step_status: %v", err)
	}
	if result.IsError || len(result.Content) != 1 || result.Content[0].Type != textContentType {
		t.Fatalf("Call step_status result = %+v, want one text block and no error", result)
	}
	var step stepJSON
	if err := json.Unmarshal([]byte(result.Content[0].Text), &step); err != nil {
		t.Fatalf("decode step_status text: %v", err)
	}
	if step.ID != "step-7" || step.Status != "running" {
		t.Errorf("step_status text names step %q with status %q, want step-7 running", step.ID, step.Status)
	}
	if n := steps.callCount(); n != 1 {
		t.Errorf("the steps service saw %d calls, want 1", n)
	}
}

// TestToolTableCallUnknownNameReachesNoService checks that Call refuses a name that no tool has with ErrUnknownTool,
// and that no service is called.
func TestToolTableCallUnknownNameReachesNoService(t *testing.T) {
	t.Parallel()
	steps := &tableSteps{}
	table := newTableForTest(t, steps)

	_, err := table.Call(t.Context(), "no_such_tool", json.RawMessage(`{"id":"step-7"}`))
	if !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("Call no_such_tool error = %v, want ErrUnknownTool", err)
	}
	if n := steps.callCount(); n != 0 {
		t.Errorf("the steps service saw %d calls, want none", n)
	}
}

// TestToolTableCallRefusesArgumentsThatAreNotAnObject checks that Call refuses arguments that are not a JSON object
// with ErrBadArguments, and that the tool's service is not called.
func TestToolTableCallRefusesArgumentsThatAreNotAnObject(t *testing.T) {
	t.Parallel()
	for _, args := range []string{`[]`, `"step-7"`, `42`, `true`, `null`} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()
			steps := &tableSteps{}
			table := newTableForTest(t, steps)

			_, err := table.Call(t.Context(), "step_status", json.RawMessage(args))
			if !errors.Is(err, ErrBadArguments) {
				t.Fatalf("Call step_status with %s error = %v, want ErrBadArguments", args, err)
			}
			if n := steps.callCount(); n != 0 {
				t.Errorf("the steps service saw %d calls, want none", n)
			}
		})
	}
}

// TestToolTableEmptyArgumentsReachTheHandlerAsAnEmptyObject checks that Call hands a handler absent or empty arguments
// as the empty object.
func TestToolTableEmptyArgumentsReachTheHandlerAsAnEmptyObject(t *testing.T) {
	t.Parallel()
	table := &Table{tools: []Tool{{
		Name: "echo",
		Handler: func(_ context.Context, call Call) (ToolResult, error) {
			return ToolResult{Content: []Content{{Type: textContentType, Text: string(call.Arguments)}}}, nil
		},
	}}}

	for _, args := range []json.RawMessage{nil, json.RawMessage{}} {
		result, err := table.Call(t.Context(), "echo", args)
		if err != nil {
			t.Fatalf("Call echo with %q: %v", args, err)
		}
		if len(result.Content) != 1 || result.Content[0].Text != "{}" {
			t.Errorf("echo with %q received %+v, want the text {}", args, result.Content)
		}
	}
}

// TestToolTableLookupFindsToolsByName checks that Lookup returns the named tool with its Step mark, and reports a name
// that no tool has as absent.
func TestToolTableLookupFindsToolsByName(t *testing.T) {
	t.Parallel()
	table := newTableForTest(t, nil)

	tool, ok := table.Lookup("step_status")
	if !ok || tool.Name != "step_status" || !tool.Step {
		t.Errorf("Lookup step_status = %q found %t with Step %t, want it found with Step", tool.Name, ok, tool.Step)
	}
	if _, ok := table.Lookup("no_such_tool"); ok {
		t.Errorf("Lookup no_such_tool found a tool, want none")
	}
}

// TestToolTableToolsNameWhatToolsListServes checks that Tools names the tools tools/list serves, in the same order.
func TestToolTableToolsNameWhatToolsListServes(t *testing.T) {
	t.Parallel()
	table := newTableForTest(t, nil)

	_, served := servedToolsAndInstructions(t, table.Server())
	tools := table.Tools()
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	if !slices.Equal(names, served) {
		t.Errorf("Tools names %v, want the names tools/list serves, %v", names, served)
	}
}

// TestToolTableStepMarkedToolsAreTheTwelveStepTools checks that the Step mark is on exactly the step tools, change_get,
// the evidence tools a step reads, the machine reads and the failure reads failure_list and failure_get.
func TestToolTableStepMarkedToolsAreTheTwelveStepTools(t *testing.T) {
	t.Parallel()
	table := newTableForTest(t, nil)

	marked := stepMarkedNames(table)
	want := []string{
		"model_list", "step_start", "step_status", "step_result", "step_check", "step_list", "step_stop", "step_resume",
		"change_get", "evidence_capture", "evidence_attach", "evidence_captures", "evidence_leave", "evidence_get",
		"evidence_list", "machine_now", "machine_history", "command_metrics", "failure_list", "failure_get",
		"command_start", "command_wait", "command_result",
		"plan_get", "plan_decide", "proof_get", "warden_board", "run_estimates", "fleet_receipt_get",
	}
	slices.Sort(marked)
	slices.Sort(want)
	if !slices.Equal(marked, want) {
		t.Errorf("Step-marked tools = %v, want %v", marked, want)
	}
}

// TestToolTableStepServerServesTheStepMarkedToolsWithItsInstructions checks that the step server serves the Step-marked
// tools in table order, and that its initialize reply carries the text of step_instructions.txt.
func TestToolTableStepServerServesTheStepMarkedToolsWithItsInstructions(t *testing.T) {
	t.Parallel()
	table := newTableForTest(t, nil)
	stored, err := os.ReadFile("step_instructions.txt")
	if err != nil {
		t.Fatalf("read step_instructions.txt: %v", err)
	}

	instructions, served := servedToolsAndInstructions(t, table.StepServer())
	if want := stepMarkedNames(table); !slices.Equal(served, want) {
		t.Errorf("the step server serves %v, want the Step-marked tools %v", served, want)
	}
	if instructions != string(stored) {
		t.Errorf("the step server's instructions differ from the content of step_instructions.txt")
	}
}
