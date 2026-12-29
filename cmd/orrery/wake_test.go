package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

type wakePeer struct {
	t *testing.T
}

func (p wakePeer) ApplyGoal(
	_ context.Context, req *connect.Request[v1.ApplyGoalRequest],
) (*connect.Response[v1.ApplyGoalResponse], error) {
	if req.Header().Get(protocol.HeaderSession) != "conversation" ||
		req.Header().Get(protocol.HeaderGeneration) != "9" {
		p.t.Errorf("wake caller headers = %v", req.Header())
	}
	// Reflect what the daemon received so each entry point must preserve both the request and the reply.
	return connect.NewResponse(&v1.ApplyGoalResponse{
		Result: `{"tool":"` + req.Msg.Tool + `","request":` + req.Msg.Arguments + `}`,
	}), nil
}

func TestWakeClients(t *testing.T) {
	t.Parallel()
	_, handler := enginev1connect.NewGoalsHandler(wakePeer{t})
	socket := startToolDaemon(t, handler)
	getenv := envFrom(map[string]string{protocol.EnvSession: "conversation", protocol.EnvGeneration: "9"})
	cmd := startCallerRun(t, getenv, "--socket", socket, "mcp")
	cmd.send(mcpInitialize)
	initResult := requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	if !strings.Contains(string(initResult), "wake_when") {
		t.Error("initialize lacks wake guidance")
	}
	for i, tc := range []struct{ name, input string }{
		{"wake_when", `{"id":"batch","steps":["a","b"],"commands":["build"],"mode":"all","orBlocked":true,"reconsiderAt":"2030-04-01T11:00:00Z"}`},
		{"wake_when", `{"id":"race","commands":["a","b"],"outcome":"success","at":"2030-04-01T12:00:00Z"}`},
		{"wake_when", `{"id":"review","designId":"example"}`},
		{"wake_inspect", `{}`},
		{"wake_inspect", `{"id":"batch"}`},
		{"wake_cancel", `{"id":"batch"}`},
	} {
		want := `{"tool":"` + tc.name + `","request":` + tc.input + `}`
		cli := runToolCommand(t, getenv, socket, tc.input, tc.name)
		if cli.code != exitOK || cli.stdout != want+"\n" {
			t.Fatalf("%s CLI %+v, want %s", tc.name, cli, want)
		}
		mcp := callMCPTool(t, cmd, firstToolCallID+i, tc.name, json.RawMessage(tc.input))
		if mcp.isError || mcp.text != want {
			t.Fatalf("%s MCP %+v, want %s", tc.name, mcp, want)
		}
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("mcp exit %d", code)
	}
}

func TestWakeVisibility(t *testing.T) {
	t.Parallel()
	for _, session := range []string{
		"conversation", "", protocol.NewDeliverySession("Reviewer"), protocol.NewDeliverySession("discovery"),
		protocol.NewDeliverySession("experiment"), protocol.NewDeliverySession("unknown"),
	} {
		table, err := newToolTable(globals{daemonSocket: "/tmp/private.sock"},
			envFrom(map[string]string{protocol.EnvSession: session}))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"wake_when", "wake_inspect", "wake_cancel"} {
			if _, ok := table.Lookup(name); ok != (session == "conversation") {
				t.Errorf("session %q lists %s = %t", session, name, ok)
			}
		}
	}
}

func TestWakeInvalidArguments(t *testing.T) {
	t.Parallel()
	fake := new(toolFake)
	socket := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "conversation"})
	for _, tc := range []struct{ name, input string }{
		{"wake_when", `{"steps":["a"]}`},
		{"wake_when", `{"id":"a","session":"other","steps":["b"]}`},
		{"wake_when", `{"id":"a","id":"b","steps":["b"]}`},
		{"wake_inspect", `{"commands":["build"]}`},
		{"wake_cancel", `{}`},
		{"wake_cancel", `{"id":"a","steps":["b"]}`},
	} {
		if got := runToolCommand(t, getenv, socket, tc.input, tc.name); got.code != exitFailure || got.stderr == "" {
			t.Errorf("%s accepted invalid arguments or failed without explanation, code %d", tc.name, got.code)
		}
	}
	if calls := fake.take(); len(calls) != 0 {
		t.Errorf("sent %d invalid wake requests", len(calls))
	}
}

func TestWakeGuidance(t *testing.T) {
	t.Parallel()
	for _, session := range []string{"", "conversation"} {
		getenv := envFrom(map[string]string{protocol.EnvSession: session})
		result := runToolCommand(t, getenv, "/tmp/private.sock", "", "schedule_create", "--help")
		if result.code != exitOK || strings.Contains(result.stdout, "wake_when") != (session != "") {
			t.Errorf("schedule guidance in %q does not match available wake tools", session)
		}
	}
}

func TestWakeRefused(t *testing.T) {
	t.Parallel()
	const refusal = "choose a Design you direct"
	socket := startToolDaemon(t, &toolFake{failPath: enginev1connect.GoalsApplyGoalProcedure, failMsg: refusal})
	getenv := envFrom(map[string]string{protocol.EnvSession: "conversation"})
	cmd := startCallerRun(t, getenv, "--socket", socket, "mcp")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	const input = `{"id":"design","designId":"other"}`
	mcp := callMCPTool(t, cmd, firstToolCallID, "wake_when", json.RawMessage(input))
	cli := runToolCommand(t, getenv, socket, input, "wake_when")
	if !mcp.isError || !strings.Contains(mcp.text, refusal) || cli.code != exitFailure ||
		cli.stdout != "" || cli.stderr != mcp.text+"\n" {
		t.Errorf("refusal MCP %+v CLI %+v", mcp, cli)
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("mcp exit %d", code)
	}
}
