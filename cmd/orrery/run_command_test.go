package main

import (
	"bytes"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestPlacedRunClients(t *testing.T) {
	fake := new(toolFake)
	socket := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "chat"})
	var out, stderr bytes.Buffer
	if code := run(
		[]string{"--socket", socket, "run", "--host", "builder", "--id", "one", "--", "echo", "$(false)", "--help"},
		nil,
		&out,
		&stderr,
		getenv,
	); code != 0 {
		t.Fatalf("exit %d %s", code, stderr.String())
	}
	rpcs := fake.take()
	if len(rpcs) != 1 || rpcs[0].path != enginev1connect.CommandsRunCommandProcedure ||
		rpcs[0].header.Get(protocol.HeaderSession) != "chat" {
		t.Fatal(rpcs)
	}
	var q v1.RunCommandRequest
	if err := proto.Unmarshal(
		rpcs[0].body,
		&q,
	); err != nil || q.OperationId != "one" || q.Host != "builder" ||
		!slices.Equal(q.Argv, []string{"echo", "$(false)", "--help"}) {
		t.Fatal(&q, err)
	}
	result := runToolCommand(t, getenv, socket, `{"operationId":"one"}`, "run_command")
	if result.code != 0 || len(fake.take()) != 1 {
		t.Fatalf("MCP lookup %+v", result)
	}
}
