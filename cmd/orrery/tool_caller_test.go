package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// callerHeaderNames returns the headers that name the session a call runs in.
func callerHeaderNames() []string {
	return []string{protocol.HeaderSession, protocol.HeaderTmux, protocol.HeaderTmuxPane}
}

// requireCallerHeaders checks that every RPC the calls made, over orrery mcp and as orrery tool, carries each caller
// header with the value want gives it, and that a header want does not name is absent. It fails the test when no call
// made an RPC, so that the check is never empty.
func requireCallerHeaders(t *testing.T, calls []toolCall, want map[string]string) {
	t.Helper()
	made := 0
	for _, call := range calls {
		for _, rpc := range slices.Concat(call.mcpRPCs, call.cliRPCs) {
			made++
			for _, name := range callerHeaderNames() {
				if got := rpc.header.Get(name); got != want[name] {
					t.Errorf("tool %s: RPC %s has %s = %q, want %q", call.name, rpc.path, name, got, want[name])
				}
			}
		}
	}
	if made == 0 {
		t.Fatal("no tool made an RPC, so no caller header was checked")
	}
}

// TestCallerHeadersEverywhereSendsTheSessionHeader calls every tool in a session that orrery started, over orrery mcp
// and as orrery tool NAME. Each RPC carries the session as Orrery-Session, and no tmux header.
func TestCallerHeadersEverywhereSendsTheSessionHeader(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{protocol.EnvSession: "session-11"})
	requireCallerHeaders(t, callEveryTool(t, getenv), map[string]string{protocol.HeaderSession: "session-11"})
}

// TestCallerHeadersEverywhereSendsTheTmuxHeaders calls every tool in a session in tmux, over orrery mcp and as orrery
// tool NAME. Each RPC carries the TMUX and TMUX_PANE of the session as Orrery-Tmux and Orrery-Tmux-Pane, and no session
// header.
func TestCallerHeadersEverywhereSendsTheTmuxHeaders(t *testing.T) {
	t.Parallel()
	getenv := envFrom(map[string]string{"TMUX": "/tmp/tmux-1000/orrery-test,4242,0", "TMUX_PANE": "%3"})
	requireCallerHeaders(t, callEveryTool(t, getenv), map[string]string{
		protocol.HeaderTmux:     "/tmp/tmux-1000/orrery-test,4242,0",
		protocol.HeaderTmuxPane: "%3",
	})
}

// TestCallerHeadersEverywhereSendsNoCallerHeader calls every tool from no session, over orrery mcp and as orrery tool
// NAME. No RPC carries a caller header.
func TestCallerHeadersEverywhereSendsNoCallerHeader(t *testing.T) {
	t.Parallel()
	requireCallerHeaders(t, callEveryTool(t, envFrom(nil)), nil)
}

func TestPlanDecideCannotFallBackToOwnerOutsideASession(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)
	out := runToolCommand(t, envFrom(nil), daemon,
		`{"contract":"a","action":"reject","version":1,"plan":1,"reason":"retain the current work"}`, "plan_decide")
	if out.code != exitFailure || !strings.Contains(out.stderr, "session") || len(fake.take()) != 0 {
		t.Fatalf("expected local refusal, got %+v", out)
	}
}

func TestStepPlanToolsReachDeliveryWithTheRealCaller(t *testing.T) {
	t.Parallel()
	fake := &toolFake{}
	daemon := startToolDaemon(t, fake)
	getenv := envFrom(map[string]string{protocol.EnvSession: "step-11"})
	cmd := startCallerRun(t, getenv, "--socket", daemon, "mcp", "--step")
	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	for i, tc := range []struct{ name, args, rpc string }{
		{"proof_get", `{"change":"api"}`, "/orrery.v1.Proofs/Get"},
		{"plan_get", `{"change":"api"}`, "/orrery.v1.Delivery/Get"},
		{"plan_decide", `{"contract":"a","action":"judge","version":2,"plan":4,"reason":"combined proof","snapshot":"tip","verdicts":[{"requirement":"R2","verdict":"holds","reason":"passes","runs":["proof"]}]}`, "/orrery.v1.Delivery/Decide"},
	} {
		callMCPTool(t, cmd, firstToolCallID+i, tc.name, json.RawMessage(tc.args))
		calls := fake.take()
		if len(calls) != 1 || calls[0].path != tc.rpc || calls[0].header.Get(protocol.HeaderSession) != "step-11" {
			t.Fatalf("%s: got %+v, want one %s from step-11", tc.name, calls, tc.rpc)
		}
	}
	if code := cmd.finish(); code != exitOK {
		t.Fatalf("mcp --step exit = %d; stderr %q", code, cmd.stderr.String())
	}
}

// stepStartArgs are the arguments of a read-only step_start in the workspace of a temporary repository.
func stepStartArgs(t *testing.T) string {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"agent":     "reviewer",
		"prompt":    "check the change",
		"workspace": stepCallerRepo(t),
		"readOnly":  true,
		"schema":    json.RawMessage(stepCallerSchema),
	})
	if err != nil {
		t.Fatalf("encode step_start arguments: %v", err)
	}
	return string(args)
}

// TestCallerHeadersEverywhereStepStartRefusedFromNoSession runs `orrery tool step_start` from no session against a real
// Steps. The step is refused: the command exits 1 with stderr that names the places a step is started from.
func TestCallerHeadersEverywhereStepStartRefusedFromNoSession(t *testing.T) {
	t.Parallel()
	socket, _ := startStepCallerSteps(t)
	got := runToolCommand(t, envFrom(nil), socket, stepStartArgs(t), "step_start")
	if got.code != exitFailure || got.stdout != "" {
		t.Fatalf("orrery tool step_start = exit %d stdout %q, want exit %d and no stdout; stderr %q",
			got.code, got.stdout, exitFailure, got.stderr)
	}
	for _, want := range []string{"an Orrery session, a pane or a headless session", "where the step's end can return"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr = %q, want it to name %q", got.stderr, want)
		}
	}
}

// TestCallerHeadersEverywhereStepStartFromASessionStartsAStep runs `orrery tool step_start` in a session whose row the
// store holds. The step starts, and the command prints its id and exits 0. The stored step names the session as caller.
func TestCallerHeadersEverywhereStepStartFromASessionStartsAStep(t *testing.T) {
	t.Parallel()
	socket, s := startStepCallerSteps(t)
	engine := store.EngineAdd{ID: "session-7", Dir: "/work", State: "idle", Kind: store.KindEngine}
	if err := s.ApplyEngine(t.Context(), []store.EngineOp{engine}, stepCallerAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	getenv := envFrom(map[string]string{protocol.EnvSession: "session-7"})
	got := runToolCommand(t, getenv, socket, stepStartArgs(t), "step_start")
	if got.code != exitOK || got.stderr != "" {
		t.Fatalf("orrery tool step_start = exit %d stdout %q stderr %q, want exit %d", got.code, got.stdout,
			got.stderr, exitOK)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(got.stdout, "\n")), &started); err != nil {
		t.Fatalf("decode step_start text %q: %v", got.stdout, err)
	}
	if started.ID == "" {
		t.Fatalf("step_start printed %q, want a step id", got.stdout)
	}
	step, err := s.Step(t.Context(), started.ID)
	if err != nil {
		t.Fatalf("Step(%s): %v", started.ID, err)
	}
	if step.Caller != "session-7" {
		t.Fatalf("stored caller of step %s = %q, want %q", started.ID, step.Caller, "session-7")
	}
}
