package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestConversationDesignTools(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{protocol.EnvSession: "conversation"})
	fake := &toolFake{}
	socket := startToolDaemon(t, fake)
	cmd := startCallerRun(t, getenv, "--socket", socket, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	tests := []struct{ name, input, field string }{
		{
			"delivery_submit",
			`{"designs":[{"designId":"list","operationId":"register","decision":"DESIGN_DECISION_DRAFT","ownerInstruction":"Save a draft","intent":"JSON","blueprints":[{"id":"empty","expected":"[]"}]}]}`,
			"designId",
		},
		{"delivery_inspect", `{"designId":"list","part":"index"}`, "designId"},
		{"delivery_guide", `{"repository":"/srv/app","proposal":"# Delivery"}`, "proposal"},
	}
	for i, tc := range tests {
		result := runToolCommand(t, getenv, socket, "", tc.name, "--help")
		if result.code != 0 || !strings.Contains(result.stdout, tc.field) {
			t.Errorf("missing CLI schema for %s", tc.name)
		}
		mcp := callMCPTool(t, cmd, i+firstToolCallID, tc.name, json.RawMessage(tc.input))
		calls := fake.take()
		cli := runToolCommand(t, getenv, socket, tc.input, tc.name)
		if mcp.isError || cli.code != exitOK || cli.stdout != mcp.text+"\n" || len(calls) != 1 ||
			calls[0].header.Get(protocol.HeaderSession) != "conversation" ||
			!slices.Equal(rpcKeys(calls), rpcKeys(fake.take())) {
			t.Errorf("%s MCP %+v, CLI exit %d, calls %v", tc.name, mcp, cli.code, calls)
		}
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("mcp exit %d", code)
	}
}
