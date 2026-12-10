package enginehost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// wauClientPID is the pid of the client the grant of a watch-ask test runs for. It is invented: the client lives on
// spawnRemote, so the controller never reads it.
const wauClientPID = 4242

// wauPast is how far the fake clock of a watch-ask test moves on, well past the 15 seconds a bounded ask would have had.
const wauPast = time.Minute

// wauClock is the AfterFunc of the broker in the watch-ask tests. Each wait the broker arms is announced on arms with its
// delay, and advance moves the clock on, firing each armed wait whose time has come and that no stop ended.
type wauClock struct {
	arms chan time.Duration

	mu    sync.Mutex
	now   time.Duration
	waits []*wauWait
}

// wauWait is one wait the broker armed: when it is due on the clock, its function, and whether it has fired or stopped.
type wauWait struct {
	at   time.Duration
	f    func()
	over bool
}

// newWauClock returns a wauClock with no wait armed.
func newWauClock() *wauClock {
	return &wauClock{arms: make(chan time.Duration, 64)}
}

// after arms f to run once the clock has moved d on, and announces d on arms. Its stop ends the wait, and reports whether
// it did so before the wait fired, as time.Timer.Stop does.
func (c *wauClock) after(d time.Duration, f func()) func() bool {
	c.mu.Lock()
	w := &wauWait{at: c.now + d, f: f}
	c.waits = append(c.waits, w)
	c.mu.Unlock()
	c.arms <- d
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		if w.over {
			return false
		}
		w.over = true
		return true
	}
}

