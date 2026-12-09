package main

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// nodeRestartSession is the session that the restart tests launch.
const nodeRestartSession = "restart-turns"

// nodeRestartFakeClaude stands in for claude. It echoes each stdin line that begins with turn, so that each turn the
// test writes is one stdout line, and it ignores the other lines the session sends it.
const nodeRestartFakeClaude = `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    turn*) printf '%s\n' "$line" ;;
  esac
done
`

// nodeRestartStdout reads a session's stdout one byte at a time, so that offset is exactly the stdout the reader has
// read to, which is the offset a reattach resumes at.
type nodeRestartStdout struct {
	r      io.Reader
	offset int64
}

// expect reads the next line of stdout, and fails the test unless the line is want.
func (s *nodeRestartStdout) expect(t *testing.T, want string) {
	t.Helper()
	var line []byte
	var b [1]byte
	for {
		if _, err := io.ReadFull(s.r, b[:]); err != nil {
			t.Fatalf("read stdout after %q: %v", line, err)
		}
		s.offset++
		if b[0] == '\n' {
			break
		}
		line = append(line, b[0])
	}
	if string(line) != want {
		t.Fatalf("stdout line = %q, want %q", line, want)
	}
}

// nodeRestartClaude writes the fake claude that the agents' sessions run, and returns its path.
func nodeRestartClaude(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, path, []byte(nodeRestartFakeClaude), 0o700)
	return path
}

// nodeRestartStart launches the session through a first agent over a state directory of its own, and attaches to it at
// offset 0. Its agent lists panes on server. It returns the state directory, the first agent, the session's process and
// the reader of its stdout. The session's holder is ended when the test ends.
func nodeRestartStart(
	t *testing.T, server tmuxctl.Server,
) (string, nodeAgentRun, holderhost.Process, *nodeRestartStdout) {
	t.Helper()
	stateDir := shortStateDir(t)
	dir := sessionDirOf(t, stateDir, nodeRestartSession)
	t.Cleanup(func() {
		if err := holder.Kill(context.WithoutCancel(t.Context()), dir); err != nil {
			t.Errorf("kill the holder of %s: %v", nodeRestartSession, err)
		}
	})
	first := startNodeAgentOn(t, startNodeAgentController(t), server, stateDir, nodeRestartClaude(t))
	first.awaitNodeHeard(t)
	sess, err := first.host.Launch(t.Context(), holderhost.Spec{Session: nodeRestartSession, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if err = sess.Detach(); err != nil {
		t.Fatalf("detach the launched session: %v", err)
	}
	first.awaitNodeHeard(t)
	process, _, err := first.host.Reattach(t.Context(), nodeRestartSession, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	return stateDir, first, process, &nodeRestartStdout{r: process.Stdout()}
}

// nodeRestartTurn writes turn to the session's stdin, and reads the stdout line that the turn's echo makes.
func nodeRestartTurn(t *testing.T, process holderhost.Process, stdout *nodeRestartStdout, turn string) {
	t.Helper()
	if _, err := process.Stdin().Write([]byte(turn + "\n")); err != nil {
		t.Fatalf("write %s: %v", turn, err)
	}
	stdout.expect(t, turn)
}

// nodeRestartRequireLive fails the test unless the session's holder is live, which is the state a restart leaves it in.
func nodeRestartRequireLive(t *testing.T, stateDir string) {
	t.Helper()
	live, err := holder.Live(sessionDirOf(t, stateDir, nodeRestartSession))
	if err != nil {
		t.Fatalf("check the holder: %v", err)
	}
	if !live {
		t.Fatalf("holder of %s ended with the first agent, want it live", nodeRestartSession)
	}
}

// TestNodeRestartKeepsADetachedSession launches a session through an agent and reads its first turn, then detaches and
// stops the agent. The holder stays live. A restarted agent over the same state directory finds the holder, and the
// controller reattaches through it at the offset it had read to, so the next turns continue stdout, each seen once.
func TestNodeRestartKeepsADetachedSession(t *testing.T) {
	server := nodeTestTmux(t)
	stateDir, first, process, stdout := nodeRestartStart(t, server)
	nodeRestartTurn(t, process, stdout, "turn one")
	if err := process.Detach(); err != nil {
		t.Fatalf("detach before the restart: %v", err)
	}
	if err := first.stop(); err != nil {
		t.Fatalf("stop the first agent: %v", err)
	}
	nodeRestartRequireLive(t, stateDir)

	second := startNodeAgentOn(t, first.ctl, server, stateDir, nodeRestartClaude(t))
	second.awaitNodeHeard(t)
	process, _, err := second.host.Reattach(t.Context(), nodeRestartSession, stdout.offset, holder.WireVersion)
	if err != nil {
		t.Fatalf("reattach through the restarted agent: %v", err)
	}
	stdout.r = process.Stdout()
	nodeRestartTurn(t, process, stdout, "turn two")
	nodeRestartTurn(t, process, stdout, "turn three")
	if err = process.Detach(); err != nil {
		t.Fatalf("detach the reattached session: %v", err)
	}
}

// TestNodeRestartResumesAnAttachedSession keeps the controller attached while its agent stops, so the agent's splice is
// cut under it. A turn it wrote that it had not read yet is spooled by the holder while no agent serves it. The
// restarted agent keeps the holder, and the controller reattaches at the offset it had read to, so the turn it had not
// read is delivered once, followed by the next turn.
func TestNodeRestartResumesAnAttachedSession(t *testing.T) {
	server := nodeTestTmux(t)
	stateDir, first, process, stdout := nodeRestartStart(t, server)
	nodeRestartTurn(t, process, stdout, "turn one")
	if _, err := process.Stdin().Write([]byte("turn two\n")); err != nil {
		t.Fatalf("write turn two: %v", err)
	}
	if err := first.stop(); err != nil {
		t.Fatalf("stop the first agent: %v", err)
	}
	nodeRestartRequireLive(t, stateDir)
	if err := process.Detach(); err != nil {
		t.Fatalf("detach the controller of the first agent: %v", err)
	}

	second := startNodeAgentOn(t, first.ctl, server, stateDir, nodeRestartClaude(t))
	second.awaitNodeHeard(t)
	process, _, err := second.host.Reattach(t.Context(), nodeRestartSession, stdout.offset, holder.WireVersion)
	if err != nil {
		t.Fatalf("reattach through the restarted agent: %v", err)
	}
	stdout.r = process.Stdout()
	stdout.expect(t, "turn two")
	nodeRestartTurn(t, process, stdout, "turn three")
	if err = process.Detach(); err != nil {
		t.Fatalf("detach the reattached session: %v", err)
	}
}
