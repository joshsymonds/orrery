package grants

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	spotSlot = "protected"
	spotName = "worker"
)

func spotHead(revision, generation int64) fleet.CapacitySnapshot {
	id := fleet.CapacityIdentity{Generation: generation, Name: spotName,
		LaunchID: fmt.Sprintf("launch-%d", generation), ProviderID: fmt.Sprintf("spot-%d", generation),
		Machine: &fleetv1.FleetMachine{MachineId: "machine", Incarnation: fmt.Sprintf("boot-%d", generation)}}
	return fleet.CapacitySnapshot{Slot: spotSlot, Revision: revision, Class: placeGate, Launcher: testHost,
		Target: id, Action: fleet.CapacityReuse, RulingID: fmt.Sprintf("reuse-%d", revision), PlacementOpen: true,
		Observation: &fleet.CapacityObservation{Slot: spotSlot, Target: id, Presence: fleet.CapacityPresent,
			Permission: fleet.CapacityAuthorized, AuthorizedActions: []fleet.CapacityAction{fleet.CapacityReuse},
			OwnershipVerified: true, Provider: fleet.Provider{
				Class:    placeGate,
				Launcher: testHost,
				Freshness: fleet.Freshness{
					Authenticated: true,
					ObservedAt:    fixedNow(),
					ValidUntil:    fixedNow().Add(time.Hour),
				},
				Instances: []fleet.Instance{{ID: id.ProviderID, Machine: id.Machine, Spot: true}},
			}}}
}

func spotList(b *Broker) {
	b.SetInstances(
		placeGate,
		[]FleetInstance{{Name: spotName, State: string(store.FleetHostLive), CPUs: 8, MemBytes: 64 * gib}},
		"",
	)
}

func spotBroker(t *testing.T, s *store.Store) (*Broker, <-chan struct{}, Request) {
	t.Helper()
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 0)) // Even the implicit local fallback would fit.
	sizes := newFitSizes()
	sizes.set("work", placeCores(1))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	class := placeGateClass()
	class.Most = 1
	b.SetClasses([]hosts.Class{class}, "")
	closeSpot(t, b, spotHead(1, 1))
	spotList(b)
	req := liveRun(awakePool(t, "fleet", 2, "m1", "m2"), testHost, "owner", "work",
		Route{Runner: "ssh", Classes: []string{placeGate}})
	return b, ends, req
}

func closeSpot(t *testing.T, b *Broker, s fleet.CapacitySnapshot) fleet.CapacityBarrierState {
	t.Helper()
	s.PlacementOpen, s.Draining, s.Action = false, true, fleet.CapacityDrain
	state, err := b.CloseCapacity(s)
	if err != nil || !state.Closed || state.Revision != s.Revision || !sameTarget(state.Target, s.Target) {
		t.Fatalf("close revision %d = %+v, %v", s.Revision, state, err)
	}
	return state
}

// Pin the fixture to this incarnation before preparing its member and list.
// This alone cannot place it, even when the capacity barrier is open.
func pinSpot(t *testing.T, b *Broker, ends <-chan struct{}) {
	t.Helper()
	waits := b.FleetBoard().First
	if len(waits) != 1 {
		t.Fatalf("expected one request for Warden: %+v", waits)
	}
	ruling := AdmitRuling{Request: waits[0].Request, Maker: "warden", Reason: "run now"}
	if err := b.Admit([]AdmitRuling{ruling}); !errors.Is(err, fleet.ErrRulingsUnavailable) {
		t.Fatalf("legacy admission on open capacity: %v", err)
	}
	b.mu.Lock()
	entry := b.waiting[0]
	permits, err := b.admissionPermitsLocked(entry)
	if err != nil || len(permits) != 1 {
		b.mu.Unlock()
		t.Fatalf("pin spot: %v, permits=%v", err, permits)
	}
	entry.permits = permits
	b.settleLocked(t.Context())
	b.mu.Unlock()
	awaitQuiet(b, ends)
}

