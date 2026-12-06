package grants

import (
	"errors"
	"time"
)

// errExceptionalNotBuilt is what the exceptional-run methods return until the exceptional-run watch is built.
var errExceptionalNotBuilt = errors.New("exceptional run watch is not built yet")

// RunMark is the mark the exceptional-run watch puts on a granted run that has passed one of its points: MarkFailure
// once it passes the failure point, and MarkDisaster once it passes the disaster point. A BoardRun carries its mark.
type RunMark string

// The marks a run takes. MarkFailure is a run past its failure point, and MarkDisaster a run past its disaster point.
const (
	MarkFailure  RunMark = "failure"
	MarkDisaster RunMark = "disaster"
)

// ErrNotRunning reports that the grant a RunStop or a LookAgain names is not a granted run, so there is nothing to stop
// or to look at again.
var ErrNotRunning = errors.New("run not running")

// ExceptionalPoints returns the two points of a run whose normal time is normal, as offsets from the time the run
// began. failure is the longer of 2×normal and normal+4m. disaster is the earlier of 6×normal and normal+25m, and it is
// never before failure.
func ExceptionalPoints(_ time.Duration) (failure, disaster time.Duration) {
	// Stub: the points stay zero until the exceptional-run watch is built.
	return 0, 0
}

// NormalQuery is what Config.Normal is asked for: the normal run time of a run of Kind for Project, running Argv in
// Workspace on Machine. Machine is empty until the run reports the machine it runs on.
type NormalQuery struct {
	Project   string
	Kind      Kind
	Argv      []string
	Workspace string
	Machine   string
}

// RunStop is the ruling that stops the granted run Grant. Host says where the run goes next: an empty Host reruns it on
// its own host, and a host name moves the rerun there. End ends the run with no rerun. Reason says why the run is
// stopped. The Acquire call that holds the grant receives the ruling as Event.Ruled.
type RunStop struct {
	Grant  string
	Host   string
	Reason string
	End    bool
}
