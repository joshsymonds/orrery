package holder

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/waittest"
)

const (
	// stallReportPoint is the stall point the pulse tests launch their gate with.
	stallReportPoint = 2 * time.Second
	// stallReportRuns is the number of passing runs the pulse tests launch their gate's stall point with.
	stallReportRuns = 3
)

// awaitLiveWritten waits until the holder in dir has written LiveFileName, and returns what it wrote. The holder writes
// it once a second on its own clock, so the wait is for work the holder does on its own, which waittest polls for.
func awaitLiveWritten(t *testing.T, dir string) LiveOutput {
	t.Helper()
	var live LiveOutput
	waittest.Until(t, nil, LiveFileName+" in "+dir, func() bool {
		var found bool
		live, found = readLive(t, dir)
		return found
	})
	return live
}

// TestStallReportPulseGateLaunchedWithStallPointPublishesIt launches a gate with a stall point and its run count through
// Launch, with no scope of its own. The holder's live output carries no pulse: a holder publishes one only from a scope
// of its own, which its samples fill. The stall point a sampled pulse carries is shown by the HolderPulse tests.
func TestStallReportPulseGateLaunchedWithStallPointPublishesIt(t *testing.T) {
	root := launchRoot(t)
	child := launchGateChild(t, "exit 0")
	mustLaunch(t, LaunchConfig{
		StateDir:       root,
		Session:        testSession,
		Child:          child,
		GateLimit:      launchGateLimit,
		StallPoint:     stallReportPoint,
		StallPointRuns: stallReportRuns,
	})

	live := awaitLiveWritten(t, sessionDirOf(t, root))
	if live.Pulse != nil {
		t.Errorf("pulse = %+v, want none for a gate launched with a stall point and no scope of its own", *live.Pulse)
	}
}

// TestStallReportPulseGateLaunchedWithoutStallPointPublishesNoPulse launches a gate with no stall point. The holder
// writes its live output, which has no pulse at all.
func TestStallReportPulseGateLaunchedWithoutStallPointPublishesNoPulse(t *testing.T) {
	root := launchRoot(t)
	child := launchGateChild(t, "exit 0")
	mustLaunch(t, LaunchConfig{StateDir: root, Session: testSession, Child: child, GateLimit: launchGateLimit})

	live := awaitLiveWritten(t, sessionDirOf(t, root))
	if live.Pulse != nil {
		t.Errorf("pulse = %+v, want none for a gate launched with no stall point", *live.Pulse)
	}
}
