package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// exceptionalBase is when the runs these tests record begin; each run ends a whole number of minutes after it.
func exceptionalBase() time.Time {
	return time.UnixMilli(1700000000000)
}

// exceptionalRun returns a step gate run of go test ./... in repository, on machine, in a workspace, that ended minute
// minutes after exceptionalBase, ran for usec microseconds and exited with exit, killed or not.
func exceptionalRun(repository, machine string, minute int, usec int64, exit int, killed bool) ProcessRun {
	return ProcessRun{
		Kind: ProcessRunStepGate, Repository: repository, Machine: machine, Argv: []string{"go", "test", "./..."},
		Workspace: "/work/orrery", Ended: exceptionalBase().Add(time.Duration(minute) * time.Minute), RunUsec: usec,
		Exit: ptrTo(exit), Killed: ptrTo(killed),
	}
}

// recordExceptional records run and fails the test when it cannot.
func recordExceptional(t *testing.T, s *Store, run ProcessRun) int64 {
	t.Helper()
	id, err := s.RecordProcessRun(context.Background(), run)
	if err != nil {
		t.Fatalf("RecordProcessRun %s in %s: %v", run.Kind, run.Repository, err)
	}
	return id
}

// TestExceptionalRunWakesNormalRunTimeMedianOfNewestThirtyPassing checks that NormalRunTime reads the median of the
// newest thirty passing runs of the same kind, command and machine, and ignores older runs and the failed, killed and
// unmatched runs that are newer than all of them.
func TestExceptionalRunWakesNormalRunTimeMedianOfNewestThirtyPassing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	// Thirty-five passing runs, the i-th ending at minute i and running for i+1 seconds. The newest thirty run for six
	// to thirty-five seconds, whose median is the mean of twenty and twenty-one seconds.
	for i := range 35 {
		recordExceptional(t, s, exceptionalRun("orrery", "vermissian", i, int64(i+1)*1_000_000, 0, false))
	}
	// Newer than every passing run, and each a distortion if it were counted: failed, killed, run in no time, on
	// another machine, in another repository, of another kind and of another command.
	const huge = 1_000_000_000
	recordExceptional(t, s, exceptionalRun("orrery", "vermissian", 100, huge, 1, false))
	recordExceptional(t, s, exceptionalRun("orrery", "vermissian", 101, huge, 0, true))
	recordExceptional(t, s, exceptionalRun("orrery", "vermissian", 102, 0, 0, false))
	recordExceptional(t, s, exceptionalRun("orrery", "other-box", 103, huge, 0, false))
	recordExceptional(t, s, exceptionalRun("elsewhere", "vermissian", 104, huge, 0, false))
	kindOther := exceptionalRun("orrery", "vermissian", 105, huge, 0, false)
	kindOther.Kind = ProcessRunCapture
	recordExceptional(t, s, kindOther)
	commandOther := exceptionalRun("orrery", "vermissian", 106, huge, 0, false)
	commandOther.Argv = []string{"make", "check"}
	recordExceptional(t, s, commandOther)

	got, count, err := s.NormalRunTime(ctx, "orrery", ProcessRunStepGate, "go test ./...", "vermissian")
	if err != nil {
		t.Fatalf("NormalRunTime: %v", err)
	}
	if want := 20500 * time.Millisecond; got != want || count != 30 {
		t.Errorf("NormalRunTime = %v over %d runs, want %v over 30", got, count, want)
	}
}

