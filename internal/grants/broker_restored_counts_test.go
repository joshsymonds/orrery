package grants

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"errors"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// openKindStore returns a new store under t.TempDir(), closed when the test ends, and the path of its file. The test
// writes to the file itself, for a row the broker would not write.
func openKindStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s, path
}

// nullGrantKinds writes NULL to the kind and the expectation of every grant row in the store at path, as a release
// before kinds were kept leaves them.
func nullGrantKinds(t *testing.T, path string) {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	if _, err = pgtest.ExecContext(t.Context(), db, `UPDATE grants SET kind = NULL, expectation = NULL`); err != nil {
		t.Fatalf("null the kinds of the stored grants: %v", err)
	}
	if err = db.Close(); err != nil {
		t.Fatalf("close store file: %v", err)
	}
}

// TestRestoredGrantCountsBeforeReclaim checks that a grant a restart keeps counts in admission from Restore, before its
// client reclaims it. The box has 64 cores, and a gate measured there at 48 cores is granted before the restart. After
// it, the grant is kept detached and no reclaim has named it, yet a gate of 24 cores on the box waits with the reason
// cores.
func TestRestoredGrantCountsBeforeReclaim(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(48, 8<<30))
	sizes.set("remote-lint", boxGate(24, 8<<30))
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "remote-check")
	held.ClientPID = livePID

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	if grant := first.next(t).Grant; grant == nil {
		t.Fatal("the gate was not granted on the idle box")
	}
	closeWithBlockedCalls(t, before, first)

	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "remote-lint"))
	wantRuns(t, after, "before any reclaim, with the stored gate's 48 cores counted on the box")
	if waiter := soleWaiter(t, after); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for the box's cores", waiter)
	}
}

// TestRestoredGrantHeldPeakBeforeReclaim checks that a grant a restart keeps holds its remaining peak on a host whose
// state is read, before its client reclaims it. The host has admitMemory bytes available, and a capture that peaks at
// 800 bytes is granted there before the restart. After the restart no scope of it is read yet, so all of its peak is
// still to come: a request peaking at admitPeak bytes fits the host only without it, and waits with the reason memory.
func TestRestoredGrantHeldPeakBeforeReclaim(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("held-capture", Expectation{PeakBytes: 800, Measured: true})
	sizes.set("local-check", Expectation{PeakBytes: admitPeak, Measured: true})
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "held-capture")
	held.ClientPID = livePID

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	if grant := first.next(t).Grant; grant == nil {
		t.Fatal("the capture was not granted on the host with room for its peak")
	}
	closeWithBlockedCalls(t, before, first)

	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "local-check"))
	wantRuns(t, after, "while the restored capture's 800 bytes are held")
	if waiter := soleWaiter(t, after); waiter.Reason != WaitMemory {
		t.Fatalf("waiter = %+v, want it waiting for memory", waiter)
	}
}

// TestRestoredGrantMachineFromStoredExpectation checks that a grant a restart keeps counts on the machine its stored
// expectation names, not on the host its request names. The gate was measured on the box at 48 cores, and its host has
// 64 cores free. After the restart a gate of 24 cores judged on the box waits with the reason cores, while a gate of 24
// cores judged on its host is granted, since the restored grant is not counted there.
func TestRestoredGrantMachineFromStoredExpectation(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	host := admitState(admitMemory, 0)
	host.CPUs = fitBoxCPUs
	hosts.set(testHost, host)
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(48, 8<<30))
	sizes.set("remote-lint", boxGate(24, 8<<30))
	sizes.set("local-check", Expectation{
		CPUUsec: 24_000_000, WorkUsec: 1_000_000, PeakBytes: admitPeak, Measured: true,
	})
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "remote-check")
	held.ClientPID = livePID

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	if grant := first.next(t).Grant; grant == nil {
		t.Fatal("the gate was not granted on the idle box")
	}
	closeWithBlockedCalls(t, before, first)

	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "remote-lint"))
	if waiter := soleWaiter(t, after); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for the box's cores", waiter)
	}
	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "l", "local-check"))
	wantRuns(t, after, "with the restored gate counted on the box, not its host", "l")
}

