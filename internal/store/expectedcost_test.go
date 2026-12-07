package store

import (
	"context"
	"testing"
	"time"
)

// ledgerTime returns the second offset seconds after the base the ExpectedCostMeasured tests end their runs at.
func ledgerTime(offset int64) time.Time {
	return time.Unix(1700000000+offset, 0)
}

// ledgerRecord stores one run of argv in project, of kind, that measured cpu microseconds of CPU time and peak bytes of
// memory, was killed or not, and ended at offset seconds after the base.
func ledgerRecord(
	t *testing.T, s *Store, project, kind string, argv []string, cpu, peak int64, killed bool, offset int64,
) {
	t.Helper()
	cost := GateCost{CPUUsec: cpu, PeakBytes: peak}
	if _, err := s.RecordProcessRun(context.Background(), ProcessRun{
		Kind: kind, Repository: project, Argv: argv, Cost: &cost, Killed: &killed, Ended: ledgerTime(offset),
	}); err != nil {
		t.Fatalf("RecordProcessRun %s %s %v: %v", project, kind, argv, err)
	}
}

// requireExpectedGateCost fails unless ExpectedGateCost of project, kind and argv returns want with ok set.
func requireExpectedGateCost(t *testing.T, s *Store, project, kind string, argv []string, want GateCost, ok bool) {
	t.Helper()
	got, _, found, err := s.ExpectedGateCost(context.Background(), project, kind, argv)
	if err != nil {
		t.Fatalf("ExpectedGateCost %s %s %v: %v", project, kind, argv, err)
	}
	if found != ok || got != want {
		t.Errorf("ExpectedGateCost %s %s %v = %+v, %t; want %+v, %t", project, kind, argv, got, found, want, ok)
	}
}

// TestExpectedCostMeasuredLatestRunSetsExpectation: the latest run of a command sets its expectation over an older run,
// whatever order they were recorded in, and a run that ended at the same second as the latest one, recorded after it,
// sets the expectation too.
func TestExpectedCostMeasuredLatestRunSetsExpectation(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	ledgerRecord(t, s, "orrery", "node check", argv, 5_000_000, 500, false, 200)
	ledgerRecord(t, s, "orrery", "node check", argv, 1_000_000, 100, false, 100)
	requireExpectedGateCost(t, s, "orrery", "node check", argv, GateCost{CPUUsec: 5_000_000, PeakBytes: 500}, true)

	ledgerRecord(t, s, "orrery", "node check", argv, 6_000_000, 600, false, 200)
	requireExpectedGateCost(t, s, "orrery", "node check", argv, GateCost{CPUUsec: 6_000_000, PeakBytes: 600}, true)
}

// TestExpectedCostMeasuredKilledRunsLeftOut: a run killed at its memory cap and one killed at its time limit are left
// out, so the expectation is the latest run that was not killed, here an older one, and a command whose only runs were
// killed has none.
func TestExpectedCostMeasuredKilledRunsLeftOut(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"go", "test", "./..."}
	ledgerRecord(t, s, "orrery", "capture", argv, 2_000_000, 20, false, 100)
	ledgerRecord(t, s, "orrery", "capture", argv, 9_000_000, 900, true, 200)
	ledgerRecord(t, s, "orrery", "capture", argv, 8_000_000, 800, true, 300)
	requireExpectedGateCost(t, s, "orrery", "capture", argv, GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, true)
	requireExpectedGateCost(t, s, "orrery", "capture", []string{"go", "vet"},
		GateCost{CPUUsec: 2_000_000, PeakBytes: 20}, true)

	killedOnly := []string{"go", "build"}
	ledgerRecord(t, s, "solo", "capture", killedOnly, 7_000_000, 700, true, 400)
	requireExpectedGateCost(t, s, "solo", "capture", killedOnly, GateCost{}, false)
}

// TestExpectedCostMeasuredArgvNeverRunUsesKind: a command never run is expected at its project's latest run of the same
// kind, and not at a run of another kind, so a step gate with no runs has no expectation.
func TestExpectedCostMeasuredArgvNeverRunUsesKind(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	ledgerRecord(t, s, "orrery", "node check", []string{"make", "lint"}, 3_000_000, 30, false, 100)
	ledgerRecord(t, s, "orrery", "node check", []string{"make", "test"}, 4_000_000, 40, false, 200)
	ledgerRecord(t, s, "orrery", "capture", []string{"make", "check"}, 7_000_000, 70, false, 300)

	never := []string{"make", "vet"}
	requireExpectedGateCost(t, s, "orrery", "node check", never, GateCost{CPUUsec: 4_000_000, PeakBytes: 40}, true)
	requireExpectedGateCost(t, s, "orrery", "step gate", never, GateCost{}, false)
}

// TestExpectedCostMeasuredOtherProjectNotCounted: a run in another project is not counted, so a project with no runs of
// its own has no expectation, and its own run's expectation is its own.
func TestExpectedCostMeasuredOtherProjectNotCounted(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"make", "check"}
	ledgerRecord(t, s, "orrery", "node check", argv, 1_000_000, 10, false, 100)
	ledgerRecord(t, s, "elsewhere", "node check", argv, 9_000_000, 90, false, 300)

	requireExpectedGateCost(t, s, "orrery", "node check", argv, GateCost{CPUUsec: 1_000_000, PeakBytes: 10}, true)
	requireExpectedGateCost(t, s, "elsewhere", "node check", argv, GateCost{CPUUsec: 9_000_000, PeakBytes: 90}, true)
	requireExpectedGateCost(t, s, "third", "node check", argv, GateCost{}, false)
	requireExpectedGateCost(t, s, "third", "node check", []string{"make", "vet"}, GateCost{}, false)
}

// TestExpectedCostMeasuredNoRunsUnmeasured: a store with no runs at all reads every command as unmeasured, with no
// error.
func TestExpectedCostMeasuredNoRunsUnmeasured(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	requireExpectedGateCost(t, s, "orrery", "node check", []string{"make", "check"}, GateCost{}, false)
	requireExpectedGateCost(t, s, "orrery", "capture", nil, GateCost{}, false)
}
