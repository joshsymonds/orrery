package fleetctl_test

import (
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/store"
)

// reachTimers is the After of a test Keeper. Each timer it starts is a channel that the test fires by closing it, so no
// real timer runs, and it keeps each duration the Keeper asked for, in order.
type reachTimers struct {
	mu        sync.Mutex
	durations []time.Duration
	fires     []chan time.Time
}

// After starts a timer of duration d, which the test fires with fire.
func (r *reachTimers) After(d time.Duration) <-chan time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	fire := make(chan time.Time)
	r.durations = append(r.durations, d)
	r.fires = append(r.fires, fire)
	return fire
}

// fire fires the i-th timer the Keeper started. It fails the test when the Keeper has not started that many.
func (r *reachTimers) fire(t *testing.T, i int) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if i >= len(r.fires) {
		t.Fatalf("the Keeper started %d timers, want timer %d to fire", len(r.fires), i)
	}
	close(r.fires[i])
}

// last returns the duration of the timer the Keeper started last. It fails the test when it has started none.
func (r *reachTimers) last(t *testing.T) time.Duration {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.durations) == 0 {
		t.Fatalf("the Keeper started no timer")
	}
	return r.durations[len(r.durations)-1]
}

// reachKeeper returns a Keeper over a new store, on the fake clock and the fake timers, with the store and the timers.
func reachKeeper(t *testing.T) (*fleetctl.Keeper, *store.Store, *fakeClock, *reachTimers) {
	t.Helper()
	st, _ := openKeeperStore(t)
	clock := &fakeClock{now: time.Unix(keeperStart, 0)}
	timers := &reachTimers{}
	keeper := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now, After: timers.After})
	return keeper, st, clock, timers
}

// isClosed reports whether ch is closed now.
func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// TestKeeperReachHeardWithin60s checks that Heard returns the time of the last report, or the zero time before any, and
// that a host heard 60 s ago reads reachable while one heard 61 s ago reads unreachable.
func TestKeeperReachHeardWithin60s(t *testing.T) {
	t.Parallel()
	keeper, _, clock, _ := reachKeeper(t)
	if heard := keeper.Heard(keeperHost); !heard.IsZero() {
		t.Fatalf("Heard before any report = %v, want the zero time", heard)
	}

	mustReport(t, keeper, heartbeatReport())
	heard := clock.now
	if got := keeper.Heard(keeperHost); !got.Equal(heard) {
		t.Fatalf("Heard = %v, want the controller's clock at the report %v", got, heard)
	}

	clock.now = heard.Add(60 * time.Second)
	if reachable, _ := keeper.Reach(keeperHost); !reachable {
		t.Errorf("Reach 60 s after the host was heard = unreachable, want reachable")
	}
	clock.now = heard.Add(61 * time.Second)
	if reachable, _ := keeper.Reach(keeperHost); reachable {
		t.Errorf("Reach 61 s after the host was heard = reachable, want unreachable")
	}
}

// TestKeeperReachChangesOnSilence checks that the reach of a host changes when OfflineAfter has passed since its last
// report, timed from that report. A report that leaves the host reachable closes nothing, and moves the deadline forward.
func TestKeeperReachChangesOnSilence(t *testing.T) {
	t.Parallel()
	keeper, _, clock, timers := reachKeeper(t)
	mustReport(t, keeper, heartbeatReport())
	reachable, changed := keeper.Reach(keeperHost)
	if !reachable {
		t.Fatalf("Reach after a heartbeat = unreachable, want reachable")
	}

	clock.now = clock.now.Add(30 * time.Second)
	mustReport(t, keeper, heartbeatReport())
	if isClosed(changed) {
		t.Fatalf("a report that leaves the host reachable closed its channel")
	}
	if got := timers.last(t); got != fleetctl.OfflineAfter {
		t.Fatalf("the timer of the last report lasts %v, want OfflineAfter %v", got, fleetctl.OfflineAfter)
	}

	// Timer 1 is the one the second report armed. The first report's timer, timer 0, was replaced.
	timers.fire(t, 1)
	<-changed
	clock.now = clock.now.Add(61 * time.Second)
	if reachable, _ := keeper.Reach(keeperHost); reachable {
		t.Errorf("Reach after OfflineAfter of silence = reachable, want unreachable")
	}
}

// TestKeeperReachChangesOnReturn checks that the reach of a host changes back when a report arrives after a silence,
// whether a heartbeat or a pane report, and that a report while the host is reachable closes nothing. A host that has
// never reported is unreachable, and its first report is such a change.
func TestKeeperReachChangesOnReturn(t *testing.T) {
	t.Parallel()
	keeper, _, clock, timers := reachKeeper(t)
	reachable, unheard := keeper.Reach(keeperHost)
	if reachable {
		t.Fatalf("Reach before any report = reachable, want unreachable")
	}

	mustReport(t, keeper, heartbeatReport())
	if !isClosed(unheard) {
		t.Fatalf("the first report did not close the channel of the host that had never reported")
	}

	reachable, changed := keeper.Reach(keeperHost)
	if !reachable {
		t.Fatalf("Reach after the first report = unreachable, want reachable")
	}
	clock.now = clock.now.Add(61 * time.Second)
	timers.fire(t, 0)
	<-changed
	reachable, silent := keeper.Reach(keeperHost)
	if reachable {
		t.Fatalf("Reach after a silence of 61 s = reachable, want unreachable")
	}

	clock.now = clock.now.Add(time.Minute)
	pane := hostPane("", "%1", "synthetic-a", "working")
	mustReport(t, keeper, paneReportRequest(pane, nil))
	if !isClosed(silent) {
		t.Fatalf("a pane report after the silence did not close the channel")
	}
	reachable, back := keeper.Reach(keeperHost)
	if !reachable {
		t.Fatalf("Reach after the pane report = unreachable, want reachable")
	}

	clock.now = clock.now.Add(10 * time.Second)
	mustReport(t, keeper, heartbeatReport(pane))
	if isClosed(back) {
		t.Errorf("a heartbeat while the host is reachable closed its channel")
	}
}

// TestKeeperReachHeardAfterRestart checks that a Keeper started over a store that holds a host's heartbeat reads the host
// as heard at the time the store keeps, so a restart does not make a host that reported unheard.
func TestKeeperReachHeardAfterRestart(t *testing.T) {
	t.Parallel()
	keeper, st, clock, timers := reachKeeper(t)
	mustReport(t, keeper, heartbeatReport())
	heard := clock.now

	restarted := fleetctl.New(fleetctl.Config{Store: st, Now: clock.Now, After: timers.After})
	if got := restarted.Heard(keeperHost); !got.Equal(heard) {
		t.Errorf("Heard after a restart = %v, want %v, the time the store keeps", got, heard)
	}
	clock.now = heard.Add(30 * time.Second)
	if reachable, _ := restarted.Reach(keeperHost); !reachable {
		t.Errorf("Reach 30 s after a restart = unreachable, want reachable")
	}
}
