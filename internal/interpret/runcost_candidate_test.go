package interpret

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	candidateFailedMachine = "vermissian"
	candidatePassedMachine = "orrery-gate-2"
)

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
	s := openRunStore(t)
	repo, base, candidate := runCostRepo(t, "[run_cost]\ngate_floor = 5\n")
	run := runCostBatch(t, s, repo, base, candidate)
	check := store.NodeCheck{
		ID: store.NodeWorkID(run.ID, run.Attempt, "done 1"), Epic: runEpic, Path: run.Path,
		Revision: candidate, Argv: runCostArgv(), Gate: runCostGate,
	}
	runCostEnd(t, s, check, store.NodeCheckEnd{Exit: 1, Stdout: "lint: worker unavailable\n"})
	failedRun := candidateRecord(
		t,
		s,
		repo,
		candidateFailedMachine,
		"node check "+check.ID,
		1,
		100,
		400*time.Second,
	)
	triage := store.GateTriage{
		Check: check.ID, Path: run.Path, Step: "triage", Verdict: kinds.TriageEnvironment,
		Evidence: "lint: worker unavailable",
	}
	if err := s.RecordGateTriage(ctx, runEpic, triage, runClock()); err != nil {
		t.Fatal(err)
	}
	check.ID = store.NodeWorkID(run.ID, run.Attempt, "done 1 rerun")
	runCostEnd(t, s, check, store.NodeCheckEnd{Stdout: "lint: clean\n"})
	passedRun := candidateRecord(
		t,
		s,
		repo,
		candidatePassedMachine,
		"node check "+check.ID,
		0,
		101,
		30*time.Second,
	)

	reviewWorkPassIntegration(t, s, run)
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
