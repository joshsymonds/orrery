package main

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// retryClock is an rpcretry.Clock whose time moves only when a retry waits: each wait advances the time by the wait.
type retryClock struct {
	now   time.Time
	waits []time.Duration
}

// newRetryClock returns a retryClock at the Unix epoch.
func newRetryClock() *retryClock {
	return &retryClock{now: time.Unix(0, 0)}
}

// Now returns the clock's time.
func (c *retryClock) Now() time.Time {
	return c.now
}

// After records the wait, advances the time by it, and returns a channel that has already fired.
func (c *retryClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	c.now = c.now.Add(d)
	fired := make(chan time.Time, 1)
	fired <- c.now
	return fired
}

// TestRetryClockWaitsOutTheWindowOnAMissingDaemon runs `orrery session say` through run to a daemon socket that does not
// exist, on a clock that counts its waits. Each attempt never connects, so the call is retried until rpcretry.Window has
// passed on the clock, then exits 1. The waits the clock counted cover exactly rpcretry.Window.
func TestRetryClockWaitsOutTheWindowOnAMissingDaemon(t *testing.T) {
	t.Parallel()
	daemon := filepath.Join(t.TempDir(), "orreryd.sock")
	clock := newRetryClock()
	var stdout, stderr bytes.Buffer
	code := runWithClock([]string{"--socket", daemon, "session", "say", "some-session", "hello"}, nil, &stdout, &stderr,
		envFrom(nil), clock)
	var total time.Duration
	for _, wait := range clock.waits {
		total += wait
	}
	t.Logf("exit %d after %d waits on the fake clock, covering %s; rpcretry.Window %s; stderr %q", code,
		len(clock.waits), total, rpcretry.Window, stderr.String())
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d", code, exitFailure)
	}
	if len(clock.waits) == 0 {
		t.Fatalf("the retries waited %d times, want some", len(clock.waits))
	}
	if total != rpcretry.Window {
		t.Errorf("the waits covered %s, want rpcretry.Window %s", total, rpcretry.Window)
	}
}
