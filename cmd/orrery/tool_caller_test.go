package main

import (
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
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
