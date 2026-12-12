package fleethost_test

import (
	"context"
	"io"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// stallGateFeed is the feed of one follow of a gate in the stall tests. It reports the stall that the test sets, and it settles
// with the Result that the test gives it, as a Keeper's feed of a follow does.
type stallGateFeed struct {
	// mu guards every field below. changed closes at the next change in stall.
	mu      sync.Mutex
	stall   hostexec.Stall
	changed chan struct{}
	done    chan struct{}
	result  *fleetv1.Result
}

// newStallGateFeed returns a feed that reports no stall and has not settled.
func newStallGateFeed() *stallGateFeed {
	return &stallGateFeed{changed: make(chan struct{}), done: make(chan struct{})}
}

// Read gives io.EOF, since a gate's follow pushes no output.
func (f *stallGateFeed) Read([]byte) (int, error) {
	return 0, io.EOF
}

// Done closes once the feed has settled.
func (f *stallGateFeed) Done() <-chan struct{} {
	return f.done
}

// Result returns the Result that settled the feed, which is nil until Done closes.
func (f *stallGateFeed) Result() *fleetv1.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result
}

// Close ends nothing, since the feed holds nothing open.
func (f *stallGateFeed) Close() error {
	return nil
}

// Stall returns the stall the feed reports, and a channel that closes at its next change. A settled feed reads as no stall, with no
// channel, as the feed of a settled follow does.
func (f *stallGateFeed) Stall() (hostexec.Stall, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.done:
		return hostexec.Stall{}, nil
	default:
	}
	return f.stall, f.changed
}

// report sets the stall the feed reports, and wakes each reader that waits on the change.
func (f *stallGateFeed) report(stall hostexec.Stall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stall = stall
	close(f.changed)
	f.changed = make(chan struct{})
}

// settle settles the feed with res. The stall is dropped with the follow, so its change channel closes, and Done closes.
func (f *stallGateFeed) settle(res *fleetv1.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result = res
	f.stall = hostexec.Stall{}
	close(f.changed)
	close(f.done)
}

// stallKeeper is the fleethost.Keeper of the stall tests. Follow queues the follows in order, numbered from 1, and Feed registers
// the feed of the follow named, from feeds. Only Follow and Feed are called, so the other methods of the embedded Keeper are never
// called.
type stallKeeper struct {
	fleethost.Keeper
	feeds map[string]*stallGateFeed
	// mu guards queued, the number of follows queued so far.
	mu     sync.Mutex
	queued int
}

// Follow queues the next follow, and returns its id.
func (k *stallKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.queued++
	return strconv.Itoa(k.queued), nil
}

// Feed returns the feed of the follow named follow.
func (k *stallKeeper) Feed(_ string, follow string, _ int64) fleethost.FollowFeed {
	return k.feeds[follow]
}

// awaitGateStall waits until watcher reads as want. Each read that is not want waits for the change channel the read returned, which
// closes when the gate's hold queues its follow again and the follow queued now replaces the settled one.
func awaitGateStall(t *testing.T, watcher hostexec.StallWatcher, want hostexec.Stall) {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	got, changed := watcher.Stall()
	for got != want {
		select {
		case <-changed:
		case <-guard:
			t.Fatalf("the gate's stall never read %+v; it read %+v", want, got)
		}
		got, changed = watcher.Stall()
	}
}

// TestStallReportFeedGateHoldQueuedNow checks that the stall a gate's hold reads is the stall of the follow queued now. The first
// follow of the gate reports a stall, then settles with a Result the host does not give its word of, so the gate's follow is queued
// again. The stall that the gate then reads is the one the follow queued again reports, not the one the first follow reported.
func TestStallReportFeedGateHoldQueuedNow(t *testing.T) {
	t.Parallel()
	first, second := newStallGateFeed(), newStallGateFeed()
	keeper := &stallKeeper{feeds: map[string]*stallGateFeed{"1": first, "2": second}}
	host := fleethost.New(fleethost.Config{Name: "b", Keeper: keeper})
	held, err := host.Exec().Reattach(t.Context(), "/gates/review", "")
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	t.Cleanup(func() {
		if err := held.Detach(); err != nil {
			t.Errorf("Detach: %v", err)
		}
	})
	watcher, ok := held.(hostexec.StallWatcher)
	if !ok {
		t.Fatalf("held %T reports no stall, want a StallWatcher", held)
	}

	firstStall := hostexec.Stall{Stalled: true, Stall: 5 * time.Second, Point: 3 * time.Second, PointRuns: 4}
	first.report(firstStall)
	if got, _ := watcher.Stall(); got != firstStall {
		t.Fatalf("stall of the first follow = %+v, want %+v", got, firstStall)
	}

	secondStall := hostexec.Stall{Stalled: true, Stall: 9 * time.Second, Point: 3 * time.Second, PointRuns: 4}
	second.report(secondStall)
	first.settle(&fleetv1.Result{ResultCode: fleetv1.ResultCode_RESULT_CODE_CANCELED})
	awaitGateStall(t, watcher, secondStall)
}
