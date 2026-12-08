package store_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// runCostStore returns a store seeded from the migrated image in a file of its own, closed when the test ends.
func runCostStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	s, err := store.Open(context.Background(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

// runCostRun is a run of the orrery repository the run-cost history tests record: its kind, epic, host and reported
// machine, its argv, how it exited, whether it was killed, when it ended in seconds after the base, and its output.
type runCostRun struct {
	Kind, Epic, Host, Machine string
	Argv                      []string
	Exit                      int
	Killed                    bool
	Ended                     int64
	Output                    string
}

// runCostRecord records run and returns its id.
func runCostRecord(t *testing.T, s *store.Store, run runCostRun) int64 {
	t.Helper()
	exit, killed := run.Exit, run.Killed
	id, err := s.RecordProcessRun(context.Background(), store.ProcessRun{
		Kind: run.Kind, Repository: "orrery", Epic: run.Epic, Host: run.Host, Machine: run.Machine, Argv: run.Argv,
		Exit: &exit, Killed: &killed, Ended: time.Unix(1700000000+run.Ended, 0), Output: run.Output,
	})
	if err != nil {
		t.Fatalf("RecordProcessRun %+v: %v", run, err)
	}
	return id
}

// runCostHistory returns the gate history of the orrery repository for the query given, failing on an error.
func runCostHistory(t *testing.T, s *store.Store, q store.GateHistoryQuery) []store.RecordedRun {
	t.Helper()
	q.Repository = "orrery"
	history, err := s.GateHistory(context.Background(), q)
	if err != nil {
		t.Fatalf("GateHistory %+v: %v", q, err)
	}
	return history
}

// runCostIDs returns the ids of runs, in order.
func runCostIDs(runs []store.RecordedRun) []int64 {
	ids := make([]int64, 0, len(runs))
	for _, run := range runs {
		ids = append(ids, run.Run.ID)
	}
	return ids
}

// TestRunCostSlowdownsHistoryLeavesOutTheEpicsOwnRuns checks that the gate history of an epic leaves out the runs the
// epic itself ran, and keeps the runs of the same command that other epics ran.
func TestRunCostSlowdownsHistoryLeavesOutTheEpicsOwnRuns(t *testing.T) {
	t.Parallel()
	s := runCostStore(t)
	argv := []string{"make", "check"}
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunStepGate, Epic: "epic-a", Host: "host-1", Machine: "vermissian", Argv: argv, Ended: 10,
	})
	other := runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunStepGate, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv, Ended: 20,
	})

	history := runCostHistory(t, s, store.GateHistoryQuery{
		CommandKey: "make check", Epic: "epic-a", Machine: "vermissian", Limit: 30,
	})
	if got, want := runCostIDs(history), []int64{other}; !reflect.DeepEqual(got, want) {
		t.Errorf("gate history of epic-a = runs %v, want %v", got, want)
	}
}

// TestRunCostSlowdownsHistoryLeavesOutFailedKilledAndOtherMachineRuns checks that the gate history keeps only the runs
// that exited 0 and were not killed on the machine asked for. A run with no reported machine is on its host's machine.
func TestRunCostSlowdownsHistoryLeavesOutFailedKilledAndOtherMachineRuns(t *testing.T) {
	t.Parallel()
	s := runCostStore(t)
	argv := []string{"make", "check"}
	kept := runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv, Ended: 10,
	})
	keptByHost := runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "vermissian", Argv: argv, Ended: 12,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
		Exit: 1, Ended: 14,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
		Killed: true, Ended: 16,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "box-2", Argv: argv, Ended: 18,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "box-2", Argv: argv, Ended: 20,
	})

	history := runCostHistory(t, s, store.GateHistoryQuery{
		CommandKey: "make check", Epic: "epic-a", Machine: "vermissian", Limit: 30,
	})
	if got, want := runCostIDs(history), []int64{keptByHost, kept}; !reflect.DeepEqual(got, want) {
		t.Errorf("gate history on vermissian = runs %v, want %v", got, want)
	}
}

