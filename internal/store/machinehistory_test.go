package store_test

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// machineHistoryAt returns the time offset seconds after hostHealthAt, so the tests name their times by offset.
func machineHistoryAt(offset int) time.Time {
	return time.Unix(hostHealthAt+int64(offset), 0)
}

// TestMachineHistoryStoreHostHealthBetween checks that HostHealthBetween returns only the health messages of the host
// it names that the controller received inside the window, oldest first. The messages are saved out of order, and a
// message received at each end of the window is inside it.
func TestMachineHistoryStoreHostHealthBetween(t *testing.T) {
	t.Parallel()
	s, _ := openCallerStore(t)
	saveHostHealth(t, s, hostHealthOmega, machineHistoryAt(30), machineHistoryAt(30), "omega at 30")
	saveHostHealth(t, s, hostHealthOmega, machineHistoryAt(0), machineHistoryAt(0), "omega at 0")
	saveHostHealth(t, s, hostHealthAlpha, machineHistoryAt(20), machineHistoryAt(20), "alpha at 20")
	saveHostHealth(t, s, hostHealthOmega, machineHistoryAt(20), machineHistoryAt(20), "omega at 20")
	saveHostHealth(t, s, hostHealthOmega, machineHistoryAt(10), machineHistoryAt(10), "omega at 10")
	saveHostHealth(t, s, hostHealthOmega, machineHistoryAt(50), machineHistoryAt(50), "omega at 50")

	got, err := s.HostHealthBetween(t.Context(), hostHealthOmega, machineHistoryAt(10), machineHistoryAt(30))
	if err != nil {
		t.Fatalf("HostHealthBetween: %v", err)
	}
	want := []store.HostHealth{
		{
			Host:     hostHealthOmega,
			HostTime: machineHistoryAt(10),
			Received: machineHistoryAt(10),
			Health:   []byte("omega at 10"),
		},
		{
			Host:     hostHealthOmega,
			HostTime: machineHistoryAt(20),
			Received: machineHistoryAt(20),
			Health:   []byte("omega at 20"),
		},
		{
			Host:     hostHealthOmega,
			HostTime: machineHistoryAt(30),
			Received: machineHistoryAt(30),
			Health:   []byte("omega at 30"),
		},
	}
	if len(got) != len(want) || !slices.EqualFunc(got, want, sameHostHealth) {
		t.Errorf("HostHealthBetween of %s in [10s, 30s] = %+v, want %+v", hostHealthOmega, got, want)
	}
}
