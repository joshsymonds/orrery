package store

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// rulingRunArgv returns the argv of the runs the ruling tests record, whose command key is "go test ./...".
func rulingRunArgv() []string {
	return []string{"go", "test", "./..."}
}

// recordGrantRun records a capture run of rulingRunArgv in orrery under grant, which started at started and ended at
// ended, unix milliseconds, and whose longest stall is stall microseconds. It returns the run's id.
func recordGrantRun(t *testing.T, s *Store, grant string, started, ended int64, stall int64) int64 {
	t.Helper()
	id, err := s.RecordProcessRun(context.Background(), ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: rulingRunArgv(), Grant: grant,
		Started: time.UnixMilli(started), Ended: time.UnixMilli(ended), LongestStallUsec: ptrTo(stall),
		HeldUsec: ptrTo(stall + 1),
	})
	if err != nil {
		t.Fatalf("RecordProcessRun under grant %s: %v", grant, err)
	}
	return id
}

// addRuling adds ruling and returns it with the id AddRunRuling gave it. It fails the test when the ruling is not added.
func addRuling(t *testing.T, s *Store, ruling RunRuling) RunRuling {
	t.Helper()
	id, err := s.AddRunRuling(context.Background(), ruling)
	if err != nil {
		t.Fatalf("AddRunRuling on grant %s: %v", ruling.Grant, err)
	}
	ruling.ID = id
	return ruling
}

// TestRunRulingsAddedAndReadBackNewestFirst adds rulings to two grants and reads one grant's back: each ruling reads back
// with every field it was added with, the zero next look reads as zero, and the rulings come newest first, with equal
// times ordered by the newer ruling first.
func TestRunRulingsAddedAndReadBackNewestFirst(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	first := addRuling(t, s, RunRuling{
		Grant: "g-1", Epic: "epic-a", Task: "task-1", At: time.UnixMilli(150_000), Who: "planner",
		Woke: "stall over the limit", Choice: "retry", Reason: "a transient stall", NextLook: time.UnixMilli(900_000),
	})
	other := addRuling(t, s, RunRuling{
		Grant: "g-2", Epic: "epic-b", Task: "task-2", At: time.UnixMilli(160_000), Who: "owner", Choice: "stop",
	})
	second := addRuling(t, s, RunRuling{
		Grant: "g-1", Epic: "epic-a", Task: "task-1", At: time.UnixMilli(300_000), Who: "owner", Choice: "stop",
	})
	third := addRuling(t, s, RunRuling{
		Grant: "g-1", Epic: "epic-a", Task: "task-1", At: time.UnixMilli(300_000), Who: "planner", Woke: "rerun asked",
		Choice: "rerun", Reason: "the stall was the host's", NextLook: time.UnixMilli(1_200_000),
	})
	if other.ID == first.ID || second.ID == third.ID {
		t.Fatalf("ruling ids %d, %d, %d, %d are not distinct", first.ID, other.ID, second.ID, third.ID)
	}

	got, err := s.RunRulings(ctx, "g-1")
	if err != nil {
		t.Fatalf("RunRulings g-1: %v", err)
	}
	want := []RunRuling{third, second, first}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("RunRulings g-1 = %+v, want %+v", got, want)
	}
	if got, err := s.RunRulings(ctx, "g-3"); err != nil || len(got) != 0 {
		t.Errorf("RunRulings of a grant with none = %+v, %v, want none", got, err)
	}
}

