package suite

import (
	"context"
	"net"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

func TestTurnRequiresTheRealChildResult(t *testing.T) {
	t.Parallel()
	for _, success := range []bool{true, false} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() {
			reply, err := exchange(t.Context(), client, peer.Request{Prompt: "say hi"}, "session")
			if success && (err != nil || reply.Text != "done" || reply.Fail) {
				t.Error("actor did not receive its reply")
			}
			if !success && err == nil && !reply.Fail {
				t.Error("failed command accepted")
			}
			done <- err
		}()
		err := dispatch(t.Context(), server, func(_ context.Context, turn *turn) (string, error) {
			if turn.Prompt != "say hi" || turn.Caller != "session" {
				t.Error("lost prompt or caller")
			}
			out, err := turn.run("printf", "hello")
			if err != nil || string(out) != "hello" {
				t.Error("missing command output")
			}
			if !success {
				_, err = turn.run("false")
			}
			return "done", err
		})
		server.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		client.Close()
		if (err == nil) != success {
			t.Errorf("dispatch result for success=%v: %v", success, err)
		}
	}
}
