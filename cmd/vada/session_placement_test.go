package main

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/protocol"
)

func TestSessionPlacementTools(t *testing.T) {
	t.Parallel()
	fake := new(toolFake)
	daemon := startToolDaemon(t, fake)
	env := map[string]string{protocol.EnvSession: "conversation", protocol.EnvGeneration: "2"}
	getenv := func(name string) string { return env[name] }
	result := runToolCommand(t, getenv, daemon, `{"count":1}`, "session_history")
	calls := fake.take()
	if result.code != 0 || len(calls) != 1 ||
		calls[0].path != enginev1connect.SessionPlacementSessionHistoryProcedure ||
		calls[0].header.Get(protocol.HeaderGeneration) != "2" {
		t.Fatalf("history %+v %+v", result, calls)
	}
	result = runToolCommand(t, getenv, daemon, `{"id":"conversation","host":"b","operation":"once"}`, "session_move")
	if result.code == 0 || len(fake.take()) != 0 {
		t.Fatal("session could initiate its own move")
	}
	result = runToolCommand(
		t,
		getenv,
		daemon,
		`{"id":"conversation","host":"b","operation":"once","ownerInstruction":"Move this chat to b"}`,
		"session_move",
	)
	calls = fake.take()
	if result.code != 0 || len(calls) != 1 || calls[0].path != enginev1connect.SessionPlacementMoveProcedure ||
		calls[0].header.Get(protocol.HeaderSession) != "conversation" {
		t.Fatalf("conversation move %+v %+v", result, calls)
	}
	var move v1.MoveRequest
	if err := proto.Unmarshal(calls[0].body, &move); err != nil {
		t.Fatal(err)
	}
	if move.OwnerInstruction != "Move this chat to b" {
		t.Fatalf("conversation move ownerInstruction = %q, want %q", move.OwnerInstruction, "Move this chat to b")
	}
	delete(env, protocol.EnvSession)
	result = runToolCommand(t, getenv, daemon, `{"id":"conversation","host":"b","operation":"once"}`, "session_move")
	calls = fake.take()
	if result.code != 0 || len(calls) != 1 || calls[0].path != enginev1connect.SessionPlacementMoveProcedure {
		t.Fatalf("owner %+v %+v", result, calls)
	}
}
