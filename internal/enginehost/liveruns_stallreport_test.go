package enginehost

import (
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// stallFakeHeld is the held process of a gate under test. It is a hostexec.StallWatcher whose report the test sets with
// change, which closes the channel the watch waits on. Its other hostexec.Held methods are never called.
type stallFakeHeld struct {
	hostexec.Held
	mu      sync.Mutex
	stall   hostexec.Stall
	changed chan struct{}
}

// newStallFakeHeld returns a held process that reports no stall yet.
func newStallFakeHeld() *stallFakeHeld {
	return &stallFakeHeld{changed: make(chan struct{})}
}

// Stall returns the report as it stands and the channel that closes at its next change.
func (h *stallFakeHeld) Stall() (hostexec.Stall, <-chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stall, h.changed
}

// change sets the report to stall and closes the channel of the change it makes.
func (h *stallFakeHeld) change(stall hostexec.Stall) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stall = stall
	close(h.changed)
	h.changed = make(chan struct{})
}

// stallReportCall is one call of the stall report function a LiveRuns under test was given.
type stallReportCall struct {
	grant  string
	report grants.StallReport
}

// stallRunRegister registers a gate under grant in live, attaches held as its process, and returns its registration and
// the func that unregisters it. The watch of the registration's machine never ticks.
func stallRunRegister(
	t *testing.T,
	live *LiveRuns,
	grant string,
	held hostexec.Held,
) (*liveRunEntry, func()) {
	t.Helper()
	unregister := liveRegister(t, live, liveRunEntry{LiveRun: LiveRun{Grant: grant}})
	live.attachTo(grant, held)
	live.mu.Lock()
	entry := live.runs[grant]
	live.mu.Unlock()
	return entry, unregister
}

// TestStallReportLiveReachesReport registers a gate whose process stalls. The stalled report reaches the report
// function with the gate's grant, and with the stall, the stall point and the count of runs the point is read from.
func TestStallReportLiveReachesReport(t *testing.T) {
	t.Parallel()
	reports := make(chan stallReportCall, 4)
	live := NewLiveRuns(func(string, string) {})
	live.ReportStalls(func(grant string, stall grants.StallReport) error {
		reports <- stallReportCall{grant: grant, report: stall}
		return nil
	})
	held := newStallFakeHeld()
	stallRunRegister(t, live, "grant-1", held)

	held.change(
		hostexec.Stall{Stalled: true, Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3},
	)
	got := <-reports
	want := stallReportCall{
		grant:  "grant-1",
		report: grants.StallReport{Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3},
	}
	if got != want {
		t.Fatalf("stall report = %+v, want %+v", got, want)
	}
}

// TestStallReportLiveEndReachesAsEnded registers a gate whose process stalls and then moves on from its stall. The stall
// reaches the report function as stalled, and the change after it reaches the report function as Ended with the same
// grant.
func TestStallReportLiveEndReachesAsEnded(t *testing.T) {
	t.Parallel()
	reports := make(chan stallReportCall, 4)
	live := NewLiveRuns(func(string, string) {})
	live.ReportStalls(func(grant string, stall grants.StallReport) error {
		reports <- stallReportCall{grant: grant, report: stall}
		return nil
	})
	held := newStallFakeHeld()
	stallRunRegister(t, live, "grant-2", held)

	held.change(
		hostexec.Stall{Stalled: true, Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3},
	)
	if got := <-reports; got.report.Ended {
		t.Fatalf("stalled report = %+v, want not Ended", got)
	}
	held.change(hostexec.Stall{Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3})
	got := <-reports
	want := stallReportCall{
		grant: "grant-2",
		report: grants.StallReport{
			Stall:     7 * time.Second,
			Point:     2 * time.Second,
			PointRuns: 3,
			Ended:     true,
		},
	}
	if got != want {
		t.Fatalf("end report = %+v, want %+v", got, want)
	}
}

// TestStallReportLiveNothingAfterUnregister registers a gate whose process stalls, and unregisters it. A stall the
// process reports after the unregister reaches the report function for no gate. The test waits for the stall watch to
// end before it looks at the report function, so a report the watch made would already be there.
func TestStallReportLiveNothingAfterUnregister(t *testing.T) {
	t.Parallel()
	reports := make(chan stallReportCall, 4)
	live := NewLiveRuns(func(string, string) {})
	live.ReportStalls(func(grant string, stall grants.StallReport) error {
		reports <- stallReportCall{grant: grant, report: stall}
		return nil
	})
	held := newStallFakeHeld()
	entry, unregister := stallRunRegister(t, live, "grant-3", held)

	held.change(
		hostexec.Stall{Stalled: true, Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3},
	)
	if got := <-reports; got.grant != "grant-3" {
		t.Fatalf("stall report grant = %q, want grant-3", got.grant)
	}
	unregister()
	held.change(
		hostexec.Stall{Stalled: true, Stall: 9 * time.Second, Point: 2 * time.Second, PointRuns: 3},
	)
	<-entry.stallDone
	select {
	case got := <-reports:
		t.Fatalf(
			"stall report %+v reached the report function after the gate was unregistered",
			got,
		)
	default:
	}
}
