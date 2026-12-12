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
	s, _ := openEpicCallStore(t)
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

// TestMachineHistoryStoreInstanceRuns checks that InstanceRuns returns only the process runs on the instance it names
// that started inside the window, oldest first, each with the machine's load at its start and its end. A run that
// started at each end of the window is inside it, and runs on another instance or outside the window are left out.
func TestMachineHistoryStoreInstanceRuns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := openEpicCallStore(t)
	record := func(instance string, started int, grant string, load float64) {
		t.Helper()
		_, err := s.RecordProcessRun(ctx, store.ProcessRun{
			Kind: store.ProcessRunNodeCheck, Repository: "orrery", Host: "host-1", MachineInstance: instance,
			Grant: grant, Argv: []string{"go", "test"}, Started: machineHistoryAt(started),
			Ended: machineHistoryAt(started + 5), MachineLoadStart: &load, MachineLoadEnd: &load,
		})
		if err != nil {
			t.Fatalf("RecordProcessRun of %s: %v", grant, err)
		}
	}
	record("instance-a", 30, "grant-at-30", 30)
	record("instance-a", 20, "grant-at-20", 20)
	record("instance-b", 20, "grant-on-b", 99)
	record("instance-a", 5, "grant-before", 5)
	record("instance-a", 10, "grant-at-10", 10)
	record("instance-a", 40, "grant-after", 40)

	got, err := s.InstanceRuns(ctx, "instance-a", machineHistoryAt(10), machineHistoryAt(30))
	if err != nil {
		t.Fatalf("InstanceRuns: %v", err)
	}
	grants := make([]string, 0, len(got))
	for _, run := range got {
		grants = append(grants, run.Grant)
		if run.MachineInstance != "instance-a" {
			t.Errorf("InstanceRuns returned run %s on %s, want instance-a", run.Grant, run.MachineInstance)
		}
	}
	if want := []string{"grant-at-10", "grant-at-20", "grant-at-30"}; !slices.Equal(grants, want) {
		t.Fatalf("InstanceRuns of instance-a in [10s, 30s] granted %v, want %v", grants, want)
	}
	if load := got[1].MachineLoadStart; load == nil || *load != 20 {
		t.Errorf("run grant-at-20 machine load at start = %v, want 20", load)
	}
	if load := got[1].MachineLoadEnd; load == nil || *load != 20 {
		t.Errorf("run grant-at-20 machine load at end = %v, want 20", load)
	}
}
