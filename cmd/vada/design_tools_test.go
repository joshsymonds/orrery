package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

func TestConversationDesignTools(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{protocol.EnvSession: "conversation", protocol.EnvGeneration: "9"})
	fake := &toolFake{}
	socket := startToolDaemon(t, fake)
	cmd := startCallerRun(t, getenv, "--socket", socket, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	tests := []struct{ name, input, field, procedure string }{
		{
			"delivery_submit",
			`{"designs":[{"designId":"list","operationId":"register","decision":"DESIGN_DECISION_DRAFT","ownerInstruction":"Save a draft","intent":"JSON","blueprints":[{"id":"empty","expected":"[]"}]}]}`,
			"designId",
			enginev1connect.DesignsSubmitDesignsProcedure,
		},
		{
			"delivery_control",
			`{"designId":"list","operationId":"hold","generation":2,"expectedVersion":8,"ownerInstruction":"Pause list","execution":"EXECUTION_INTENT_PAUSED"}`,
			"expectedVersion",
			enginev1connect.DeliveryControlProcedure,
		},
		{"delivery_inspect", `{}`, "designId", enginev1connect.DesignsReadDesignProcedure},
		{
			"delivery_inspect",
			`{"designId":"list","part":"index"}`,
			"designId",
			enginev1connect.DesignsReadDesignProcedure,
		},
		{
			"delivery_guide",
			`{"repository":"/srv/app","proposal":"# Delivery"}`,
			"proposal",
			enginev1connect.DesignsReadDesignProcedure,
		},
		{
			"delivery_act",
			`{"operationId":"close","designId":"list","generation":2,"fulfill":{"releases":["r1"],"observations":["o1"],"explanation":"Empty lists render as []"}}`,
			"fulfill",
			enginev1connect.DeliveryActProcedure,
		},
		{
			"delivery_director_inspect", `{"designId":"list","part":"assurance","id":"r1","afterVersion":4}`,
			"afterVersion", enginev1connect.DeliveryInspectProcedure,
		},
	}
	for i, tc := range tests {
		result := runToolCommand(t, getenv, socket, "", tc.name, "--help")
		if result.code != 0 || !strings.Contains(result.stdout, tc.field) {
			t.Errorf("missing CLI schema for %s", tc.name)
		}
		mcp := callMCPTool(t, cmd, i+firstToolCallID, tc.name, json.RawMessage(tc.input))
		calls := fake.take()
		cli := runToolCommand(t, getenv, socket, tc.input, tc.name)
		cliCalls := fake.take()
		if mcp.isError || cli.code != exitOK || cli.stdout != mcp.text+"\n" || len(calls) != 1 ||
			calls[0].path != tc.procedure || !slices.Equal(rpcKeys(calls), rpcKeys(cliCalls)) {
			t.Errorf("%s MCP %+v, CLI exit %d, calls %v", tc.name, mcp, cli.code, calls)
		}
		if tc.name == "delivery_control" && len(calls) == 1 {
			want := &v1.ControlRequest{
				DesignId: "list", OperationId: "hold", Generation: 2,
				ExpectedVersion: 8, OwnerInstruction: "Pause list",
				Action: &v1.ControlRequest_Execution{Execution: v1.ExecutionIntent_EXECUTION_INTENT_PAUSED},
			}
			got := new(v1.ControlRequest)
			if err := proto.Unmarshal(calls[0].body, got); err != nil || !proto.Equal(got, want) {
				t.Errorf("delivery_control got %v, %v, want %v", got, err, want)
			}
		}
		for _, call := range slices.Concat(calls, cliCalls) {
			if call.header.Get(protocol.HeaderSession) != "conversation" ||
				call.header.Get(protocol.HeaderGeneration) != "9" {
				t.Errorf("%s caller headers = %v", tc.name, call.header)
			}
		}
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("mcp exit %d", code)
	}
}

func TestConversationDirectorSchemas(t *testing.T) {
	t.Parallel()
	schema := func(session, name string) []byte {
		t.Helper()
		table, err := newToolTable(
			globals{daemonSocket: "/tmp/private.sock"},
			envFrom(map[string]string{protocol.EnvSession: session}),
		)
		if err != nil {
			t.Fatal(err)
		}
		tool, ok := table.Lookup(name)
		if !ok {
			t.Errorf("missing %s in %s", name, session)
		}
		return tool.InputSchema
	}
	director := "d311beefd1" + strings.Repeat("0", 22)
	for name, roleTool := range map[string]string{
		"delivery_act":              "delivery_act",
		"delivery_director_inspect": "delivery_inspect",
	} {
		if !bytes.Equal(schema("conversation", name), schema(director, roleTool)) {
			t.Errorf("%s should have the Director's %s schema", name, roleTool)
		}
	}
}
