package suite

import (
	"context"
	"net"
	"testing"

	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
)

func TestTurnRequiresTheRealChildResult(t *testing.T) {
	t.Parallel()
	for _, success := range []bool{true, false} {
		client, server := net.Pipe()
		done := make(chan error, 1)
		go func() {
			reply, err := exchange(t.Context(), client, peer.Request{Prompt: "say hi"}, "session")
			if success &&
				(string(reply.Structured) != `{"status":"done"}` || len(reply.Calls) != 1 || reply.Calls[0].Output != "hello") {
				t.Error("lost structured output or actual tool effect")
			}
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
			turn.Structured = []byte(`{"status":"done"}`)
			turn.Calls = []peer.ToolCall{
				{Name: "Bash", Input: []byte(`{"command":"printf hello"}`), Output: string(out)},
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

func TestNativeWorkerIsNotADirector(t *testing.T) {
	t.Parallel()
	rec := observe.New()
	rt := runtime{nativeStepRole: "fleet-worker"}
	play := rt.instrument(rec, nil)
	_, err := play(
		t.Context(),
		&turn{
			request: request{
				Start:   true,
				Host:    "worker-a",
				Caller:  "actual-step",
				Attempt: "process-34",
				Request: peer.Request{Harness: "codex"},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	got := rec.Snapshot()
	if len(got) != 1 || got[0].Role != "fleet-worker" || got[0].Host != "worker-a" {
		t.Fatalf("incorrect role or placement: %+v", got)
	}
}

func TestNativeRolesModelAttribution(t *testing.T) {
	t.Parallel()
	rt := runtime{nativeStepRole: "reviewer", nativeByModel: map[string]string{"model-w": "writer"}}
	for model, role := range map[string]string{"model-w": "writer", "default-model": "reviewer", "": ""} {
		rec := observe.New()
		_, err := rt.instrument(
			rec,
			nil,
		)(
			t.Context(),
			&turn{
				request: request{
					Start:   true,
					Attempt: "process-1",
					Request: peer.Request{Harness: "codex", Model: model},
				},
			},
		)
		if got := rec.Snapshot(); err != nil || len(got) != 1 || got[0].Role != role {
			t.Errorf("model %q, want %q, got %v %v", model, role, got, err)
		}
	}
}
