package enginehost

import (
	"os"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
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

// stallReportHost is the host of the granted run the broker test stores, and the host its broker controls.
const stallReportHost = "stall-host"

// TestStallReportLiveWakesBrokerForGrant gives a real broker a granted run, and a LiveRuns whose stall reports go to that
// broker. The gate's held process stalls for 7s past a stall point of 2s read from 3 runs, and the stall reaches the
// broker for the run's grant: the warden is woken with WakeExceptional for the run, and the run's WokenRun names the
// stall, the point and the count. The broker wakes the warden for other reasons too, so the test passes over each wake
// that names no such run, and waits for the one that does.
func TestStallReportLiveWakesBrokerForGrant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, _ := openStore(t)
	const grant = "stall-grant"
	row := store.GrantRow{
		ID:        grant,
		Project:   "orrery",
		Host:      stallReportHost,
		ClientPID: os.Getpid(),
		Pools:     `[{"name":"gate","host":"` + stallReportHost + `","cap":1,"members":["gate-1"]}]`,
		Members:   []store.GrantMember{{Host: stallReportHost, Pool: "gate", Member: "gate-1"}},
		Granted:   fixedClock(),
	}
	if err := st.AddGrant(ctx, row); err != nil {
		t.Fatalf("store the granted run: %v", err)
	}
	wakes := make(chan grants.WardenWake, 16)
	broker := grants.NewBroker(grants.Config{
		Host:      stallReportHost,
		Store:     st,
		Now:       fixedClock,
		Alive:     func(int, int64) bool { return true },
		AfterFunc: func(time.Duration, func()) func() bool { return func() bool { return true } },
		Wake: func(w grants.WardenWake) {
			select {
			case wakes <- w:
			case <-ctx.Done():
			}
		},
	})
	t.Cleanup(broker.Close)
	if err := broker.Restore(ctx); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	// The report function calls the broker and sends the error ReportStall returns, so the test sees the result before it
	// waits for a wake. A nil error means the wake for the grant is already queued.
	reported := make(chan error, 1)
	live := NewLiveRuns(func(string, string) {})
	live.ReportStalls(func(grant string, stall grants.StallReport) error {
		err := broker.ReportStall(grant, stall)
		reported <- err
		return err
	})
	held := newStallFakeHeld()
	stallRunRegister(t, live, grant, held)
	held.change(hostexec.Stall{Stalled: true, Stall: 7 * time.Second, Point: 2 * time.Second, PointRuns: 3})

	select {
	case err := <-reported:
		if err != nil {
			t.Fatalf("ReportStall for grant %s: %v", grant, err)
		}
	case <-ctx.Done():
		t.Fatalf("no stall report reached the broker before the test ended: %v", ctx.Err())
	}

	wantRuns := []grants.WokenRun{{
		Grant: grant, For: grants.WakeForStall, Stall: 7 * time.Second, StallPoint: 2 * time.Second, StallPointRuns: 3,
	}}
	for {
		select {
		case w := <-wakes:
			if !slices.ContainsFunc(w.Runs, func(r grants.WokenRun) bool {
				return r.Grant == grant && r.For == grants.WakeForStall
			}) {
				continue
			}
			if !reflect.DeepEqual(w.Reasons, []grants.WakeReason{grants.WakeExceptional}) ||
				!reflect.DeepEqual(w.Runs, wantRuns) {
				t.Fatalf("wake for grant %s = %+v, want WakeExceptional for %+v", grant, w, wantRuns)
			}
			return
		case <-ctx.Done():
			t.Fatalf("no wake named grant %s before the test ended: %v", grant, ctx.Err())
		}
	}
}