// TestRunCostSlowdownsHistoryKeepsTheNewestThirty checks that the gate history of a command holds at most its limit of
// runs, the newest by end, and that each run comes with its tests in stored order, longest first.
func TestRunCostSlowdownsHistoryKeepsTheNewestThirty(t *testing.T) {
	t.Parallel()
	s := runCostStore(t)
	argv := []string{"make", "check"}
	var ids []int64
	for ended := int64(1); ended <= 35; ended++ {
		ids = append(ids, runCostRecord(t, s, runCostRun{
			Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
			Ended: ended,
		}))
	}
	newest := ids[len(ids)-1]
	tests := []store.ProcessRunTest{
		{Name: "TestQuick", Package: "p", Duration: time.Millisecond, Outcome: store.TestPassed},
		{Name: "TestSlow", Package: "p", Duration: 5 * time.Millisecond, Outcome: store.TestPassed},
	}
	if err := s.RecordProcessRunTests(context.Background(), newest, tests); err != nil {
		t.Fatalf("RecordProcessRunTests: %v", err)
	}

	history := runCostHistory(t, s, store.GateHistoryQuery{
		CommandKey: "make check", Epic: "epic-a", Machine: "vermissian", Limit: 30,
	})
	want := make([]int64, 0, 30)
	for i := len(ids) - 1; i >= len(ids)-30; i-- {
		want = append(want, ids[i])
	}
	if got := runCostIDs(history); !reflect.DeepEqual(got, want) {
		t.Fatalf("gate history = runs %v, want the newest thirty %v", got, want)
	}
	wantTests := []store.ProcessRunTest{tests[1], tests[0]}
	if got := history[0].Tests; !reflect.DeepEqual(got, wantTests) {
		t.Errorf("tests of run %d = %+v, want %+v", newest, got, wantTests)
	}
}

// TestRunCostSlowdownsCheckRunReadsTheNodeCheckRun checks that CheckRun returns the newest run whose output is the
// check's id, with its tests, and that a check with no run has none.
func TestRunCostSlowdownsCheckRunReadsTheNodeCheckRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := runCostStore(t)
	argv := []string{"make", "check"}
	newestByEnd := runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
		Output: "node check c-1", Ended: 20,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
		Output: "node check c-1", Ended: 10,
	})
	runCostRecord(t, s, runCostRun{
		Kind: store.ProcessRunNodeCheck, Epic: "epic-b", Host: "host-1", Machine: "vermissian", Argv: argv,
		Output: "node check c-2", Ended: 30,
	})
	tests := []store.ProcessRunTest{
		{Name: "TestOnly", Package: "p", Duration: 2 * time.Millisecond, Outcome: store.TestFailed},
	}
	if err := s.RecordProcessRunTests(ctx, newestByEnd, tests); err != nil {
		t.Fatalf("RecordProcessRunTests: %v", err)
	}

	run, found, err := s.CheckRun(ctx, "c-1")
	if err != nil {
		t.Fatalf("CheckRun c-1: %v", err)
	}
	if !found || run.Run.ID != newestByEnd || !reflect.DeepEqual(run.Tests, tests) {
		t.Errorf("CheckRun c-1 = run %d with tests %+v, %t; want run %d with tests %+v, true",
			run.Run.ID, run.Tests, found, newestByEnd, tests)
	}
	if _, found, err = s.CheckRun(ctx, "c-9"); err != nil || found {
		t.Errorf("CheckRun c-9 = found %t, error %v; want no run and no error", found, err)
	}
}

// TestRunCostSlowdownsReviewSlowdownsRoundTrip checks that the slowdowns stored for an epic's review are read back with
// the review, that a later store replaces them, and that an epic with none stored reads "".
func TestRunCostSlowdownsReviewSlowdownsRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := runCostStore(t)
	at := time.Unix(1700000000, 0)
	if err := s.StartNodes(ctx, "epic-a", []store.NodeRun{
		{Path: "review", ID: "id-review", Node: "review", Kind: "review", Attempt: 1},
	}, nil, at); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.FreezeReview(ctx, "epic-a", "review", 1, "rev-7", at); err != nil {
		t.Fatalf("FreezeReview: %v", err)
	}
	readSlowdowns := func(want string) {
		t.Helper()
		review, err := s.EpicReview(ctx, "epic-a")
		if err != nil {
			t.Fatalf("EpicReview: %v", err)
		}
		if review.Slowdowns != want {
			t.Errorf("Slowdowns of epic-a = %q, want %q", review.Slowdowns, want)
		}
	}

	readSlowdowns("")
	if err := s.SetReviewSlowdowns(ctx, "epic-a", "rev-7", "first"); err != nil {
		t.Fatalf("SetReviewSlowdowns: %v", err)
	}
	readSlowdowns("first")
	if err := s.SetReviewSlowdowns(ctx, "epic-a", "rev-7", "second"); err != nil {
		t.Fatalf("SetReviewSlowdowns again: %v", err)
	}
	readSlowdowns("second")
}