// Check both the broker's public ledgers and its actual placement input. A
// stale publication must not even create a grant row that could survive restart.
func checkSpot(t *testing.T, b *Broker, label string, offered bool, pending, placed int) fleet.CapacityBarrierState {
	t.Helper()
	state, err := b.CapacityOwners(spotSlot)
	if err != nil || !state.Occupancy.Complete {
		t.Fatalf("%s inventory = %+v, %v", label, state, err)
	}
	b.mu.Lock()
	candidates := b.classCandidatesLocked(placeGateClass())
	b.mu.Unlock()
	board, runs := b.FleetBoard(), b.GrantedRuns()
	rows, err := b.store.Grants(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf(
		"%s: closed=%t owners=%+v unresolved=%+v candidates=%+v pending=%d placed=%d stored=%d",
		label,
		state.Closed,
		state.Occupancy.Uses,
		state.Occupancy.Unresolved,
		candidates,
		len(board.First),
		len(runs),
		len(rows),
	)
	if state.Closed == offered || len(candidates) > 1 || (len(candidates) == 1) != offered ||
		len(board.First) != pending || board.Waiting[KindCapture] != pending || len(runs) != placed ||
		len(state.Occupancy.Uses) != placed || len(rows) != placed {
		t.Fatalf("%s: want offered=%t pending=%d placed=%d", label, offered, pending, placed)
	}
	return state
}

func TestFleetR8_DrainBarrier(t *testing.T) {
	b, ends, req := spotBroker(t, openStore(t))
	var wakes fleetWakeRecorder
	b.OnFleetWake(wakes.record)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Hold the stream on its position event. A grant can win in the broker
	// before its recipient has even seen it; drain must see that owner too.
	deliver := make(chan struct{})
	owner := &call{events: make(chan Event, 2), result: make(chan error, 1)}
	go func() {
		owner.result <- b.Acquire(ctx, req, func(e Event) error {
			owner.events <- e
			if e.Position != 0 {
				select {
				case <-deliver:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
	}()
	if pos := owner.next(t).Position; pos != 1 {
		t.Fatalf("owner queue position = %d", pos)
	}
	awaitQuiet(b, ends)
	checkSpot(t, b, "registered closed", false, 1, 0)
	ruling := AdmitRuling{Request: b.FleetBoard().First[0].Request, Maker: "warden", Reason: "early"}
	if err := b.Admit([]AdmitRuling{ruling}); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("admission bypassed the closed barrier: %v", err)
	}
	wantFleetWakes(t, wakes.settled(t, b, ends), []FleetWakeReason{FleetWakeNoRoom})
	if err := b.OpenCapacity(spotHead(2, 1)); err != nil {
		t.Fatal(err)
	}
	spotList(b)
	checkSpot(t, b, "verified reuse alone", true, 1, 0)
	pinSpot(t, b, ends)
	recordPlacement(t, b, spotName)
	awaitQuiet(b, ends)
	closed := closeSpot(t, b, spotHead(3, 1))
	close(deliver)
	grant := owner.next(t).Grant
	if grant == nil || grant.Placed.Machine != spotName {
		t.Fatalf("owner placement = %+v", grant)
	}
	if len(closed.Occupancy.Uses) != 1 || closed.Occupancy.Uses[0].GrantID != grant.ID ||
		!sameTarget(closed.Occupancy.Uses[0].Target, closed.Target) || boardMachine(t, b, spotName).Runs != 1 {
		t.Fatalf("grant won but did not block retirement: %+v", closed)
	}
	closed.Target.Machine.Incarnation = "mutated outside the lock"
	state := checkSpot(t, b, "grant won; retirement blocked", false, 0, 1)
	if !sameTarget(state.Target, spotHead(3, 1).Target) {
		t.Fatalf("ownership snapshot exposed mutable identity: %+v", state)
	}
	endGrant(t, cancel, owner)
	if err := b.OpenCapacity(spotHead(4, 1)); err != nil {
		t.Fatal(err)
	}

	// The previous grant consumed the listing. Stop the next one in flight,
	// drain, then return the old provider response through the normal callback.
	listing, reply := make(chan string, 1), make(chan struct{})
	b.OnList(func(class string) {
		listing <- class
		select {
		case <-reply:
			spotList(b)
		case <-b.done:
		}
	})
	req.Ref = "next"
	arrival := fixedNow().Add(-time.Hour)
	if _, err := b.store.AddFleetWait(t.Context(), fleetWaitKey(req), arrival); err != nil {
		t.Fatal(err)
	}
	next := fitQueue(t.Context(), t, b, ends, req)
	pinSpot(t, b, ends)
	if class := <-listing; class != placeGate {
		t.Fatalf("listing %s", class)
	}
	before := b.FleetBoard().First[0]
	stale := soleCandidates(t, b)[0]
	if stale.Instance != spotName || before.Reason != WaitListing {
		t.Fatalf("not waiting on the managed list: %+v %+v", before, stale)
	}
	closed = closeSpot(t, b, spotHead(5, 1))
	if len(closed.Occupancy.Uses) != 0 || len(closed.Occupancy.Unresolved) != 0 {
		t.Fatalf("old owner not released: %+v", closed)
	}
	close(reply)
	b.commands.Wait()
	if err := b.OpenCapacity(spotHead(4, 1)); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("stale reuse = %v", err)
	}
	b.mu.Lock()
	b.grantLocked(t.Context(), Assignment{Request: before.Request, Placed: stale})
	b.mu.Unlock()
	checkSpot(t, b, "drain won over delayed list and stale commit", false, 1, 0)
	after := b.FleetBoard().First[0]
	if after.Request != before.Request || !after.Since.Equal(arrival) || after.Reason != WaitCapacity {
		t.Fatalf("demand changed across drain: %+v -> %+v", before, after)
	}
	if err := b.OpenCapacity(spotHead(6, 1)); err != nil {
		t.Fatal(err)
	}
	spotList(b)
	checkSpot(t, b, "old admission not replayed", true, 1, 0)
	pinSpot(t, b, ends)
	recordPlacement(t, b, spotName)
	if g := next.next(t).Grant; g == nil || g.Placed.permit == stale.permit || !g.QueuedAt.Equal(before.Since) {
		t.Fatalf("fresh admission = %+v", g)
	}
	checkSpot(t, b, "fresh ruling", true, 0, 1)
	if lost := b.MachineGone(spotName); len(lost) != 0 {
		t.Fatalf("name-only disappearance authorized loss/requeue: %v", lost)
	}
	spotList(b)
	checkSpot(t, b, "stale listing cannot reverse disappearance", false, 0, 1)
	closeWithBlockedCalls(t, b, next)
}

func TestFleetR8_SurvivingLease(t *testing.T) {
	s := openStore(t)
	b, ends, req := spotBroker(t, s)
	if err := b.OpenCapacity(spotHead(2, 1)); err != nil {
		t.Fatal(err)
	}
	old := fitQueue(t.Context(), t, b, ends, req)
	pinSpot(t, b, ends)
	recordPlacement(t, b, spotName)
	grant := old.next(t).Grant
	if grant == nil || grant.Placed.Instance != spotName {
		t.Fatalf("old placement = %+v", grant)
	}
	fence := spotHead(3, 1)
	fence.Fenced = []fleet.CapacityIdentity{fence.Target}
	closeSpot(t, b, fence)
	spotList(b)
	if err := b.OpenCapacity(spotHead(4, 1)); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("fenced identity reopened: %v", err)
	}
	unverified := spotHead(5, 2)
	unverified.Observation.OwnershipVerified = false
	if err := b.OpenCapacity(unverified); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("name-only reuse = %v", err)
	}
	checkSpot(t, b, "fenced survivor", false, 0, 1)
	if err := b.OpenCapacity(spotHead(6, 2)); err != nil {
		t.Fatal(err)
	}
	newReq := req
	newReq.Ref, newReq.Holder = "new", "/holders/new"
	fresh := fitQueue(t.Context(), t, b, ends, newReq)
	state := checkSpot(t, b, "same name, different boot", true, 1, 1)
	if !sameTarget(state.Occupancy.Uses[0].Target, fence.Target) || state.Target.Generation != 2 ||
		boardMachine(t, b, spotName).Runs != 0 {
		t.Fatalf("survivor rebound to replacement: %+v", state)
	}
	// Hold the free pool member so there is a fresh admission but no grant
	// when the old assignment arrives for the same name, class and runner.
	free := "m2"
	if grant.Members[0].Name == free {
		free = "m1"
	}
	if err := b.Hold(t.Context(), testHost, free); err != nil {
		t.Fatal(err)
	}
	pinSpot(t, b, ends)
	b.mu.Lock()
	b.grantLocked(t.Context(), Assignment{Request: b.waiting[0].id, Placed: grant.Placed})
	b.mu.Unlock()
	checkSpot(t, b, "old candidate rejected", true, 1, 1)
	if err := b.Free(t.Context(), testHost, free); err != nil {
		t.Fatal(err)
	}
	awaitQuiet(b, ends)
	recordPlacement(t, b, spotName)
	newGrant := fresh.next(t).Grant
	state = checkSpot(t, b, "independent owners", true, 0, 2)
	if newGrant == nil || !slices.ContainsFunc(state.Occupancy.Uses, func(use fleet.CapacityUse) bool {
		return use.GrantID == newGrant.ID && sameTarget(use.Target, state.Target)
	}) {
		t.Fatalf("replacement owner = %+v", state)
	}
	closeWithBlockedCalls(t, b, old, fresh)

	// No placement in GrantRow: not even a matching holder/name can assign
	// these grants to boot 2. Use inert watches; only the calls end them.
	timers := &retryTimers{}
	restarted := NewBroker(Config{Host: testHost, Store: s, Now: fixedNow, AfterFunc: timers.arm,
		Alive:       func(int, int64) bool { return true },
		WatchClient: func(int, int64) (<-chan struct{}, func()) { return nil, func() {} },
		WatchHolder: func(string) (<-chan struct{}, func()) { return nil, func() {} }})
	t.Cleanup(restarted.Close)
	if state := closeSpot(t, restarted, spotHead(7, 2)); state.Occupancy.Complete {
		t.Fatal("unrestored inventory claimed complete")
	}
	if err := restarted.OpenCapacity(spotHead(8, 2)); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("opened before restore: %v", err)
	}
	if err := restarted.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	restarted.SetStoredInstances([]store.FleetHost{{Name: spotName, Class: placeGate, State: store.FleetHostLive}})
	spotList(restarted)
	if err := restarted.OpenCapacity(spotHead(8, 2)); !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("unresolved grant placement opened: %v", err)
	}
	if err := restarted.Hold(t.Context(), testHost, spotName); err != nil {
		t.Fatal(err)
	}
	state = checkSpot(t, restarted, "restart: no placement in legacy rows", false, 0, 2)
	if len(state.Occupancy.Unresolved) != 1 || state.Occupancy.Unresolved[0].Name != spotName {
		t.Fatalf("hold missing: %+v", state)
	}
	for _, use := range state.Occupancy.Uses {
		if !use.EffectUncertain || use.Target.Generation != 0 || use.HolderID == "" {
			t.Fatalf("invented placement or lost holder: %+v", use)
		}
	}
	for i, id := range []string{grant.ID, newGrant.ID} {
		ctx, cancel := context.WithCancel(t.Context())
		req.GrantID = id
		c := start(ctx, restarted, req)
		if kept := c.next(t).Grant; kept == nil || kept.ID != id {
			cancel()
			t.Fatalf("reclaim %s = %+v", id, kept)
		}
		checkSpot(t, restarted, "attached survivor", false, 0, 2-i)
		endGrant(t, cancel, c)
	}
	if err := restarted.Free(t.Context(), testHost, spotName); err != nil {
		t.Fatal(err)
	}
	if state := checkSpot(
		t,
		restarted,
		"last owner and hold finished",
		false,
		0,
		0,
	); len(
		state.Occupancy.Unresolved,
	) != 0 {
		t.Fatalf("hold leaked: %+v", state)
	}
}
