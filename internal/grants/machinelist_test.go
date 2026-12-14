package grants

import (
	"context"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestMachineListAskedBeforeIdleRun checks that a run no route sent to an idle instance of a launched class waits for the
// class's list, and that a run to an instance with something running on it does not. The requesting host is full, so
// gate-1, a live instance of placeGate with 4 CPUs, is the only candidate with room. The first run is granted on gate-1
// once the class's list reads it, and it ends. The second finds gate-1 idle, so it waits for listing, and the broker asks
// OnList for the class once. The list reads gate-1 again and the second run is granted on it. The third finds gate-1 busy
// with the second run, so it is granted there with no list asked.
func TestMachineListAskedBeforeIdleRun(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	sizes := newFitSizes()
	sizes.set("run", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	asked := make(chan string, 4)
	b.OnList(func(class string) { asked <- class })
	gate1 := FleetInstance{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}

	ctx, endFirst := context.WithCancel(t.Context())
	first := start(ctx, b, placeRun(def, testHost, "a", "run", route))
	first.next(t)
	awaitQuiet(b, ends)
	recordPlacement(t, b, "gate-1")
	if e := first.next(t); e.Grant == nil || e.Grant.Placed.Instance != "gate-1" {
		t.Fatalf("first event = %+v, want the grant on gate-1 once the list reads it", e)
	}
	endFirst()
	if err := first.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Acquire returned %v, want the cancel that ends its grant", err)
	}

	second := start(t.Context(), b, placeRun(def, testHost, "b", "run", route))
	second.next(t)
	awaitQuiet(b, ends)
	if got := soleWaiter(t, b).Reason; got != WaitListing {
		t.Fatalf("second request waits for %q, want %q while gate-1 is idle and unlisted", got, WaitListing)
	}
	if class := <-asked; class != placeGate {
		t.Fatalf("list asked for %q, want %q", class, placeGate)
	}
	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	recordPlacement(t, b, "gate-1")
	if e := second.next(t); e.Grant == nil || e.Grant.Placed.Instance != "gate-1" {
		t.Fatalf("second event = %+v, want the grant on gate-1 once the list reads it", e)
	}

	third := start(t.Context(), b, placeRun(def, testHost, "c", "run", route))
	third.next(t)
	awaitQuiet(b, ends)
	recordPlacement(t, b, "gate-1")
	if waiting := poolNamed(t, b.Status(), "fleet").Waiters; len(waiting) != 0 {
		t.Fatalf("waiters of fleet = %+v, want the third run granted on busy gate-1 with no list", waiting)
	}
	if e := third.next(t); e.Grant == nil || e.Grant.Placed.Instance != "gate-1" {
		t.Fatalf("third event = %+v, want the grant on busy gate-1", e)
	}
	wantRuns(t, b, "with the second and third runs on gate-1", "b", "c")
}

// TestMachineListFailedReasonInStatus checks that the pools status carries the reason a class's last list failed, and that
// it carries none once a list reads the class.
func TestMachineListFailedReasonInStatus(t *testing.T) {
	t.Parallel()
	b := NewBroker(Config{})
	t.Cleanup(b.Close)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	const reason = "list machines of class gate on box: exit status 255"
	b.SetInstances(placeGate, nil, reason)
	if got := b.Status().ListErrs[placeGate]; got != reason {
		t.Fatalf("list error in Status = %q, want %q", got, reason)
	}
	b.SetInstances(placeGate, []FleetInstance{{Name: "gate-1", State: string(store.FleetHostLive)}}, "")
	if got := b.Status().ListErrs; got != nil {
		t.Fatalf("list errors in Status once a list reads = %v, want none", got)
	}
}
