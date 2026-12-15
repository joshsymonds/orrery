package integration_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// remotePoll is the length of the wait a watch of another host's grant arms before each ask of that host, on the clock
// that orreryd reads (grants' remotePoll).
const remotePoll = 10 * time.Second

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

// driveRecoveryNode advances the surviving node independently of the daemon and
// its grant deadlines. Wait for the first heartbeat timer before advancing. On
// restart the session listener is back, so a heartbeat interval also covers the
// broken Take stream's reconnect delay. Follow keeps subsequent timers live.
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

// seedControllerGrant stores, in the fixture's store, a grant of the controller's own host for a live client and a
// holder that has no lock. The grant names no pools, so its Pools is the JSON of an empty pool list, which the restore
// decodes. The restart keeps the grant, since its client lives, and the grant's watch of its holder asks the
// controller's host about the holder once remotePoll has passed on the clock.
func seedControllerGrant(t *testing.T, f *engineFixture) {
	t.Helper()
	ctx := t.Context()
	granted := time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC)
	st, err := store.Open(ctx, f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err = st.AddGrant(ctx, store.GrantRow{
		ID:        "clock-grant",
		Project:   "clock",
		Host:      testHost,
		ClientPID: os.Getpid(),
		Holder:    filepath.Join(f.root, "holder"),
		Pools:     "[]",
		Granted:   granted,
	}); err != nil {
		t.Fatalf("store the grant: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}
