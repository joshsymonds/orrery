package interpret

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The id of the Done gate check that fails at the candidate, beside runCostDoneID, which passes there, and the
// machines their runs ran on: the failed run on vermissian and the passing rerun on orrery-gate-2.
const (
	candidateFailedID      = "done-lint-failed-check"
	candidateFailedMachine = "vermissian"
	candidatePassedMachine = "orrery-gate-2"
)

// candidateSetup stores the test epic as runCostSetup does, and adds to its integrate run a second Done gate check of
// lint at candidate, candidateFailedID, which ends with exit 1, so the run has one check that passed and one that failed.
func candidateSetup(t *testing.T, s *store.Store, path, repo, base, candidate string) {
	t.Helper()
	ctx := context.Background()
	runCostSetup(t, s, path, repo, base, candidate)
	done, err := s.NodeCheck(ctx, runCostDoneID)
	if err != nil {
		t.Fatalf("NodeCheck %s: %v", runCostDoneID, err)
	}
	failed := store.NodeCheck{
		ID:       candidateFailedID,
		Epic:     runEpic,
		Path:     done.Path,
		Revision: candidate,
		Argv:     runCostArgv(),
		Gate:     runCostGate,
	}
	checks := &fakeChecks{store: s}
	if _, err = checks.Run(ctx, failed); err != nil {
		t.Fatalf("Run check %s: %v", failed.ID, err)
	}
	end := store.NodeCheckEnd{Exit: 1, Stdout: "lint: 1 finding\n"}
	if err = s.EndNodeCheck(ctx, failed.ID, end, runClock()); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", failed.ID, err)
	}
}

// candidateRecord records a run of the test gate in repo under runEpic on machine, which exited with exit, ran for
// duration, and ended ended seconds after the test clock's base. output names the check the run is the run of. It
// returns the run's id.
func candidateRecord(
	t *testing.T,
	s *store.Store,
	repo, machine, output string,
	exit int,
	ended int64,
	duration time.Duration,
) int64 {
	t.Helper()
	end := runClock().Add(time.Duration(ended) * time.Second)
	killed := false
	id, err := s.RecordProcessRun(context.Background(), store.ProcessRun{
		Kind:       store.ProcessRunNodeCheck,
		Repository: repo,
		Epic:       runEpic,
		Argv:       runCostArgv(),
		Machine:    machine,
		Started:    end.Add(-duration),
		Ended:      end,
		RunUsec:    duration.Microseconds(),
		Exit:       &exit,
		Killed:     &killed,
		Output:     output,
	})
	if err != nil {
		t.Fatalf("RecordProcessRun of %s on %s: %v", output, machine, err)
	}
	return id
}

// TestRunCostCandidatePassed: at one revision, a Done gate check that failed on one machine and a passing rerun of
// the same gate on another are both recorded. Only the passing run is a candidate, so the slowdowns at the revision
// name the passing run on its machine and never the failed run.
func TestRunCostCandidatePassed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openNodeStore(t)
	repo, base, candidate := runCostRepo(t, "[run_cost]\ngate_floor = 5\n")
	candidateSetup(t, s, path, repo, base, candidate)
	failedRun := candidateRecord(
		t,
		s,
		repo,
		candidateFailedMachine,
		"node check "+candidateFailedID,
		1,
		100,
		400*time.Second,
	)
	passedRun := candidateRecord(
		t,
		s,
		repo,
		candidatePassedMachine,
		"node check "+runCostDoneID,
		0,
		101,
		30*time.Second,
	)

	runner := reviewWorkRunner(s, nil, &reviewWorkReviewers{}, nil)
	listed, err := runner.slowdownsAt(ctx, epicOf(t, s), candidate)
	if err != nil {
		t.Fatalf("slowdownsAt: %v", err)
	}
	if len(listed) == 0 {
		t.Fatalf(
			"slowdowns = none, want the passing run %d on %s listed",
			passedRun,
			candidatePassedMachine,
		)
	}
	for _, entry := range listed {
		t.Logf("listed %s on %s: run %d, %s s", entry.Gate, entry.Machine, entry.Candidate.Run,
			costSeconds(entry.Candidate.Duration))
		if entry.Candidate.Run == failedRun {
			t.Errorf(
				"slowdown %+v names the failed run %d, want only the passing run",
				entry,
				failedRun,
			)
		}
		if entry.Candidate.Run != passedRun || entry.Machine != candidatePassedMachine {
			t.Errorf("slowdown %+v names run %d on %s, want the passing run %d on %s",
				entry, entry.Candidate.Run, entry.Machine, passedRun, candidatePassedMachine)
		}
	}
}

// TestCostBlockNamesCommandAndMachine: two slowdowns of one gate name, lint, with different argv on two machines.
// Each block's header and each must_not name the command and machine of its own run, and neither names the other's.
func TestCostBlockNamesCommandAndMachine(t *testing.T) {
	t.Parallel()
	gateRun := runcost.Slowdown{
		Gate:    runCostGate,
		Argv:    []string{"make", "lint"},
		Machine: candidateFailedMachine,
		Candidate: runcost.Sample{
			Duration: 30 * time.Second,
		},
		Mean:      10 * time.Second,
		Deviation: 1500 * time.Millisecond,
		Added:     20 * time.Second,
		Tasks:     []int64{3},
	}
	testRun := runcost.Slowdown{
		Gate:      runCostGate,
		Argv:      []string{"just", "lint", "--fast"},
		Machine:   candidatePassedMachine,
		Package:   "p",
		Test:      "TestSlow",
		Candidate: runcost.Sample{Duration: 18 * time.Second},
		Mean:      10 * time.Second,
		Deviation: 1500 * time.Millisecond,
		Added:     8 * time.Second,
		Tasks:     []int64{3},
	}
	slowdowns := []runcost.Slowdown{gateRun, testRun}
	headers := []string{costBlock(1, 2, gateRun)[0], costBlock(2, 2, testRun)[0]}
	mustNots := costReviewer(slowdowns).MustNot
	wantHeaders := []string{
		"Slowdown 1 of 2: the gate lint (`make lint` on vermissian)",
		"Slowdown 2 of 2: the test TestSlow in p, run by gate lint (`just lint --fast` on orrery-gate-2)",
	}
	wantMustNots := []string{
		"The 20.0 s that lint (`make lint` on vermissian) adds over its history are not justified.",
		"The 8.0 s that TestSlow in p, run by lint (`just lint --fast` on orrery-gate-2), " +
			"adds over its history are not justified.",
	}
	for i, want := range wantHeaders {
		t.Logf("block %d header: %s", i+1, headers[i])
		if headers[i] != want {
			t.Errorf("block %d header = %q, want %q", i+1, headers[i], want)
		}
	}
	for i, want := range wantMustNots {
		t.Logf("must_not %d: %s", i+1, mustNots[i])
		if mustNots[i] != want {
			t.Errorf("must_not %d = %q, want %q", i+1, mustNots[i], want)
		}
	}
}