// TestRestoredGrantReclaimedKeepsStoredSize checks that a reclaim keeps the size its grant was granted with. The gate
// was measured on the box at 48 cores. After a restart its command is measured again at 8 cores on no machine, and the
// reclaim names the gate. The reclaimed grant keeps the 48 cores on the box, without reading the new measure, so a gate of
// 24 cores on the box waits with the reason cores.
func TestRestoredGrantReclaimedKeepsStoredSize(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(48, 8<<30))
	sizes.set("remote-lint", boxGate(24, 8<<30))
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "remote-check")
	held.ClientPID = livePID

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	grant := first.next(t).Grant
	if grant == nil {
		t.Fatal("the gate was not granted on the idle box")
	}
	closeWithBlockedCalls(t, before, first)

	sizes.set("remote-check", Expectation{
		PeakBytes: admitPeak, CPUUsec: 8_000_000, WorkUsec: 1_000_000, Measured: true,
	})
	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	readsBefore := sizes.read()
	reclaim := held
	reclaim.GrantID = grant.ID
	reclaimed := start(t.Context(), after, reclaim).next(t).Grant
	if reclaimed == nil || reclaimed.ID != grant.ID || reclaimed.Expected != boxGate(48, 8<<30) {
		t.Fatalf("reclaimed grant = %+v, want grant %s expected at %+v", reclaimed, grant.ID, boxGate(48, 8<<30))
	}
	if got := sizes.read(); got != readsBefore {
		t.Fatalf("expectation read %d times at the reclaim, want none: the grant keeps the size it was granted with",
			got-readsBefore)
	}

	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "remote-lint"))
	wantRuns(t, after, "with the reclaimed gate's stored 48 cores counted on the box", "a")
	if waiter := soleWaiter(t, after); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for the box's cores", waiter)
	}
}

// TestRestoredGrantNoKindTakesReclaimKind checks a grant whose row stored no kind, a grant granted before kinds were
// kept. The row's kind and expectation are NULL, so after a restart the grant counts for nothing: a gate of 24 cores on
// the box is granted beside it. Its reclaim names a gate, which the grant takes as its kind and reads its expectation
// for, so it counts on the box at the 48 cores the gate is measured at, and a second gate of 24 cores waits with the
// reason cores.
func TestRestoredGrantNoKindTakesReclaimKind(t *testing.T) {
	s, path := openKindStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(48, 8<<30))
	sizes.set("remote-lint", boxGate(24, 8<<30))
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "remote-check")
	held.ClientPID = livePID

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	grant := first.next(t).Grant
	if grant == nil {
		t.Fatal("the gate was not granted on the idle box")
	}
	closeWithBlockedCalls(t, before, first)
	nullGrantKinds(t, path)

	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	readsBefore := sizes.read()
	reclaim := held
	reclaim.GrantID = grant.ID
	reclaimCtx, cancelReclaim := context.WithCancel(t.Context())
	reclaimCall := start(reclaimCtx, after, reclaim)
	reclaimed := reclaimCall.next(t).Grant
	if reclaimed == nil || reclaimed.ID != grant.ID || reclaimed.Expected != boxGate(48, 8<<30) {
		t.Fatalf("reclaimed grant = %+v, want grant %s expected at %+v", reclaimed, grant.ID, boxGate(48, 8<<30))
	}
	if got := sizes.read(); got != readsBefore+1 {
		t.Fatalf("expectation read %d times at the reclaim, want once", got-readsBefore)
	}

	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "remote-lint"))
	wantRuns(t, after, "once the reclaim gave the stored grant its kind and 48 cores on the box", "a")
	if waiter := soleWaiter(t, after); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for the box's cores", waiter)
	}
	cancelReclaim()
	if err := reclaimCall.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("reclaim Acquire = %v, want context.Canceled", err)
	}
}
