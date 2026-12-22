package main

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestStepMCPServerCommandListsTheStepTools drives `orrery --socket S mcp --step` through the handshake and a
// tool listing, each answered before the next is sent. The listing must name exactly the step tools, the
// command must write nothing else to stdout, and it must exit 0 once stdin closes.
func TestStepMCPServerCommandListsTheStepTools(t *testing.T) {
	socket := startMCPDaemon(t, mcpSteps{})
	cmd := startRun(t, "--socket", socket, "mcp", "--step")

	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	cmd.send(mcpList)
	listResult := requireResult(t, cmd.receive(), 2)

	if code := cmd.finish(); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, cmd.stderr.String())
	}

	var listed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listResult, &listed); err != nil {
		t.Fatalf("decode tools/list result: %v", err)
	}
	names := make([]string, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{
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
	if !slices.Equal(names, want) {
		t.Fatalf("tool names = %v, want %v", names, want)
	}
}