// TestExceptionalRunWakesNormalRunTimeCountsFewRuns checks that NormalRunTime reads a median of the runs it has when it
// has fewer than thirty, with the mean of the two middle run times when their count is even, and that it reads zero and
// zero when it has none.
func TestExceptionalRunWakesNormalRunTimeCountsFewRuns(t *testing.T) {
	t.Parallel()
	t.Run("four passing runs give the mean of the middle two", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		for minute, seconds := range []int64{3, 9, 5, 7} {
			recordExceptional(t, s, exceptionalRun("orrery", "vermissian", minute, seconds*1_000_000, 0, false))
		}
		got, count, err := s.NormalRunTime(ctx, "orrery", ProcessRunStepGate, "go test ./...", "vermissian")
		if err != nil {
			t.Fatalf("NormalRunTime: %v", err)
		}
		if want := 6 * time.Second; got != want || count != 4 {
			t.Errorf("NormalRunTime = %v over %d runs, want %v over 4", got, count, want)
		}
	})
	t.Run("three passing runs give the middle one", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		for minute, seconds := range []int64{3, 9, 5} {
			recordExceptional(t, s, exceptionalRun("orrery", "vermissian", minute, seconds*1_000_000, 0, false))
		}
		got, count, err := s.NormalRunTime(ctx, "orrery", ProcessRunStepGate, "go test ./...", "vermissian")
		if err != nil {
			t.Fatalf("NormalRunTime: %v", err)
		}
		if want := 5 * time.Second; got != want || count != 3 {
			t.Errorf("NormalRunTime = %v over %d runs, want %v over 3", got, count, want)
		}
	})
	t.Run("no passing run gives zero and zero", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		recordExceptional(t, s, exceptionalRun("orrery", "vermissian", 0, 4_000_000, 1, false))
		got, count, err := s.NormalRunTime(ctx, "orrery", ProcessRunStepGate, "go test ./...", "vermissian")
		if err != nil {
			t.Fatalf("NormalRunTime: %v", err)
		}
		if got != 0 || count != 0 {
			t.Errorf("NormalRunTime = %v over %d runs, want 0 over 0", got, count)
		}
	})
}

// TestExceptionalRunChoicesCommandRunsByCommandText checks that CommandRuns reads the runs of a command text in every
// worktree of a repository, of any kind, newest first and at most the limit, and not the runs of another repository's
// or another command's.
func TestExceptionalRunChoicesCommandRunsByCommandText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	// inWorkspace returns the passing go test run that ended minute minutes after the base, in the workspace given.
	inWorkspace := func(minute int, workspace string) ProcessRun {
		run := exceptionalRun("orrery", "vermissian", minute, 1_000_000, 0, false)
		run.Workspace = workspace
		return run
	}
	// The same command text in three worktrees of orrery, one of them an implementer's command, whose Command is the
	// text itself, ended in order by minute. Another command and another repository's run of the same text are newer.
	first := recordExceptional(t, s, inWorkspace(0, "/work/a"))
	second := recordExceptional(t, s, inWorkspace(1, "/work/b"))
	implementer := ProcessRun{
		Kind: ProcessRunImplementerCommand, Repository: "orrery", Machine: "vermissian", Command: "go test ./...",
		Workspace: "/work/c", Ended: exceptionalBase().Add(2 * time.Minute), RunUsec: 1_000_000,
	}
	third := recordExceptional(t, s, implementer)
	fourth := recordExceptional(t, s, inWorkspace(3, "/work/a"))
	otherCommand := exceptionalRun("orrery", "vermissian", 4, 1_000_000, 0, false)
	otherCommand.Argv = []string{"make", "check"}
	recordExceptional(t, s, otherCommand)
	recordExceptional(t, s, exceptionalRun("elsewhere", "vermissian", 5, 1_000_000, 0, false))

	ids := func(runs []ProcessRun) []int64 {
		out := make([]int64, 0, len(runs))
		for _, run := range runs {
			out = append(out, run.ID)
		}
		return out
	}
	t.Run("newest first across worktrees and kinds", func(t *testing.T) {
		t.Parallel()
		runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 10)
		if err != nil {
			t.Fatalf("CommandRuns: %v", err)
		}
		want := []int64{fourth, third, second, first}
		if got := ids(runs); !slices.Equal(got, want) {
			t.Errorf("CommandRuns ids = %v, want %v", got, want)
		}
		for _, run := range runs {
			if run.CommandKey != "go test ./..." {
				t.Errorf("run %d CommandKey = %q, want %q", run.ID, run.CommandKey, "go test ./...")
			}
		}
	})
	t.Run("at most the limit", func(t *testing.T) {
		t.Parallel()
		runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 2)
		if err != nil {
			t.Fatalf("CommandRuns: %v", err)
		}
		if want := []int64{fourth, third}; !slices.Equal(ids(runs), want) {
			t.Errorf("CommandRuns limit 2 ids = %v, want %v", ids(runs), want)
		}
	})
	t.Run("a limit of zero returns none", func(t *testing.T) {
		t.Parallel()
		runs, err := s.CommandRuns(ctx, "orrery", "go test ./...", 0)
		if err != nil {
			t.Fatalf("CommandRuns: %v", err)
		}
		if len(runs) != 0 {
			t.Errorf("CommandRuns limit 0 = %v, want none", ids(runs))
		}
	})
}