// TestRunRulingsCommandRunsCarryLongestStallGrantAndLastRuling records a run under a grant with two rulings inside its
// time and one outside it, and one ruling of another grant inside it. The run reads back with its longest stall, its grant
// and the newest of its grant's rulings inside its time as its last ruling.
func TestRunRulingsCommandRunsCarryLongestStallGrantAndLastRuling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	run := recordGrantRun(t, s, "g-1", 100_000, 200_000, 7_000)
	addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(150_000), Who: "planner", Choice: "retry"})
	last := addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(180_000), Who: "owner", Choice: "stop"})
	addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(250_000), Who: "owner", Choice: "retry"})
	addRuling(t, s, RunRuling{Grant: "g-2", At: time.UnixMilli(190_000), Who: "owner", Choice: "stop"})

	runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 10)
	if err != nil {
		t.Fatalf("CommandRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != run {
		t.Fatalf("CommandRuns = %+v, want only run %d", runs, run)
	}
	got := runs[0]
	if got.Grant != "g-1" {
		t.Errorf("run grant = %q, want g-1", got.Grant)
	}
	if want := ptrTo(int64(7_000)); !reflect.DeepEqual(got.LongestStallUsec, want) {
		t.Errorf("run longest stall = %v, want %d", got.LongestStallUsec, *want)
	}
	if want := ptrTo(int64(7_001)); !reflect.DeepEqual(got.HeldUsec, want) {
		t.Errorf("run held time = %v, want %d", got.HeldUsec, *want)
	}
	if !reflect.DeepEqual(got.LastRuling, &last) {
		t.Errorf("run last ruling = %+v, want %+v", got.LastRuling, last)
	}
}

// TestRunRulingsNeverRuledRunCarriesNoRuling reads two runs with no ruling: one whose grant has no ruling, and one with no
// grant, in the time of a ruling on another grant. Neither carries a last ruling.
func TestRunRulingsNeverRuledRunCarriesNoRuling(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	ungranted, err := s.RecordProcessRun(ctx, ProcessRun{
		Kind: ProcessRunCapture, Repository: "orrery", Argv: rulingRunArgv(),
		Started: time.UnixMilli(100_000), Ended: time.UnixMilli(200_000),
	})
	if err != nil {
		t.Fatalf("RecordProcessRun without a grant: %v", err)
	}
	granted := recordGrantRun(t, s, "g-3", 100_000, 200_000, 5)
	addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(150_000), Who: "owner", Choice: "stop"})

	runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 10)
	if err != nil {
		t.Fatalf("CommandRuns: %v", err)
	}
	if len(runs) != 2 {
		t.Fatalf("CommandRuns = %d runs, want 2", len(runs))
	}
	for _, run := range runs {
		if run.LastRuling != nil {
			t.Errorf("run %d (grant %q) last ruling = %+v, want none", run.ID, run.Grant, run.LastRuling)
		}
	}
	// Both end at the same time, so the newer run, the grant's, comes first.
	if got := []int64{runs[0].ID, runs[1].ID}; !reflect.DeepEqual(got, []int64{granted, ungranted}) {
		t.Errorf("CommandRuns ids = %v, want %v", got, []int64{granted, ungranted})
	}
}

// TestRunRulingsRerunCarriesNoRulingOfItsAttempt records a stopped attempt that its grant's ruling stopped and a rerun in
// place under the same grant, which started after the attempt and ended later. The attempt carries the ruling and the
// rerun carries none, though the grant has a ruling between them.
func TestRunRulingsRerunCarriesNoRulingOfItsAttempt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	attempt := recordGrantRun(t, s, "g-1", 100_000, 200_000, 7_000)
	rerun := recordGrantRun(t, s, "g-1", 300_000, 400_000, 8_000)
	stop := addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(150_000), Who: "owner", Choice: "stop"})
	addRuling(t, s, RunRuling{Grant: "g-1", At: time.UnixMilli(250_000), Who: "planner", Choice: "rerun"})

	runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 10)
	if err != nil {
		t.Fatalf("CommandRuns: %v", err)
	}
	byID := map[int64]ProcessRun{}
	for _, run := range runs {
		byID[run.ID] = run
	}
	if got := byID[attempt]; got.Grant != "g-1" || !reflect.DeepEqual(got.LastRuling, &stop) {
		t.Errorf("attempt %d grant %q last ruling %+v, want g-1 with %+v", attempt, got.Grant, got.LastRuling, stop)
	}
	if got, ok := byID[rerun]; !ok || got.Grant != "g-1" || got.LastRuling != nil {
		t.Errorf("rerun %d grant %q last ruling %+v, want g-1 with none", rerun, got.Grant, got.LastRuling)
	}
}
