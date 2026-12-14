package grants

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// TestMachineLostGoneInstanceLeavesCandidates checks that MachineGone forgets a gone instance: the granted run counted on it is
// returned for the caller to stop, the instance leaves the board, and a request that names its class has no candidate but the
// requesting host, so the gone instance is never placed on again.
func TestMachineLostGoneInstanceLeavesCandidates(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	sizes := newFitSizes()
	sizes.set("run", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	gate1 := FleetInstance{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}

	ctx, endFirst := context.WithCancel(t.Context())
	first := start(ctx, b, placeRun(def, testHost, "a", "run", route))
	first.next(t)
	awaitQuiet(b, ends)
	recordPlacement(t, b, "gate-1")
	granted := first.next(t)
	if granted.Grant == nil || granted.Grant.Placed.Instance != "gate-1" {
		t.Fatalf("first event = %+v, want the grant on gate-1", granted)
	}
	if got := b.MachineGone("gate-1"); !slices.Equal(got, []string{granted.Grant.ID}) {
		t.Fatalf("MachineGone(gate-1) = %v, want the granted run %s", got, granted.Grant.ID)
	}
	board := b.FleetBoard()
	for _, machine := range board.Machines {
		if machine.Name == "gate-1" {
			t.Fatalf("board machines = %+v, want gate-1 gone from the board", board.Machines)
		}
	}
	if got := board.Classes[0].Live; got != 0 {
		t.Fatalf("live machines of %s = %d, want none once gate-1 is gone", placeGate, got)
	}

	second := start(t.Context(), b, placeRun(def, testHost, "b", "run", route))
	second.next(t)
	awaitQuiet(b, ends)
	if got := soleCandidates(t, b); len(got) != 1 || got[0].Machine != testHost {
		t.Fatalf("candidates of the waiting request = %+v, want only the requesting host", got)
	}

	endFirst()
	if err := first.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Acquire returned %v, want the cancel that ends its grant", err)
	}
}
