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

// TestStallReportPulseGateLaunchedWithStallPointPublishesIt launches a gate with a stall point and its run count
// through Launch. The holder's live output carries a pulse that holds the point and the count, and nothing is sampled
// into it yet, so its stall and the time of its sample are zero.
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
	if live.Pulse == nil {
		t.Fatalf("live output %+v has no pulse, want one that holds the stall point", live)
	}
	pulse := live.Pulse
	if want := stallReportPoint.Microseconds(); pulse.StallPointUsec != want {
		t.Errorf("pulse StallPointUsec = %d, want %d", pulse.StallPointUsec, want)
	}
	if pulse.StallPointRuns != stallReportRuns {
		t.Errorf("pulse StallPointRuns = %d, want %d", pulse.StallPointRuns, stallReportRuns)
	}
	if pulse.StallUsec != 0 || !pulse.SampledAt.IsZero() {
		t.Errorf("pulse StallUsec = %d, SampledAt = %v; want zero, since nothing samples the pulse yet",
			pulse.StallUsec, pulse.SampledAt)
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