// advance moves the clock on by d, and fires each armed wait the clock has reached.
func (c *wauClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	var due []func()
	for _, w := range c.waits {
		if !w.over && w.at <= c.now {
			w.over = true
			due = append(due, w.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

// wauGrantRow is the stored grant of a watch-ask test: a grant of spawnRemote whose client runs on spawnRemote and that
// names no holder. The broker keeps it on Restore, and its watch asks spawnRemote about the client.
func wauGrantRow() store.GrantRow {
	return store.GrantRow{
		ID:         "watch-ask-grant",
		Project:    "spawn",
		Host:       spawnRemote,
		ClientHost: spawnRemote,
		ClientPID:  wauClientPID,
		Pools:      `[{"name":"gate","host":"` + spawnRemote + `","cap":1,"members":["gate-1"]}]`,
		Members:    []store.GrantMember{{Host: spawnRemote, Pool: "gate", Member: "gate-1"}},
		Granted:    fixedClock(),
	}
}

// startWauRig starts a broker over a new spawnRig, stores wauGrantRow, and restores the broker. It fires the wait the
// watch of the grant's client arms, so the watch asks spawnRemote, and the ask is queued for the host. The silent host
// has no Take open: nothing answers the ask until a test says so.
func startWauRig(t *testing.T) (*spawnRig, *grants.Broker, *wauClock) {
	t.Helper()
	rig := newSpawnRig(t)
	ctx := t.Context()
	if err := rig.store.AddGrant(ctx, wauGrantRow()); err != nil {
		t.Fatalf("store the grant: %v", err)
	}
	clock := newWauClock()
	broker := grants.NewBroker(grants.Config{
		Host:      spawnController,
		Hosts:     map[string]grants.HostProcesses{spawnRemote: rig.host},
		Store:     rig.store,
		Now:       fixedClock,
		AfterFunc: clock.after,
	})
	t.Cleanup(broker.Close)
	if err := broker.Restore(ctx); err != nil {
		t.Fatalf("Restore of the stored grant: %v", err)
	}
	<-clock.arms
	clock.advance(wauPast)
	wauWaitQueued(t, rig)
	return rig, broker, clock
}

// wauUnsettled returns the items of spawnRemote's inbox that no Result has settled.
func wauUnsettled(t *testing.T, rig *spawnRig) []store.InboxItem {
	t.Helper()
	items, err := rig.store.UnsettledWork(t.Context(), spawnRemote)
	if err != nil {
		t.Fatalf("UnsettledWork %s: %v", spawnRemote, err)
	}
	return items
}

// wauWaitQueued waits until spawnRemote's inbox holds exactly one unsettled PROCESS_ALIVE item, the watch's ask.
func wauWaitQueued(t *testing.T, rig *spawnRig) {
	t.Helper()
	waittest.Until(t, nil, "the watch queues its ask for the client on spawnRemote", func() bool {
		items := wauUnsettled(t, rig)
		return len(items) == 1 && items[0].Kind == fleetv1.WorkKind_WORK_KIND_PROCESS_ALIVE
	})
}

// wauRequireWithdrawn waits for the call of the watch's ask to return, which a withdrawn ask does with an error, and fails
// the test when the call returns without one. A silent host never answers, so the ask returns only once it is withdrawn.
func wauRequireWithdrawn(t *testing.T, rig *spawnRig) {
	t.Helper()
	ret := <-rig.returns
	if ret.err == nil {
		t.Fatalf("the call of the watch's ask returned a Result %v, want it withdrawn with an error", ret.result)
	}
}

// TestWatchAskUnboundedSilentHostLeavesOneAsk runs a grant whose client lives on a host that never takes work. The watch
// asks the host once and the ask stays queued and unanswered: advancing the clock well past the old bound fires every wait
// armed, and none of them ends the ask or arms another poll of the watch.
func TestWatchAskUnboundedSilentHostLeavesOneAsk(t *testing.T) {
	t.Parallel()
	rig, _, clock := startWauRig(t)

	clock.advance(wauPast)
	if items := wauUnsettled(t, rig); len(items) != 1 || items[0].Kind != fleetv1.WorkKind_WORK_KIND_PROCESS_ALIVE {
		t.Fatalf("inbox of %s after the clock moved on holds %d unsettled items, want the one PROCESS_ALIVE ask",
			spawnRemote, len(items))
	}
	select {
	case ret := <-rig.returns:
		t.Fatalf("the ask returned %v, %v while the host is silent, want it outstanding", ret.result, ret.err)
	default:
	}
	select {
	case d := <-clock.arms:
		t.Fatalf("the watch armed a wait of %v while its ask is outstanding, want none", d)
	default:
	}
}

// TestWatchAskUnboundedReclaimWithdrawsTheAsk reclaims a grant whose client's ask is outstanding on a silent host. The
// reclaim holds the grant, and the stop of its watch withdraws the ask: the call returns with an error and nothing stays
// unsettled in the host's inbox.
func TestWatchAskUnboundedReclaimWithdrawsTheAsk(t *testing.T) {
	t.Parallel()
	rig, broker, _ := startWauRig(t)

	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan grants.Event, 16)
	acquired := make(chan error, 1)
	req := grants.Request{GrantID: wauGrantRow().ID, ClientPID: wauClientPID}
	go func() {
		acquired <- broker.Acquire(ctx, req, func(e grants.Event) error {
			events <- e
			return nil
		})
	}()
	if e := <-events; e.Grant == nil {
		t.Fatalf("reclaim event = %+v, want the reclaimed grant", e)
	}
	wauRequireWithdrawn(t, rig)
	if items := wauUnsettled(t, rig); len(items) != 0 {
		t.Fatalf("inbox of %s holds %d unsettled items after the reclaim, want none", spawnRemote, len(items))
	}
	cancel()
	if err := <-acquired; !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaimed Acquire after its context ended = %v, want context.Canceled", err)
	}
}

// TestWatchAskUnboundedCloseWithdrawsTheAsk closes the broker while a grant's watch has its ask outstanding on a silent
// host. Close stops the watch, which withdraws the ask: the call returns with an error and nothing stays unsettled.
func TestWatchAskUnboundedCloseWithdrawsTheAsk(t *testing.T) {
	t.Parallel()
	rig, broker, _ := startWauRig(t)

	broker.Close()
	wauRequireWithdrawn(t, rig)
	if items := wauUnsettled(t, rig); len(items) != 0 {
		t.Fatalf("inbox of %s holds %d unsettled items after Close, want none", spawnRemote, len(items))
	}
}

// TestWatchAskUnboundedEndLeavesNothingUnsettled answers the watch's ask with the client gone. The watch then ends, the
// grant ends with no holder to keep it, and nothing stays unsettled: the one PROCESS_ALIVE item was the only Work queued.
func TestWatchAskUnboundedEndLeavesNothingUnsettled(t *testing.T) {
	t.Parallel()
	rig, _, clock := startWauRig(t)
	ask := wauUnsettled(t, rig)[0]
	works := rig.openTake(t)
	work := rig.waitWork(t, works, func(w *fleetv1.Work) bool { return w.GetProcessAlive() != nil })

	res := &fleetv1.Result{
		Id:     work.GetId(),
		Ok:     true,
		Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: false}},
	}
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: res}}
	if _, err := rig.keeper.Report(t.Context(), spawnRemote, req); err != nil {
		t.Fatalf("Report of %s: %v", spawnRemote, err)
	}
	rig.requireReturned(t, work.GetId())
	waittest.Until(t, nil, "the grant ends once its client is gone and no holder keeps it", func() bool {
		rows, err := rig.store.Grants(t.Context())
		if err != nil {
			t.Fatalf("read the stored grants: %v", err)
		}
		return len(rows) == 0
	})
	if items := wauUnsettled(t, rig); len(items) != 0 {
		t.Fatalf("inbox of %s holds %d unsettled items after the grant ended, want none", spawnRemote, len(items))
	}
	next := ask.ID + 1
	if _, found, err := rig.store.WorkItem(t.Context(), spawnRemote, next); err != nil || found {
		t.Fatalf("inbox of %s holds work %d after the grant ended (found %v, err %v), want the one PROCESS_ALIVE only",
			spawnRemote, next, found, err)
	}
	select {
	case d := <-clock.arms:
		t.Fatalf("the watch armed a wait of %v after the grant ended, want none", d)
	default:
	}
}
