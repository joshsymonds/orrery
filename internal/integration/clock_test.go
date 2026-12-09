package integration_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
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

// startClockOrreryd starts orreryd with sessions on the fixture's tmux server, on the driven clock of driver, and
// registers its termination at cleanup. It starts as the restart tests start orreryd, with the fake claude and the
// session shell, but it starts no controller node beside it. The start restores the stored grants before the session
// socket listens, and an ask of a grant's host is bounded on the test's clock. The node is what answers those asks, so
// without one the ask of the controller's own host stays open until the test advances the clock.
func startClockOrreryd(t *testing.T, f *engineFixture, driver *clock.Driver) *orreryProcess {
	t.Helper()
	args := []string{
		"--host", testHost, "-L", f.server, "--socket", f.socket, "--claude", f.fakeClaude,
		"--sessions", "--session-shell", f.shell,
	}
	daemon := launchProcess(t, "orreryd", clockEnv(f.env, driver), false, args...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("orreryd log: %s", daemon.logPath)
		}
	})
	t.Cleanup(func() { terminate(daemon) })
	return daemon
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

// TestClockOrrerydHostAskWaitsOnTheTestClock checks that the bound of an ask of a host's processes, which orreryd makes
// when it restores a grant, is a wait on the test's clock. While the test holds the clock still, the ask stays open and
// orreryd logs no line that the host did not answer. Once the test advances the clock past the bound, the line appears.
func TestClockOrrerydHostAskWaitsOnTheTestClock(t *testing.T) {
	t.Parallel()
	f := newEngineFixture(t)
	driver := newClockDriver(t)
	seedControllerGrant(t, f)
	daemon := startClockOrreryd(t, f, driver)
	t.Logf("orreryd started with %s, on the test clock %s", clock.Env, driver.Path())

	// The wait ends once orreryd has armed it, or at once when orreryd exits, so the wait does not outlast a daemon that
	// has died.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		<-daemon.done
		cancel()
	}()
	length, err := driver.AwaitWait(ctx, hostAskBound)
	if err != nil {
		t.Fatalf("orreryd armed no wait of %v on the test clock: %v; stderr %q",
			hostAskBound, err, daemon.stderr.String())
	}
	t.Logf("orreryd armed a wait of %v on the test clock, the bound of its ask of the host", length)
	if strings.Contains(daemon.stderr.String(), hostNoAnswerLog) {
		t.Fatalf("orreryd logged that the host did not answer while the test held its clock; stderr %q",
			daemon.stderr.String())
	}
	t.Logf("orreryd's log has no %q line while the test holds the clock", hostNoAnswerLog)

	if err = driver.Advance(length); err != nil {
		t.Fatalf("advance the test clock past the bound: %v", err)
	}
	t.Logf("the test advanced its clock %v, past the bound of the ask", length)
	waittest.Until(t, daemon.done, "orreryd logs that the host did not answer", func() bool {
		return strings.Contains(daemon.stderr.String(), hostNoAnswerLog)
	})
	t.Logf("orreryd logged %q once the test clock passed the bound", hostNoAnswerLog)
}
