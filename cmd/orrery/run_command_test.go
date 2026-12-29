package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestPlacedRunClients(t *testing.T) {
	t.Parallel()
	fake := new(toolFake)
	socket := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "chat"})
	want := &v1.RunCommandRequest{
		OperationId: "one", Host: "builder", Argv: []string{"echo", "$(false)", "--help"}, Await: true,
	}
	args := append([]string{"run", "--host", "builder", "--id", "one", "--"}, want.Argv...)
	result := runOrreryCommand(t, getenv, socket, "", args...)
	if result.code != exitOK || !strings.Contains(result.stderr, "command one") {
		t.Fatalf("run %+v", result)
	}
	checkCommandRPC(t, fake.take(), "chat", want)
	result = runToolCommand(t, getenv, socket, `{"operationId":"one"}`, "run_command")
	if result.code != exitOK {
		t.Fatalf("MCP lookup %+v", result)
	}
	checkCommandRPC(t, fake.take(), "chat", &v1.RunCommandRequest{OperationId: "one"})
}

func TestRunCommandPlacement(t *testing.T) {
	t.Parallel()
	fake := new(toolFake)
	socket := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "chat"})
	for _, tc := range []struct {
		args []string
		want *v1.RunCommandRequest
	}{
		{[]string{"--schedule", "--owner-instruction", "Run tests here", "--", "check"}, &v1.RunCommandRequest{OwnerInstruction: "Run tests here", Argv: []string{"check"}, Await: true, Schedule: &v1.Schedule{}}},
		{[]string{"--", "status"}, &v1.RunCommandRequest{Argv: []string{"status"}, Await: true}},
		{[]string{"--cpus", "2", "--memory-mib", "512", "--async", "--", "custom"},
			&v1.RunCommandRequest{Argv: []string{"custom"}, Schedule: &v1.Schedule{Cpus: 2, MemoryMib: 512}}},
		{[]string{"--host", "builder", "--cpus", "4", "--memory-mib", "1024", "--reuse", "--", "custom"},
			&v1.RunCommandRequest{Host: "builder", Argv: []string{"custom"}, Await: true, Reuse: true,
				Schedule: &v1.Schedule{Cpus: 4, MemoryMib: 1024}}},
		{[]string{"--design-id", "d", "--generation", "2", "--revision", "accepted", "--", "probe"},
			&v1.RunCommandRequest{DesignId: "d", Generation: 2, Revision: "accepted", Argv: []string{"probe"}, Await: true}},
		{[]string{"--await"}, &v1.RunCommandRequest{Await: true}},
		{[]string{"--cancel"}, &v1.RunCommandRequest{Cancel: true}},
	} {
		result := runOrreryCommand(t, getenv, socket, "", append([]string{"run", "--id", "op"}, tc.args...)...)
		tc.want.OperationId = "op"
		if result.code != exitOK {
			t.Errorf("%v: %+v", tc.args, result)
			continue
		}
		checkCommandRPC(t, fake.take(), "chat", tc.want)
	}
}

func checkCommandRPC(t *testing.T, calls []toolRPC, session string, want *v1.RunCommandRequest) {
	t.Helper()
	if len(calls) != 1 || calls[0].path != enginev1connect.CommandsRunCommandProcedure ||
		calls[0].header.Get(protocol.HeaderSession) != session {
		t.Fatalf("expected one Commands RPC from %q, got %+v", session, calls)
	}
	got := new(v1.RunCommandRequest)
	if err := proto.Unmarshal(calls[0].body, got); err != nil || !proto.Equal(got, want) {
		t.Errorf("got %v, %v, want %v", got, err, want)
	}
}

func TestRunCommandInvalidInput(t *testing.T) {
	t.Parallel()
	fake := new(toolFake)
	socket := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "chat"})
	for _, args := range [][]string{
		{"--reuse", "--", "check"}, {"--cpus", "0", "--", "check"},
		{"--cpus", "1", "--", "check"}, {"--memory-mib", "10", "--", "check"},
		{"--design-id", "d", "--", "probe"}, {"--generation", "2", "--", "probe"},
		{"--id", "op", "--cpus", "1", "--memory-mib", "10"},
	} {
		result := runOrreryCommand(t, getenv, socket, "", append([]string{"run"}, args...)...)
		if result.code != exitUsage {
			t.Errorf("%v: %+v", args, result)
		}
	}
	for _, input := range []string{
		`{"argv":["check"]}`,
		`{"operationId":"op","argv":["check"],"reuse":true}`,
		`{"operationId":"op","argv":["check"],"schedule":{"cpus":2}}`,
		`{"operationId":"op","argv":["check"],"cancel":true}`,
		`{"operationId":"op","argv":["check"],"designId":"d"}`,
		`{"operationId":"op","argv":["check"],"generation":2}`,
	} {
		if got := runToolCommand(t, getenv, socket, input, "run_command"); got.code == exitOK {
			t.Errorf("accepted %s", input)
		}
	}
	if calls := fake.take(); len(calls) != 0 {
		t.Fatalf("sent %d invalid calls", len(calls))
	}
}

func TestRunCommandMCP(t *testing.T) {
	t.Parallel()
	for _, session := range []string{"chat", protocol.NewDeliverySession("Engineer")} {
		fake := new(toolFake)
		socket := startToolDaemon(t, fake)
		getenv := envFrom(map[string]string{protocol.EnvSession: session, protocol.EnvGeneration: "9"})
		args := []string{"--socket", socket, "mcp"}
		want := &v1.RunCommandRequest{
			OperationId: "op", Argv: []string{"custom"}, Host: "builder",
			Schedule: &v1.Schedule{Cpus: 2, MemoryMib: 2048, Quiet: true},
		}
		if session == "chat" {
			want.DesignId, want.Generation, want.Revision = "d", 2, "candidate"
		} else {
			want.Reuse = true
			args = append(args, "--step")
		}
		cmd := startCallerRun(t, getenv, args...)
		cmd.send(mcpInitialize)
		requireResult(t, cmd.receive(), 1)
		cmd.send(mcpInitialized)
		read := &v1.RunCommandRequest{
			OperationId: "op",
			DesignId:    want.DesignId,
			Generation:  want.Generation,
			Await:       true,
		}
		cancel := &v1.RunCommandRequest{
			OperationId: "op", DesignId: want.DesignId, Generation: want.Generation, Cancel: true,
		}
		for n, request := range []*v1.RunCommandRequest{want, read, cancel} {
			input, err := protojson.Marshal(request)
			if err != nil {
				t.Fatal(err)
			}
			if result := callMCPTool(t, cmd, firstToolCallID+n, "run_command", input); result.isError {
				t.Fatal(result.text)
			}
			calls := fake.take()
			checkCommandRPC(t, calls, session, request)
			if calls[0].header.Get(protocol.HeaderGeneration) != "9" {
				t.Fatal("lost the placement generation")
			}
		}
		if code := cmd.finish(); code != exitOK {
			t.Fatalf("mcp exit %d", code)
		}
	}
}
