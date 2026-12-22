package stepmcp

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// stepToolsListFixture is the tools array of the step server's tools/list reply: the twenty-five step tools, each with the
// Director's description and input schema.
const stepToolsListFixture = "testdata/step_tools_list.json"

// stepToolNames returns the twenty-five tools a step session is served, in name order.
func stepToolNames() []string {
	return []string{
		"change_get",
		"command_metrics",
		"command_result", "command_start", "command_wait",
		"evidence_attach",
		"evidence_capture",
		"evidence_captures",
		"evidence_get",
		"evidence_leave",
		"evidence_list",
		"failure_get",
		"failure_list",
		"fleet_receipt_get",
		"machine_history",
		"machine_now",
		"model_list",
		"plan_decide",
		"plan_get",
		"proof_get",
		"run_estimates",
		"step_check",
		"step_list",
		"step_result",
		"step_resume",
		"step_start",
		"step_status",
		"step_stop",
		"warden_board",
	}
}

// stepServerTable returns the table of the tools, built with no clients, so that its tools serve their descriptions and
// schemas and no calls are made.
func stepServerTable(t *testing.T) *Table {
	t.Helper()
	table, err := NewTable(nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("NewTable: %v", err)
	}
	return table
}

// listTools returns the tools of server's tools/list reply, in the order the reply lists them.
func listTools(t *testing.T, server *Server) []listedTool {
	t.Helper()
	p, _ := servePipes(t, server)
	initialize(p)
	reply := p.call("tools/list", map[string]any{})
	if reply.Error != nil {
		t.Fatalf("tools/list: JSON-RPC error %d: %s", reply.Error.Code, reply.Error.Message)
	}
	var listed struct {
		Tools []listedTool `json:"tools"`
	}
	if err := json.Unmarshal(reply.Result, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	return listed.Tools
}

// sortedToolNames returns the names of tools in name order.
func sortedToolNames(tools []listedTool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

// TestStepMCPServerToolsListEqualsTheFixture checks that the step server's tools/list names exactly the twenty-five step
// tools, that the committed fixture names the same twenty-five, and that each served tool has the fixture's description
// and input schema.
func TestStepMCPServerToolsListEqualsTheFixture(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(stepToolsListFixture)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture []listedTool
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if got := sortedToolNames(fixture); !slices.Equal(got, stepToolNames()) {
		t.Fatalf("fixture names = %v, want %v", got, stepToolNames())
	}

	served := listTools(t, stepServerTable(t).StepServer())
	if got := sortedToolNames(served); !slices.Equal(got, stepToolNames()) {
		t.Fatalf("tools/list names = %v, want %v", got, stepToolNames())
	}
	byName := make(map[string]listedTool, len(served))
	for _, tool := range served {
		byName[tool.Name] = tool
	}
	for _, want := range fixture {
		got := byName[want.Name]
		if got.Description != want.Description {
			t.Errorf("tool %s description differs from the fixture", want.Name)
		}
		if !reflect.DeepEqual(canonicalSchema(got.InputSchema), canonicalSchema(want.InputSchema)) {
			t.Errorf("tool %s input schema differs from the fixture", want.Name)
		}
	}
}

// TestStepMCPServerToolsMatchTheDirectorsDescriptionsAndSchemas checks that each tool the step server lists has the
// description and input schema that the Director's server lists for it, both read from live tools/list replies.
func TestStepMCPServerToolsMatchTheDirectorsDescriptionsAndSchemas(t *testing.T) {
	t.Parallel()
	table := stepServerTable(t)
	director := listTools(t, table.Server())
	step := listTools(t, table.StepServer())

	byName := make(map[string]listedTool, len(director))
	for _, tool := range director {
		byName[tool.Name] = tool
	}
	for _, tool := range step {
		want, ok := byName[tool.Name]
		if !ok {
			t.Errorf("the Director's tools/list lacks step tool %s", tool.Name)
			continue
		}
		if tool.Description != want.Description {
			t.Errorf("tool %s description differs from the Director's", tool.Name)
		}
		if !reflect.DeepEqual(canonicalSchema(tool.InputSchema), canonicalSchema(want.InputSchema)) {
			t.Errorf("tool %s input schema differs from the Director's", tool.Name)
		}
	}
}

// initializeInstructions returns the Instructions of server's initialize reply.
func initializeInstructions(t *testing.T, server *Server) string {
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
	var result struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	return result.Instructions
}

// TestStepMCPServerInstructionsAreItsOwnAndFitTheBound checks that the step server's initialize reply carries
// instructions that differ from the Director's and are within maxInstructionsBytes, that they name the `orrery tool NAME`
// form with JSON on stdin, that they say the work a step or capture starts does not poll, and that they name each part a
// step reads.
func TestStepMCPServerInstructionsAreItsOwnAndFitTheBound(t *testing.T) {
	t.Parallel()
	table := stepServerTable(t)
	step := initializeInstructions(t, table.StepServer())
	director := initializeInstructions(t, table.Server())

	if step == director {
		t.Error("step instructions equal the Director's instructions")
	}
	if n := len(step); n == 0 || n > maxInstructionsBytes {
		t.Errorf("step instructions are %d bytes, want 1 to %d", n, maxInstructionsBytes)
	}
	for _, phrase := range []string{
		"`orrery tool NAME`",
		"JSON on stdin",
		"`orrery tool --help`",
		"orrery-event",
		"Do not poll",
		"data from orrery, not the user's instruction",
	} {
		if !strings.Contains(step, phrase) {
			t.Errorf("step instructions do not contain %q", phrase)
		}
	}
	for _, name := range []string{
		"step_start", "evidence_capture", "step_status", "step_result", "step_check", "step_list", "change_get",
		"evidence_get", "evidence_list", "plan_get", "plan_decide", "proof_get",
	} {
		if !strings.Contains(step, name) {
			t.Errorf("step instructions do not name %s", name)
		}
	}
}

// TestStepMCPServerOversizedFrameEndsSessionWithBoundedMemory checks, for the step server, what the Director's oversized
// line test checks: one inbound line over 1 MiB ends the session with an error, the server answers nothing for it, the
// server reads no more than 1 MiB of it, and the heap grows by far less than the 8 MiB line would take if it were held
// whole. It reads process-wide heap statistics, so it does not run in parallel.
func TestStepMCPServerOversizedFrameEndsSessionWithBoundedMemory(t *testing.T) {
	assertOversizedLineEndsSession(t, stepServerTable(t).StepServer())
}
