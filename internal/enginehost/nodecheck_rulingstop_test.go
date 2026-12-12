package enginehost

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// rulingStopCheckScript is the child of the ruling-stop node check test. It traps QUIT, which a stop sends first, so it
// prints its dump line and exits 0 once it is stopped. Once its trap is set it writes running to the named pipe $READY,
// which the test reads, so the test sends its ruling only after the child is ready and waits on no poll.
const rulingStopCheckScript = `trap 'echo "` + stoppedAttemptDump + `"; exit 0' QUIT; ` +
	`echo running > "$READY"; sleep 3600 >/dev/null 2>&1 & wait`

// TestRulingStopNodeCheckEndStoresTheRuling: a ruling that ends a node check's gate stores the check ended as stopped by
// that ruling, with its reason. It is killed, so its exit is -1 and it timed out, and its output keeps what its child
// wrote after QUIT, in its stdout and in its key lines. The ruling ends the gate, so nothing runs it again.
func TestRulingStopNodeCheckEndStoresTheRuling(t *testing.T) {
	t.Parallel()
	ready := filepath.Join(t.TempDir(), "ready")
	if err := unix.Mkfifo(ready, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", ready, err)
	}
	pools := &rulingGatePools{rulings: make(chan grants.RunStop, 1)}
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Pools = pools
		cfg.Environ = append(cfg.Environ, "READY="+ready)
	})
	argv := []string{"/bin/sh", "-c", rulingStopCheckScript}
	if _, err := f.checks.Run(t.Context(), nodeCheckOf(f.head, 60, argv...)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Opening the pipe for reading waits until the child opens it for writing, and reading it returns once the child
	// has written its line and closed it, so the child is running with its trap set when the ruling is sent.
	pipe, err := os.Open(ready)
	if err != nil {
		t.Fatalf("open %s: %v", ready, err)
	}
	running, err := io.ReadAll(pipe)
	if closeErr := pipe.Close(); err == nil {
		err = closeErr
	}
	if err != nil || string(running) != "running\n" {
		t.Fatalf("child wrote %q, error %v; want running", running, err)
	}
	const reason = "the check hangs on a lock nothing releases"
	pools.rulings <- grants.RunStop{Grant: nodeCheckStored(t, f.st).Grant, End: true, Reason: reason}
	nodeCheckEnded(t, f.ended)

	got := nodeCheckStored(t, f.st)
	if got.State != store.NodeEnded || got.NotRun != "" {
		t.Fatalf("stored check = %+v, want ended and run", got)
	}
	if got.Stopped != reason {
		t.Errorf("stored Stopped = %q, want the ruling's reason %q", got.Stopped, reason)
	}
	if got.Exit != -1 || !got.TimedOut {
		t.Errorf("stored exit %d, timed out %t; want a kill: exit -1 and timed out", got.Exit, got.TimedOut)
	}
	dumped := strings.Contains(got.Stdout, stoppedAttemptDump) && slices.Contains(got.KeyLines, stoppedAttemptDump)
	if !dumped {
		t.Errorf("stored stdout %q and key lines %q, want the dump line %q in both",
			got.Stdout, got.KeyLines, stoppedAttemptDump)
	}
	if want := "Stopped by a ruling: " + reason + "."; got.StoppedLine() != want {
		t.Errorf("StoppedLine = %q, want %q", got.StoppedLine(), want)
	}
	if n := len(pools.requested()); n != 1 {
		t.Errorf("Acquire was called %d times, want 1: the ruling ends the check with no rerun", n)
	}
}
