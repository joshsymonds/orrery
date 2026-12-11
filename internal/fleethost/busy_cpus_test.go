package fleethost_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// TestBusyCPUsReadIntoHostState checks that the busy_cpus of the newest health's readings is the BusyCPUs of the host's
// state, and that the rest of the state is read as before.
func TestBusyCPUsReadIntoHostState(t *testing.T) {
	t.Parallel()
	readings := healthReadings()
	readings.BusyCpus = 27
	keeper := &healthKeeper{health: &fleetv1.Health{Readings: readings}, received: healthReceivedAt()}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})

	got, err := host.HostState(t.Context())
	if err != nil {
		t.Fatalf("HostState: %v", err)
	}
	if got.BusyCPUs != 27 {
		t.Fatalf("HostState BusyCPUs = %v, want 27", got.BusyCPUs)
	}
	if got.CPUs != 4 {
		t.Fatalf("HostState CPUs = %v, want 4", got.CPUs)
	}
}
