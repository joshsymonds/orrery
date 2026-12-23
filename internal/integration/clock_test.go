package integration_test

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetctl"
)

// newClockDriver returns the Driver of a test's driven clock. The clock is a file in a directory the test owns, and
// begins at clockStart, a fixed time of the test's own.
func newClockDriver(t *testing.T) *clock.Driver {
	t.Helper()
	clockStart := time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC)
	driver, err := clock.NewDriver(t.TempDir(), clockStart)
	if err != nil {
		t.Fatalf("make the driven clock: %v", err)
	}
	return driver
}

// clockEnv returns the environment of a process that reads the driven clock of driver: env with the Driver's entry
// appended. The rig's environments are built by scrubbedEnv, which unsets every ORRERY_ variable, so the entry is
// appended after that, and it is the last entry that names ORRERY_CLOCK.
func clockEnv(env []string, driver *clock.Driver) []string {
	return append(slices.Clone(env), driver.Env())
}

// driveRecoveryNode advances the surviving node independently of the daemon. Wait for the first heartbeat timer before
// advancing. On restart the session listener is back, so a heartbeat interval also covers the broken Take stream's
// reconnect delay. Follow keeps subsequent timers live.
func driveRecoveryNode(t *testing.T, driver *clock.Driver, node *orreryProcess) {
	t.Helper()
	if node != nil {
		if err := driver.AwaitWaitOf(t.Context(), fleetctl.HeartbeatInterval); err != nil {
			t.Fatalf("await node heartbeat timer: %v", err)
		}
		followWallClock(t, driver, node)
	}
	if err := driver.Advance(fleetctl.HeartbeatInterval); err != nil {
		t.Fatalf("advance node clock: %v", err)
	}
}
