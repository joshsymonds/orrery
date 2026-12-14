package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

type delayedCleanupHost struct {
	hostexec.Host
	pending chan string
	ack     chan struct{}
}

func (h *delayedCleanupHost) KillLeftovers(string) error { return context.DeadlineExceeded }
func (h *delayedCleanupHost) KillLeftoversContext(ctx context.Context, dir string) error {
	h.pending <- dir
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.ack:
		return h.Host.KillLeftovers(dir)
	}
}
func TestGatePendingCleanup(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "late", true: "restart"}[restart], func(t *testing.T) {
			t.Parallel()
			h := &delayedCleanupHost{Host: gateTestHost(), pending: make(chan string, 2), ack: make(chan struct{})}
			dir := t.TempDir()
			run := gateRun{
				Host:     h,
				Dir:      dir,
				StateDir: gateShortStateDir(t),
				Name:     "pending",
				Limit:    time.Minute,
				Argv:     []string{"/bin/sh", "-c", "echo once >> count; echo proof; exit 3"},
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			released := make(chan struct{}, 2)
			drop := make(chan error)
			defer close(drop)
			pools := &fakeGatePools{drop: drop, onEnd: func() { released <- struct{}{} }}
			done := make(chan struct{})
			var result gateResult
			var err error
			go func() { defer close(done); result, err = runGrantedGate(ctx, pools, gateGrantRequest(), run) }()
			select {
			case path := <-h.pending:
				if record := gateReadExit(t, path); record.Code != 3 {
					t.Fatalf("pending exit = %v", record)
				}
			case <-done:
				t.Fatalf("lost result before cleanup: %v", err)
			}
			select {
			case <-released:
				t.Fatal("early grant release")
			default:
			}
			if restart {
				cancel(errGateDetach)
				<-done
				if !errors.Is(err, errGateDetach) {
					t.Fatalf("detach: %v", err)
				}
				close(h.ack)
				result, err = readoptGrantedGate(t.Context(), pools, gateGrantRequest(), run, "grant-1")
			} else {
				close(h.ack)
				<-done
			}
			if err != nil || result.Exit != 3 || !strings.Contains(result.Stdout, "proof") {
				t.Fatalf("result %+v, err %v", result, err)
			}
			if data, readErr := os.ReadFile(filepath.Join(dir, "count")); readErr != nil || string(data) != "once\n" {
				t.Fatalf("execution count %q, %v", data, readErr)
			}
		})
	}
}

type interruptedCleanup struct {
	hostexec.Host
	calls int
}

func (h *interruptedCleanup) KillLeftoversContext(context.Context, string) error {
	h.calls++
	if h.calls == 1 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestGatePendingCleanupReconcilesWithoutControllerRestart(t *testing.T) {
	t.Parallel()
	h := &interruptedCleanup{Host: gateTestHost()}
	tick := make(chan time.Time)
	close(tick)
	plan := gatePlan{
		host:   h,
		dir:    "test",
		logger: gateLedger{}.log(),
		after:  func(time.Duration) <-chan time.Time { return tick },
	}
	if err := finishExitedGate(t.Context(), plan, nil); err != nil || h.calls != 2 {
		t.Fatalf("cleanup calls %d, outcome %v", h.calls, err)
	}
}
