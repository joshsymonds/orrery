package fleetagent_test

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleetagent"
)

// TestBusyCPUsCarriedInHealthReadings checks that the busy CPUs of the readings' state are the busy_cpus of the health
// message's readings, beside the readings the fake files give.
func TestBusyCPUsCarriedInHealthReadings(t *testing.T) {
	readings := func(ctx context.Context) (fleetagent.Readings, error) {
		got, err := testReadings(hostFS())(ctx)
		got.State.BusyCPUs = 27
		return got, err
	}
	fleet, clock, stop := startHealthHost(t, fleetagent.Config{
		Now:      fakeNow,
		Readings: readings,
	})
	defer stop()
	got := tick(t, clock, fleet).GetReadings().GetBusyCpus()
	if got != 27 {
		t.Fatalf("busy_cpus of the health's readings = %v, want 27", got)
	}
}
