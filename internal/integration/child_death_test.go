package integration_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// heldSummaryScript is a fake claude whose summary run records its pid in held.pid beside it, then becomes a sleep
// that outlives any test, so only a kill ends it.
const heldSummaryScript = `#!/bin/sh
D=$(dirname "$0")
echo $$ > "$D/held.pid.tmp" && mv "$D/held.pid.tmp" "$D/held.pid"
cat > /dev/null
exec sleep 1000
`

// TestOrrerydKilledTakesItsSummaryRun SIGKILLs the controller's node while its summary run is held, and requires the run
// gone once the node is reaped: a killed node runs no cleanup, so only the run's parent-death signal can end it. The
// node runs the pane summaries, as every host's node does, so its summary run is the one held.
func TestOrrerydKilledTakesItsSummaryRun(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	daemon, _, dir := startSummaryDaemon(t, name, heldSummaryScript)
	session := startClaudeSession(t, client, dir, pane, dir)
	session.submitPrompt(t)
	run := waitForPID(t, daemon, filepath.Join(dir, "held.pid"))
	t.Cleanup(func() { _ = syscall.Kill(run, syscall.SIGKILL) })

	hostNode := daemon.node
	hostNode.asked.Store(true)
	if err := hostNode.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL node: %v", err)
	}
	<-hostNode.done
	if !exectest.KilledOrGone(t, run) {
		t.Fatalf("summary run %d outlived its SIGKILLed node", run)
	}
}

// waitForPID waits until a fake claude run of daemon has written its pid file at path, and returns the pid it holds.
// It has no deadline of its own, and fails at once when daemon exits first.
func waitForPID(t *testing.T, daemon *orreryProcess, path string) int {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if convErr != nil {
				t.Fatalf("pid file %s holds %q: %v", path, raw, convErr)
			}
			return pid
		}
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("read %s: %v", path, err)
		}
		select {
		case <-daemon.done:
			t.Fatalf("%s exited before its run wrote %s; stderr %q", daemon.name, path, daemon.stderr.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}
