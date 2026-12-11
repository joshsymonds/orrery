package integration_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// hostAskBound is the bound on one ask of another host's processes, the length of the wait each such ask arms on the
// clock that orreryd reads (grants' remoteAskBound).
const hostAskBound = 15 * time.Second

// hostNoAnswerLog starts the line orreryd writes when a host does not answer an ask of a grant's process, once the
// ask's bound has passed.
const hostNoAnswerLog = "host did not answer"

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

// seedControllerGrant stores, in the fixture's store, a grant of the controller's own host for a live client. The
// start restores the grant and asks the controller's host whether the client lives, and that ask is the one that
// stays open until the clock passes its bound.
func seedControllerGrant(t *testing.T, f *engineFixture) {
	t.Helper()
	ctx := t.Context()
	granted := time.Date(2026, time.December, 8, 9, 0, 0, 0, time.UTC)
	st, err := store.Open(ctx, f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err = st.AddGrant(ctx, store.GrantRow{
		ID: "clock-grant", Project: "clock", Host: testHost, ClientPID: os.Getpid(), Granted: granted,
	}); err != nil {
		t.Fatalf("store the grant: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}
