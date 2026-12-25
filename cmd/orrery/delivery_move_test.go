package main

import (
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func TestDeliveryMove(t *testing.T) {
	fake := new(deliveryFake)
	socket := startDelivery(t, fake)
	move := func() toolRun {
		return runOrreryCommand(
			t,
			func(string) string { return "" },
			socket,
			"",
			"delivery",
			"move",
			"render",
			"--host",
			"build",
		)
	}
	result := move()
	if result.code != 0 {
		t.Fatal(result.stderr)
	}
	requireJSONMessage(t, result.stdout, controlAnswer())
	calls := fake.take()
	if len(calls) != 2 || calls[0].method != "Inspect" || calls[1].method != "Control" {
		t.Fatal(calls)
	}
	req, ok := calls[1].msg.(*v1.ControlRequest)
	if !ok || req.DesignId != "render" || req.Generation != 2 || req.OperationId == "" || req.GetMoveHost() != "build" {
		t.Fatal(req)
	}
	fake.fail = func(n int) error {
		if n == 2 {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("unknown placement host"))
		}
		return nil
	}
	if got := move(); got.code == 0 || !strings.Contains(got.stderr, "unknown placement host") {
		t.Fatal(got)
	}
}
