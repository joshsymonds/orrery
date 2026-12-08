package main

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// takeDelivery is one Work that a Take of the tracked host sent: the number of that Take, and the Work.
type takeDelivery struct {
	take int
	work *fleetv1.Work
}

// takeTracker serves the Take streams of the controller's host in the agent tests. It numbers each Take from 1 as it opens,
// and it reports on three channels: opened receives each Take's number as the Take opens, delivered receives each Work a
// Take sends with that Take's number, and closed receives each Take's number as the Take returns. end ends the open Take
// from the controller's side, so that the Keeper's Take returns and the relay ends the node's stream.
type takeTracker struct {
	opened    chan int
	delivered chan takeDelivery
	closed    chan int

	mu    sync.Mutex
	count int
	// open is the number of the open Take, and cancel ends it. open is 0 and cancel nil while no Take is open. A Take that
	// returns clears them only while they are its own, since the node may open its next Take before the last returns.
	open   int
	cancel context.CancelFunc
}

// newTakeTracker returns a takeTracker with no Take open.
func newTakeTracker() *takeTracker {
	return &takeTracker{
		opened:    make(chan int, 8),
		delivered: make(chan takeDelivery, 16),
		closed:    make(chan int, 8),
	}
}

// take serves one Take of host through inner, which is the Keeper's Take, under a ctx that end cancels. It sends each Work
// that the Take delivers to delivered before send carries it. Each report on a tracker channel is made while the channel
// has room, and gives up only once it has none and ctx has ended, so a Take that the relay shuts down never blocks on the
// test and none of its events is lost (see reportTake).
func (t *takeTracker) take(
	ctx context.Context, host string, send func(*fleetv1.TakeResponse) error,
	inner func(context.Context, string, func(*fleetv1.TakeResponse) error) error,
) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	t.mu.Lock()
	t.count++
	n := t.count
	t.open, t.cancel = n, cancel
	t.mu.Unlock()
	reportTake(ctx, t.opened, n)
	counted := func(resp *fleetv1.TakeResponse) error {
		if work := resp.GetWork(); work != nil {
			reportTake(ctx, t.delivered, takeDelivery{take: n, work: work})
		}
		return send(resp)
	}
	err := inner(streamCtx, host, counted)
	t.mu.Lock()
	if t.open == n {
		t.open, t.cancel = 0, nil
	}
	t.mu.Unlock()
	reportTake(ctx, t.closed, n)
	return err
}

// reportTake sends v on ch while ch has room, and otherwise waits for room until ctx ends. A select over the send and
// ctx.Done alone picks either when both are ready, so a Take whose stream had ended with its ctx could drop its closing
// and leave the test waiting on it.
func reportTake[T any](ctx context.Context, ch chan<- T, v T) {
	select {
	case ch <- v:
		return
	default:
	}
	select {
	case ch <- v:
	case <-ctx.Done():
	}
}

// end cancels the open Take, so that its Keeper Take returns and the relay ends the node's stream. It does nothing while no
// Take is open.
func (t *takeTracker) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
}

// TestFleetWorkDurableNodeTakesWorkAfterItsTakeEnds ends the open Take of a node from the controller's side, and then queues
// host work for the node. The node's reconnect wait passes on the test clock, so the node opens its next Take. The Work is
// delivered there once, and its Result reaches the caller that waits on it.
func TestFleetWorkDurableNodeTakesWorkAfterItsTakeEnds(t *testing.T) {
	ctl := startNodeAgentController(t)
	tracker := newTakeTracker()
	ctl.keeper.takes = tracker
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(nodeAgentFakeClaude), 0o700)
	agent := startNodeAgentOn(t, ctl, tmuxctl.Server{}, t.TempDir(), claude)
	if n := <-tracker.opened; n != 1 {
		t.Fatalf("the first Take is take %d, want take 1", n)
	}

	tracker.end()
	if n := <-tracker.closed; n != 1 {
		t.Fatalf("take %d returned, want take 1", n)
	}
	// The node's stream has ended, so its Take loop waits to reconnect. The wait is taken on the test clock, which records it
	// and passes it, so the node opens its next Take without the test firing anything.
	<-agent.clock.waits
	if n := <-tracker.opened; n != 2 {
		t.Fatalf("take %d opened after the reconnect, want take 2", n)
	}

	sessions, err := agent.host.Sessions(t.Context())
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if len(sessions) != 0 {
		t.Fatalf("sessions = %v, want none on a node that runs no session", sessions)
	}

	// The Take that delivers the Sessions Work is the reconnected one, and it delivers the Work once.
	var sessionsTakes []int
	for drained := false; !drained; {
		select {
		case delivery := <-tracker.delivered:
			if delivery.work.GetSessions() != nil {
				sessionsTakes = append(sessionsTakes, delivery.take)
			}
		default:
			drained = true
		}
	}
	if !slices.Equal(sessionsTakes, []int{2}) {
		t.Fatalf("Sessions was delivered on takes %v, want once, on take 2", sessionsTakes)
	}
}
