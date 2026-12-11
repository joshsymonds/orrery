package main

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// placeWiringInstance is the stored live instance of the launched class gates that the placement wiring test starts with.
const placeWiringInstance = "gate-1"

// TestPlaceClassesAndInstancesReachPlacement starts orreryd's sessions with the classes file of classesWiringGates, which names
// the launched class gates, and a stored live instance of that class. Placement judges a request's routes by the classes the
// broker holds and the live instances of those classes, and the fleet board reads that same state. So the board must show the
// class with its one live instance, and the instance as a machine of the class, sized as it was stored.
func TestPlaceClassesAndInstancesReachPlacement(t *testing.T) {
	t.Parallel()
	host, _ := startClassesWiring(t, classesWiringGates, store.FleetHost{
		Name: placeWiringInstance, Class: "gates", State: store.FleetHostLive, CPUs: 8, MemBytes: 16 << 30,
	})
	board := host.broker.FleetBoard()
	if board.ClassesErr != "" {
		t.Fatalf("classes read failed: %s", board.ClassesErr)
	}

	var class *grants.FleetBoardClass
	for i := range board.Classes {
		if board.Classes[i].Name == "gates" {
			class = &board.Classes[i]
		}
	}
	if class == nil {
		t.Fatalf("board classes = %+v, want the class gates", board.Classes)
	}
	if class.Live != 1 || class.Most != 2 {
		t.Errorf("class gates live %d most %d, want 1 and 2", class.Live, class.Most)
	}

	var machine *grants.FleetBoardMachine
	for i := range board.Machines {
		if board.Machines[i].Name == placeWiringInstance {
			machine = &board.Machines[i]
		}
	}
	if machine == nil {
		t.Fatalf("board machines = %+v, want the instance %s", board.Machines, placeWiringInstance)
	}
	if machine.Class != "gates" || machine.CPUs != 8 || machine.MemBytes != 16<<30 {
		t.Errorf("instance %s class %q cpus %d mem %d, want gates, 8 and 16 GiB",
			placeWiringInstance, machine.Class, machine.CPUs, machine.MemBytes)
	}
}
