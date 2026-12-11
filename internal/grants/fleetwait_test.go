package grants

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetKindRequest asks for one member of def for project, as a request with a Kind for the run named by ref.
func fleetKindRequest(project string, def pools.Pool, ref string) Request {
	req := request(project, def, 1)
	req.Kind = KindCapture
	req.Epic = "fleet"
	req.Task = "T5"
	req.Ref = ref
	req.Command = []string{"just", "check"}
	return req
}

// fleetWaitsOf returns the fleet waits s holds.
func fleetWaitsOf(t *testing.T, s *store.Store) []store.FleetWait {
	t.Helper()
	waits, err := s.FleetWaits(t.Context())
	if err != nil {
		t.Fatalf("FleetWaits: %v", err)
	}
	return waits
}

// TestFleetWaitWrittenAtQueue checks that a request with a Kind writes its arrival as it queues, under its key.
func TestFleetWaitWrittenAtQueue(t *testing.T) {
	b, s := newBroker(t)
	p := awakePool(t, "p", 1, "m1")
	holder := start(t.Context(), b, request("a", p, 1))
	holder.next(t)
	holder.next(t)
	req := fleetKindRequest("b", p, "capture-1")
	queued := start(t.Context(), b, req)
	if e := queued.next(t); e.Position != 1 {
		t.Fatalf("queued event = %+v, want position 1", e)
	}
	waits := fleetWaitsOf(t, s)
	if len(waits) != 1 || waits[0].Request != fleetWaitKey(req) || !waits[0].Arrival.Equal(fixedNow()) {
		t.Fatalf("fleet waits = %+v, want one wait of %s arriving at %v", waits, fleetWaitKey(req), fixedNow())
	}
}

// TestFleetWaitKeptAcrossClose checks that a queued request keeps its place across a restart: its fleet wait survives
// the close, and the same request queued again on the next broker arrives at its stored time, ahead of a request that
// arrived later.
func TestFleetWaitKeptAcrossClose(t *testing.T) {
	s := openStore(t)
	p := awakePool(t, "p", 1, "m1")
	clock := newStepClock()
	live := &pidSet{live: map[int]bool{livePID: true}}
	before := statusBroker(t, s, clock, live.alive)
	holder, holderCall := grantTo(t, before, p, "h", livePID)
	first := start(t.Context(), before, fleetKindRequest("a", p, "capture-1"))
	if e := first.next(t); e.Position != 1 {
		t.Fatalf("first event = %+v, want position 1", e)
	}
	closeWithBlockedCalls(t, before, holderCall, first)
	if waits := fleetWaitsOf(t, s); len(waits) != 1 || !waits[0].Arrival.Equal(at(0)) {
		t.Fatalf("fleet waits after Close = %+v, want the wait of the first request arriving at %v", waits, at(0))
	}

	clock.advance(1)
	after := statusBroker(t, s, clock, live.alive)
	if err := after.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	later := start(t.Context(), after, fleetKindRequest("b", p, "capture-2"))
	if e := later.next(t); e.Position != 1 {
		t.Fatalf("later event = %+v, want position 1", e)
	}
	clock.advance(1)
	again := start(t.Context(), after, fleetKindRequest("a", p, "capture-1"))
	if e := again.next(t); e.Position != 1 {
		t.Fatalf("again event = %+v, want position 1 ahead of the later request", e)
	}
	if got := queuedProjects(after); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("queued projects = %v, want [a b]", got)
	}

	ctx, release := context.WithCancel(t.Context())
	reclaim := start(ctx, after, Request{GrantID: holder.ID, ClientPID: livePID})
	if e := reclaim.next(t); e.Grant == nil {
		t.Fatalf("reclaim event = %+v, want the restored grant", e)
	}
	release()
	if err := reclaim.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaim Acquire = %v, want context.Canceled", err)
	}
	granted := again.next(t).Grant
	if granted == nil {
		t.Fatal("again request was not granted once the restored grant ended")
	}
	if !granted.QueuedAt.Equal(at(0)) {
		t.Fatalf("grant QueuedAt = %v, want the stored arrival %v", granted.QueuedAt, at(0))
	}
}

// TestFleetWaitRemovedAtGrant checks that a request's fleet wait is removed when the request is granted, and that its
// grant records when the request arrived and when it was granted.
func TestFleetWaitRemovedAtGrant(t *testing.T) {
	b, s := newBroker(t)
	p := awakePool(t, "p", 1, "m1")
	ctx, cancel := context.WithCancel(t.Context())
	holder := start(ctx, b, request("a", p, 1))
	holder.next(t)
	holder.next(t)
	queued := start(t.Context(), b, fleetKindRequest("b", p, "capture-1"))
	queued.next(t)
	if waits := fleetWaitsOf(t, s); len(waits) != 1 {
		t.Fatalf("fleet waits while queued = %+v, want one", waits)
	}
	cancel()
	if err := holder.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("holder Acquire = %v, want context.Canceled", err)
	}
	granted := queued.next(t).Grant
	if granted == nil {
		t.Fatal("queued request was not granted")
	}
	if !granted.QueuedAt.Equal(fixedNow()) || !granted.GrantedAt.Equal(fixedNow()) {
		t.Fatalf("grant times = queued %v granted %v, want both %v", granted.QueuedAt, granted.GrantedAt, fixedNow())
	}
	if waits := fleetWaitsOf(t, s); len(waits) != 0 {
		t.Fatalf("fleet waits after the grant = %+v, want none", waits)
	}
}

// TestFleetWaitRemovedWhenStopped checks that a queued request's fleet wait is removed when its Acquire's context ends
// while it waits.
func TestFleetWaitRemovedWhenStopped(t *testing.T) {
	b, s := newBroker(t)
	p := awakePool(t, "p", 1, "m1")
	holder := start(t.Context(), b, request("a", p, 1))
	holder.next(t)
	holder.next(t)
	ctx, cancel := context.WithCancel(t.Context())
	queued := start(ctx, b, fleetKindRequest("b", p, "capture-1"))
	queued.next(t)
	if waits := fleetWaitsOf(t, s); len(waits) != 1 {
		t.Fatalf("fleet waits while queued = %+v, want one", waits)
	}
	cancel()
	if err := queued.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued Acquire = %v, want context.Canceled", err)
	}
	if waits := fleetWaitsOf(t, s); len(waits) != 0 {
		t.Fatalf("fleet waits after the request stopped = %+v, want none", waits)
	}
}
