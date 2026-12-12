package store

import (
	"testing"
	"time"
)

// stallPointKey is the command key of the runs these tests record: go test ./... with no workspace.
const stallPointKey = "go test ./..."

// stallPointRun returns a step gate run of go test ./... in orrery on machine that ended minute minutes after
// exceptionalBase, exited with exit, was killed or not, and recorded stall as its longest stall, or none when stall is
// nil.
func stallPointRun(machine string, minute int, stall *int64, exit int, killed bool) ProcessRun {
	return ProcessRun{
		Kind: ProcessRunStepGate, Repository: "orrery", Machine: machine, Argv: []string{"go", "test", "./..."},
		Ended: exceptionalBase().Add(time.Duration(minute) * time.Minute), LongestStallUsec: stall,
		Exit: ptrTo(exit), Killed: ptrTo(killed),
	}
}

// recordStallPointRun records run and fails the test when it cannot.
func recordStallPointRun(t *testing.T, s *Store, run ProcessRun) {
	t.Helper()
	if _, err := s.RecordProcessRun(t.Context(), run); err != nil {
		t.Fatalf("RecordProcessRun %s on %s: %v", run.Kind, run.Machine, err)
	}
}

// checkCommandStallPoint fails the test unless CommandStallPoint of key in orrery reads want over wantRuns runs.
func checkCommandStallPoint(t *testing.T, s *Store, key string, want time.Duration, wantRuns int) {
	t.Helper()
	got, runs, err := s.CommandStallPoint(t.Context(), "orrery", key)
	if err != nil {
		t.Fatalf("CommandStallPoint of %q: %v", key, err)
	}
	if got != want || runs != wantRuns {
		t.Errorf("CommandStallPoint of %q = %v over %d runs, want %v over %d", key, got, runs, want, wantRuns)
	}
}

// TestCommandStallPointLargestOfNewestTenPassingRuns checks that CommandStallPoint reads the largest stall of the
// newest ten passing runs that recorded one, and ignores the older runs past the tenth.
func TestCommandStallPointLargestOfNewestTenPassingRuns(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	// The oldest passing run has the largest stall, but it is the eleventh newest, so it is past the tenth.
	recordStallPointRun(t, s, stallPointRun("vermissian", 0, ptrTo(int64(90_000_000)), 0, false))
	// The newest ten passing runs, ending at minutes one to ten, stall for these seconds; the largest is nine.
	for minute, seconds := range []int64{4, 9, 2, 7, 3, 6, 1, 5, 8, 3} {
		recordStallPointRun(t, s, stallPointRun("vermissian", minute+1, ptrTo(seconds*1_000_000), 0, false))
	}
	checkCommandStallPoint(t, s, stallPointKey, 9*time.Second, 10)
}

// TestCommandStallPointLeavesOutKilledFailedAndUnstalledRuns checks that CommandStallPoint leaves out the killed runs,
// the failed runs, the runs that recorded no stall and the runs of another command, however recent they are.
func TestCommandStallPointLeavesOutKilledFailedAndUnstalledRuns(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	recordStallPointRun(t, s, stallPointRun("vermissian", 1, ptrTo(int64(3_000_000)), 0, false))
	recordStallPointRun(t, s, stallPointRun("vermissian", 2, ptrTo(int64(4_000_000)), 0, false))
	// Newer than every passing run, and each a distortion if it were counted.
	const huge = 900_000_000
	recordStallPointRun(t, s, stallPointRun("vermissian", 3, ptrTo(int64(huge)), 0, true))
	recordStallPointRun(t, s, stallPointRun("vermissian", 4, ptrTo(int64(huge)), 1, false))
	recordStallPointRun(t, s, stallPointRun("vermissian", 5, nil, 0, false))
	other := stallPointRun("vermissian", 6, ptrTo(int64(huge)), 0, false)
	other.Argv = []string{"make", "check"}
	recordStallPointRun(t, s, other)
	checkCommandStallPoint(t, s, stallPointKey, 4*time.Second, 2)
}

// TestCommandStallPointCountsEveryMachine checks that CommandStallPoint reads the runs of a command on every machine
// together, so the largest stall may be one a run on another machine recorded.
func TestCommandStallPointCountsEveryMachine(t *testing.T) {
	t.Parallel()
	s := openSyncStore(t)
	recordStallPointRun(t, s, stallPointRun("vermissian", 1, ptrTo(int64(2_000_000)), 0, false))
	recordStallPointRun(t, s, stallPointRun("other-box", 2, ptrTo(int64(7_000_000)), 0, false))
	recordStallPointRun(t, s, stallPointRun("vermissian", 3, ptrTo(int64(5_000_000)), 0, false))
	checkCommandStallPoint(t, s, stallPointKey, 7*time.Second, 3)
}

// TestCommandStallPointNoRunGivesZero checks that CommandStallPoint reads zero over zero when no passing run of the
// command recorded a stall: when none is recorded, when the only one is not passing, and when the only one has no
// stall.
func TestCommandStallPointNoRunGivesZero(t *testing.T) {
	t.Parallel()
	t.Run("no run is recorded", func(t *testing.T) {
		t.Parallel()
		checkCommandStallPoint(t, openSyncStore(t), stallPointKey, 0, 0)
	})
	t.Run("the only run failed", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		recordStallPointRun(t, s, stallPointRun("vermissian", 1, ptrTo(int64(6_000_000)), 1, false))
		checkCommandStallPoint(t, s, stallPointKey, 0, 0)
	})
	t.Run("the only passing run recorded no stall", func(t *testing.T) {
		t.Parallel()
		s := openSyncStore(t)
		recordStallPointRun(t, s, stallPointRun("vermissian", 1, nil, 0, false))
		checkCommandStallPoint(t, s, stallPointKey, 0, 0)
	})
}
