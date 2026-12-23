package main

import (
	"bufio"
	"net/http"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/protocol"
)

// envFrom returns a getenv that reads values and returns "" for every other name.
func envFrom(values map[string]string) func(string) string {
	return func(name string) string {
		return values[name]
	}
}

// startCallerRun runs `orrery args` on its own goroutine with pipes for stdin and stdout and with getenv as its
// environment. The command closes stdout when it returns.
func startCallerRun(t *testing.T, getenv func(string) string, args ...string) *mcpRun {
	t.Helper()
	stdinR, stdinW := mustPipe(t)
	stdoutR, stdoutW := mustPipe(t)
	r := &mcpRun{t: t, stdin: stdinW, stdout: stdoutR, lines: bufio.NewReader(stdoutR), done: make(chan int, 1)}
	t.Cleanup(func() {
		closeFile(t, stdinW)
		closeFile(t, stdoutR)
	})
	go func() {
		code := run(args, stdinR, stdoutW, &r.stderr, getenv)
		closeFile(t, stdoutW)
		closeFile(t, stdinR)
		r.done <- code
	}()
	return r
}

// callMCPCronList serves a Crons fake and runs `orrery --socket S mcp` with getenv as its environment. It calls
// cron_list over MCP, checks that the call answers with the fake's text and that the command exits 0, and returns the
// request headers of the CronCall call.
func callMCPCronList(t *testing.T, getenv func(string) string) http.Header {
	t.Helper()
	crons := &cronCalls{reason: "No scheduled jobs."}
	cmd := startCallerRun(t, getenv, "--socket", startCronDaemon(t, crons), "mcp")

	cmd.send(mcpInitialize)
	requireResult(t, cmd.receive(), 1)
	cmd.send(mcpInitialized)
	cmd.send(mcpCronList)
	if result := requireResult(t, cmd.receive(), 3); !strings.Contains(string(result), crons.reason) {
		t.Fatalf("cron_list result %s does not carry %q", result, crons.reason)
	}

	if code := cmd.finish(); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", code, cmd.stderr.String())
	}
	header := crons.lastHeader()
	if header == nil {
		t.Fatal("crons service received no CronCall call")
	}
	return header
}

// TestMCPSendsSessionHeader runs `orrery mcp` in a session that orrery started and checks that the Crons service
// receives the session as Orrery-Session.
func TestMCPSendsSessionHeader(t *testing.T) {
	t.Parallel()
	header := callMCPCronList(t, envFrom(map[string]string{protocol.EnvSession: "session-7"}))
	if got := header.Get(protocol.HeaderSession); got != "session-7" {
		t.Fatalf("%s = %q, want %q", protocol.HeaderSession, got, "session-7")
	}
}

// TestMCPSendsTmuxHeaders runs `orrery mcp` in a session in tmux and checks that the Crons service receives the TMUX
// and TMUX_PANE of the session as Orrery-Tmux and Orrery-Tmux-Pane.
func TestMCPSendsTmuxHeaders(t *testing.T) {
	t.Parallel()
	header := callMCPCronList(t, envFrom(map[string]string{
		"TMUX": "/tmp/tmux-1000/orrery-test,4242,0", "TMUX_PANE": "%3",
	}))
	if got := header.Get(protocol.HeaderTmux); got != "/tmp/tmux-1000/orrery-test,4242,0" {
		t.Fatalf("%s = %q, want the TMUX of the session", protocol.HeaderTmux, got)
	}
	if got := header.Get(protocol.HeaderTmuxPane); got != "%3" {
		t.Fatalf("%s = %q, want %q", protocol.HeaderTmuxPane, got, "%3")
	}
}
