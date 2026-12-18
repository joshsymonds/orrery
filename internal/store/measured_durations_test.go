package store

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// requireMeasuredDurations fails unless MeasuredDurations of project returns want.
func requireMeasuredDurations(t *testing.T, s *Store, project string, want []MeasuredDuration) {
	t.Helper()
	got, err := s.MeasuredDurations(context.Background(), project)
	if err != nil {
		t.Fatalf("MeasuredDurations %s: %v", project, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MeasuredDurations %s = %+v, want %+v", project, got, want)
	}
}

// TestWatchMeasuredDurationsStoreLatestPerCommand checks that MeasuredDurations gives each distinct kind and argv of a
// project's gate runs the run time of its latest run that was not killed and has a measured run time, newest first by
// the end of that run, leaving out the runs killed, unmeasured, or of another project, and that it has no cap on the
// count of commands.
func TestWatchMeasuredDurationsStoreLatestPerCommand(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	capture := []string{"go", "test", "./..."}
	recordRunTime(t, s, "orrery", "capture", capture, GateCost{}, 1_000_000, false, 100)
	recordRunTime(t, s, "orrery", "capture", capture, GateCost{}, 2_000_000, false, 200)
	recordRunTime(t, s, "orrery", "capture", capture, GateCost{}, 9_000_000, true, 300)
	recordRunTime(t, s, "orrery", "capture", capture, GateCost{}, 0, false, 400)
	recordRunTime(t, s, "orrery", "node check", capture, GateCost{}, 3_000_000, false, 180)
	recordRunTime(t, s, "orrery", "node check", []string{"make", "check"}, GateCost{}, 5_000_000, false, 150)
	recordRunTime(t, s, "orrery", "capture", []string{"go", "vet"}, GateCost{}, 7_000_000, true, 250)
	recordRunTime(t, s, "orrery", "step gate", []string{"make", "lint"}, GateCost{}, 0, false, 260)
	recordRunTime(t, s, "solo", "capture", capture, GateCost{}, 8_000_000, false, 500)
	requireMeasuredDurations(t, s, "orrery", []MeasuredDuration{
		{Kind: "capture", Argv: capture, RunUsec: 2_000_000},
		{Kind: "node check", Argv: capture, RunUsec: 3_000_000},
		{Kind: "node check", Argv: []string{"make", "check"}, RunUsec: 5_000_000},
	})

	for i := range 40 {
		argv := []string{"cmd", strconv.Itoa(i)}
		recordRunTime(t, s, "many", "capture", argv, GateCost{}, int64(i+1), false, int64(i))
	}
	got, err := s.MeasuredDurations(context.Background(), "many")
	if err != nil {
		t.Fatalf("MeasuredDurations many: %v", err)
	}
	if len(got) != 40 {
		t.Errorf("MeasuredDurations many has %d commands, want all 40", len(got))
	}
}

// TestWatchMeasuredDurationsStoreOneCommandAcrossWorktrees checks that runs of one command in different worktrees, which
// name their own worktree in their argv, are one command of MeasuredDurations: its CommandKey. The command's line is
// its latest run's argv and run time.
func TestWatchMeasuredDurationsStoreOneCommandAcrossWorktrees(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	killed := false
	for i, workspace := range []string{"/w/check-1", "/w/check-2"} {
		if _, err := s.RecordProcessRun(context.Background(), ProcessRun{
			Kind: "node check", Repository: "orrery", Argv: []string{"just", "check", "--dir", workspace},
			Workspace: workspace, Cost: &GateCost{}, RunUsec: int64(i+1) * 1_000_000, Killed: &killed,
			Ended: ledgerTime(int64(100 + i)),
		}); err != nil {
			t.Fatalf("RecordProcessRun in %s: %v", workspace, err)
		}
	}
	requireMeasuredDurations(t, s, "orrery", []MeasuredDuration{
		{Kind: "node check", Argv: []string{"just", "check", "--dir", "/w/check-2"}, RunUsec: 2_000_000},
	})
}

// TestMeasuredDurationsQueryPlan catches a repository scan nested inside each historical run.
func TestMeasuredDurationsQueryPlan(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	const name = "MeasuredDurations"
	query := sqlcQueryTexts(t)[name]
	details := planDetails(t, s.read.DB, name, query)
	for _, detail := range details {
		if strings.Contains(detail, "CORRELATED") {
			t.Errorf("per-run subquery in duration history: %s", detail)
		}
	}
	if !strings.Contains(strings.Join(details, " "), "repository = $1") {
		t.Errorf("missing indexed project lookup: %v", details)
	}
}

func TestMeasuredDurationsEqualEnds(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	argv := []string{"check"}
	recordRunTime(t, s, "app", "release step", argv, GateCost{}, 10, false, 100)
	recordRunTime(t, s, "app", "capture", argv, GateCost{}, 20, false, 100)
	recordRunTime(t, s, "app", "release step", argv, GateCost{}, 30, false, 100)
	recordRunTime(t, s, "app", "command", argv, GateCost{}, 40, false, 101)
	requireMeasuredDurations(t, s, "app", []MeasuredDuration{
		{Kind: "release step", Argv: argv, RunUsec: 30},
		{Kind: "capture", Argv: argv, RunUsec: 20},
	})
}
