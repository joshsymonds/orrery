package proc

import (
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// leaverStart starts a sleep in its own session, with its stdout discarded, so the sleep holds only the child's
// stderr. It records the sleep's pid in the file named by $1 and waits for that file before the child exits. The
// child must not exit before the leaver has called setsid, or run's group kill takes the leaver down with the child.
const leaverStart = `setsid sh -c 'echo $$ > "$1"; exec sleep 60' sh "$1" >/dev/null &
while [ ! -s "$1" ]; do sleep 0.01; done
`

// A group leaver that holds the stderr pipe makes run close the read end after StopTimeout. The
// copy then fails on that close, and Wait must still report the child's own exit.
func TestWaitReportsChildExitWhenGroupLeaverHoldsOutput(t *testing.T) {
	const stopTimeout = 300 * time.Millisecond
	tests := []struct {
		name        string
		cfg         Config
		body        string
		wantStatus  int
		wantSuccess bool
	}{
		{
			name:        "stderr held exit 0",
			cfg:         Config{StopTimeout: stopTimeout},
			body:        leaverStart + "echo ready >&2\nexit 0\n",
			wantSuccess: true,
		},
		{
			name:       "stderr held exit 5",
			cfg:        Config{StopTimeout: stopTimeout},
			body:       leaverStart + "echo ready >&2\nexit 5\n",
			wantStatus: 5,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "holder.pid")
			p := startWith(t, tt.cfg, tt.body, pidFile)
			<-p.Done()
			holder := readPID(t, pidFile)
			t.Cleanup(func() {
				if err := syscall.Kill(holder, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
					t.Errorf("kill holder %d: %v", holder, err)
				}
			})
			if err := syscall.Kill(holder, 0); err != nil {
				t.Fatalf("holder %d is gone after Done, so the test never held the output open: %v", holder, err)
			}
			err := p.Wait()
			if tt.wantSuccess {
				if err != nil {
					t.Errorf("Wait = %v, want nil for a child that exited 0", err)
				}
				return
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != tt.wantStatus {
				t.Errorf("Wait = %v, want exit status %d", err, tt.wantStatus)
			}
		})
	}
}
