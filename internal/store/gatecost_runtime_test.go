package store

import (
	"context"
	"testing"
)

// recordRunTime stores one run of argv in project, of kind, that measured cost and ran for runUsec microseconds of
// wall-clock time, was killed or not, and ended at offset seconds after the base.
func recordRunTime(
	t *testing.T,
	s *Store,
	project, kind string,
	argv []string,
	cost GateCost,
	runUsec int64,
	killed bool,
	offset int64,
) {
	t.Helper()
	run := GateCostRun{
		Project: project, Kind: kind, Argv: argv, Cost: cost, RunUsec: runUsec, Killed: killed,
		Ended: ledgerTime(offset),
	}
	if err := s.RecordGateCost(context.Background(), run); err != nil {
		t.Fatalf("RecordGateCost %s %s %v: %v", project, kind, argv, err)
	}
}

// requireExpectedRunTime fails unless ExpectedGateCost of project, kind and argv returns the cost want and the run time
// wantRunUsec, with ok set.
func requireExpectedRunTime(
	t *testing.T, s *Store, project, kind string, argv []string, want GateCost, wantRunUsec int64,
) {
	t.Helper()
	got, runUsec, found, err := s.ExpectedGateCost(context.Background(), project, kind, argv)
	if err != nil {
		t.Fatalf("ExpectedGateCost %s %s %v: %v", project, kind, argv, err)
	}
	if !found || got != want || runUsec != wantRunUsec {
		t.Errorf("ExpectedGateCost %s %s %v = %+v, run %d, %t; want %+v, run %d, true",
			project, kind, argv, got, runUsec, found, want, wantRunUsec)
	}
}

// TestGateCostRunTime checks that the ledger of gate runs keeps each run's wall-clock run time, that ExpectedGateCost
// returns the run time of the run it chooses along with that run's cost, that a run stored before the run time column
// was added reads as unmeasured run time, and that GrantGranted reads a live grant's start and no other grant's.
func TestGateCostRunTime(t *testing.T) {
	t.Parallel()
	t.Run("live grant's start reads back", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		granted := ledgerTime(40)
		if err := s.AddGrant(ctx, grantRowOf("grant-1", granted)); err != nil {
			t.Fatalf("AddGrant: %v", err)
		}
		got, err := s.GrantGranted(ctx, "grant-1")
		if err != nil {
			t.Fatalf("GrantGranted: %v", err)
		}
		if !got.Equal(granted) {
			t.Errorf("GrantGranted = %v, want %v", got, granted)
		}
		if _, err := s.GrantGranted(ctx, "grant-2"); err == nil {
			t.Error("GrantGranted of a grant that is not live = nil error, want one")
		}
	})
	t.Run("expected run time is the chosen run's", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		argv := []string{"go", "test", "./..."}
		recordRunTime(
			t,
			s,
			"orrery",
			"capture",
			argv,
			GateCost{CPUUsec: 2_000_000, PeakBytes: 20},
			9_000_000,
			false,
			100,
		)
		// The latest run is killed, so it is left out with its run time.
		recordRunTime(
			t,
			s,
			"orrery",
			"capture",
			argv,
			GateCost{CPUUsec: 5_000_000, PeakBytes: 500},
			30_000_000,
			true,
			200,
		)
		recordRunTime(
			t,
			s,
			"orrery",
			"capture",
			argv,
			GateCost{CPUUsec: 3_000_000, PeakBytes: 300},
			12_000_000,
			false,
			150,
		)
		requireExpectedRunTime(
			t,
			s,
			"orrery",
			"capture",
			argv,
			GateCost{CPUUsec: 3_000_000, PeakBytes: 300},
			12_000_000,
		)

		// A command never run is expected at the latest run of its kind, with that run's run time.
		requireExpectedRunTime(t, s, "orrery", "capture", []string{"go", "vet"},
			GateCost{CPUUsec: 3_000_000, PeakBytes: 300}, 12_000_000)
	})
	t.Run("row stored before the column reads as unmeasured", func(t *testing.T) {
		t.Parallel()
		s, provider := storeAtVersion(t, 166)
		argv := []string{"go", "test", "./..."}
		if _, err := s.db.DB.ExecContext(context.Background(), `INSERT INTO gate_costs
			(project, kind, argv, cpu_usec, peak_bytes, killed, ended)
			VALUES ('orrery', 'capture', '["go","test","./..."]', 4000000, 40, 0, 1700000100)`); err != nil {
			t.Fatalf("insert run before the run time column: %v", err)
		}
		if _, err := provider.Up(context.Background()); err != nil {
			t.Fatalf("Up to the latest version: %v", err)
		}
		requireExpectedRunTime(t, s, "orrery", "capture", argv, GateCost{CPUUsec: 4_000_000, PeakBytes: 40}, 0)
	})
}
