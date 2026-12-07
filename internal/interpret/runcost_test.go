package interpret

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
)

// The names the run-cost tests give the test epic's Done gate, its two checks and the machine its runs ran on, and the epic
// the history runs of other epics belong to.
const (
	runCostGate      = "lint"
	runCostDoneID    = "done-lint-check"
	runCostBaseID    = "cost-base-check"
	runCostMachine   = "vermissian"
	runCostOtherEpic = "orrery-1a2b3c4/other-epic"
)

// runCostArgv is the argv of the test epic's Done gate and of its base cost check, which share one command key.
func runCostArgv() []string {
	return []string{"make", "lint"}
}

// runCostRepo makes a scratch repository whose base commit holds project as its project file, unless project is "", and
// whose candidate commit adds a file on top of it. It returns the repository, the base commit and the candidate commit.
func runCostRepo(t *testing.T, project string) (string, string, string) {
	t.Helper()
	repo := t.TempDir()
	nodeGit(t, repo, "init", "-q", "-b", "main")
	nodeWrite(t, repo, "README", "base\n")
	if project != "" {
		nodeWrite(t, repo, ".orrery/project.toml", project)
	}
	nodeGit(t, repo, "add", "-A")
	nodeGit(t, repo, "commit", "-q", "-m", "base")
	base := nodeGit(t, repo, "rev-parse", "HEAD")
	nodeWrite(t, repo, "feature.txt", "candidate\n")
	nodeGit(t, repo, "add", "feature.txt")
	nodeGit(t, repo, "commit", "-q", "-m", "candidate")
	return repo, base, nodeGit(t, repo, "rev-parse", "HEAD")
}

// runCostSetup seeds s with the test epic in repo, with the Done gate lint, its stored base and, when candidate is not "",
// the candidate planted as the integrate write sets it. The epic's integrate run is prepared at the revision its review
// freezes at, and its Done gate check and its base cost check are run and ended there, so the epic has the checks a
// review reads. It has no recorded runs of them.
func runCostSetup(t *testing.T, s *store.Store, path, repo, base, candidate string) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateEpic(ctx, store.EpicRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Measure the run cost", Phase: runPhase,
		Created: runClock(), Changed: runClock(), DoneGates: []string{runCostGate},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	revision := base
	if candidate != "" {
		execStoreFile(t, path, "UPDATE epics SET candidate = ? WHERE id = ?", candidate, runEpic)
		revision = candidate
	}
	integrate := reviewWorkStartRun(t, s, "integrate")
	if err := s.PrepareNode(ctx, runEpic, integrate.Path, integrate.Attempt, revision, ""); err != nil {
		t.Fatalf("PrepareNode: %v", err)
	}
	checks := &fakeChecks{store: s}
	runCostEnd(t, s, checks, store.NodeCheck{
		ID: runCostDoneID, Epic: runEpic, Path: integrate.Path, Revision: revision,
		Argv: runCostArgv(), Gate: runCostGate,
	})
	runCostEnd(t, s, checks, store.NodeCheck{
		ID: runCostBaseID, Epic: runEpic, Path: "cost", Revision: base, Argv: runCostArgv(), Gate: runCostGate,
	})
}

// runCostEnd adds check through checks, the package's fake checks, and ends it with an exit of 0.
func runCostEnd(t *testing.T, s *store.Store, checks *fakeChecks, check store.NodeCheck) {
	t.Helper()
	ctx := context.Background()
	if _, err := checks.Run(ctx, check); err != nil {
		t.Fatalf("Run check %s: %v", check.ID, err)
	}
	if err := s.EndNodeCheck(ctx, check.ID, store.NodeCheckEnd{Stdout: "lint: clean\n"}, runClock()); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", check.ID, err)
	}
}

// runCostPassed returns the tests of a passing run of the test gate: TestSlow for slow and TestSteady for steady, both in
// package p.
func runCostPassed(slow, steady time.Duration) []store.ProcessRunTest {
	return []store.ProcessRunTest{
		{Name: "TestSlow", Package: "p", Duration: slow, Outcome: store.TestPassed},
		{Name: "TestSteady", Package: "p", Duration: steady, Outcome: store.TestPassed},
	}
}

// runCostRecord records a passing run of the test gate in repo under epic, on the test machine, with output and tests, and
// which ended ended seconds after the test clock's base. It returns the run's id.
func runCostRecord(
	t *testing.T, s *store.Store, repo, epic, output string, ended int64, tests []store.ProcessRunTest,
) int64 {
	t.Helper()
	var usec int64
	for _, test := range tests {
		usec += test.Duration.Microseconds()
	}
	end := runClock().Add(time.Duration(ended) * time.Second)
	exit, killed := 0, false
	id, err := s.RecordProcessRun(context.Background(), store.ProcessRun{
		Kind: store.ProcessRunNodeCheck, Repository: repo, Epic: epic, Argv: runCostArgv(), Machine: runCostMachine,
		Started: end.Add(-time.Duration(usec) * time.Microsecond), Ended: end, RunUsec: usec,
		Exit: &exit, Killed: &killed, Output: output,
	})
	if err != nil {
		t.Fatalf("RecordProcessRun of %s: %v", epic, err)
	}
	if err = s.RecordProcessRunTests(context.Background(), id, tests); err != nil {
		t.Fatalf("RecordProcessRunTests of run %d: %v", id, err)
	}
	return id
}

// runCostSeeded holds the ids of the runs runCostSeed records: the candidate's run of its Done gate check, the base run of
// its base cost check, and the history runs of other epics, oldest first.
type runCostSeeded struct {
	candidate, base int64
	history         []int64
}

// runCostSeed records the runs the run-cost tests compare. Ten passing runs of the test gate from another epic hold TestSlow
// at a mean of 10 seconds with a deviation of about 1.5, and TestSteady at 10 seconds. Two slower runs of the test epic
// itself hold TestSlow at 60 seconds. The base cost run of the test epic holds TestSlow at 10 seconds, and the candidate's
// run of its Done gate check holds TestSlow at 30 seconds, and TestSteady at 10 seconds as it was.
func runCostSeed(t *testing.T, s *store.Store, repo string) runCostSeeded {
	t.Helper()
	slow := []time.Duration{8, 12, 9, 11, 10, 8, 12, 9, 11, 10}
	seeded := runCostSeeded{history: make([]int64, 0, len(slow))}
	for i, seconds := range slow {
		id := runCostRecord(t, s, repo, runCostOtherEpic, "", int64(i),
			runCostPassed(seconds*time.Second, 10*time.Second))
		seeded.history = append(seeded.history, id)
	}
	runCostRecord(t, s, repo, runEpic, "", 20, runCostPassed(60*time.Second, 10*time.Second))
	runCostRecord(t, s, repo, runEpic, "", 21, runCostPassed(60*time.Second, 10*time.Second))
	seeded.base = runCostRecord(t, s, repo, runEpic, "node check "+runCostBaseID, 30,
		runCostPassed(10*time.Second, 10*time.Second))
	seeded.candidate = runCostRecord(t, s, repo, runEpic, "node check "+runCostDoneID, 100,
		runCostPassed(30*time.Second, 10*time.Second))
	return seeded
}

// runCostFreeze prepares the review of the test epic through the runner, which stores the epic's slowdowns and freezes its
// review, and fails the test when the prepare does.
func runCostFreeze(t *testing.T, s *store.Store) {
	t.Helper()
	run := reviewWorkStartRun(t, s, reviewNodeKind)
	runner := reviewWorkRunner(s, &fakeSteps{store: s}, &reviewWorkReviewers{}, reviewWorkGetenv(t))
	prepare := Action{Kind: ActWork, Work: kinds.ActPrepare, Path: run.Path, NodeKind: reviewNodeKind, Run: run}
	if err := runner.work(context.Background(), epicOf(t, s), prepare, runClock()); err != nil {
		t.Fatalf("prepare review: %v", err)
	}
}

// runCostReview returns the review of the test epic as the store holds it.
func runCostReview(t *testing.T, s *store.Store) store.Review {
	t.Helper()
	read, err := s.EpicFlow(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	return read.Review
}

// runCostStored returns the slowdowns the review of the test epic stored at its freeze, decoded.
func runCostStored(t *testing.T, s *store.Store) []runcost.Slowdown {
	t.Helper()
	listed, err := runcost.Decode(runCostReview(t, s).Slowdowns)
	if err != nil {
		t.Fatalf("decode stored slowdowns: %v", err)
	}
	return listed
}

// runCostEntry returns the listed entry of the test named name, and whether one is listed.
func runCostEntry(listed []runcost.Slowdown, name string) (runcost.Slowdown, bool) {
	for _, entry := range listed {
		if entry.Test == name {
			return entry, true
		}
	}
	return runcost.Slowdown{}, false
}

// runCostNewestFirst returns ids in reverse, which is the order a history is listed in.
func runCostNewestFirst(ids []int64) []int64 {
	reversed := make([]int64, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		reversed = append(reversed, ids[i])
	}
	return reversed
}

// runCostIDs returns the run of each sample, in order.
func runCostIDs(samples []runcost.Sample) []int64 {
	ids := make([]int64, 0, len(samples))
	for _, sample := range samples {
		ids = append(ids, sample.Run)
	}
	return ids
}

// TestRunCostSlowdownsListedAtReviewFreeze: preparing the review of the test epic stores the slowdowns of its Done gate at
// the candidate. TestSlow is over its history's deviation and the default floor, so it is listed with the history of the
// other epics on the test machine, none of the epic's own runs, and the base cost run beside it. TestSteady is as it was,
// so it is not listed.
func TestRunCostSlowdownsListedAtReviewFreeze(t *testing.T) {
	t.Parallel()
	s, path := openNodeStore(t)
	repo, base, candidate := runCostRepo(t, "")
	runCostSetup(t, s, path, repo, base, candidate)
	seeded := runCostSeed(t, s, repo)

	runCostFreeze(t, s)

	if frozen := runCostReview(t, s).Frozen; frozen != candidate {
		t.Fatalf("review frozen at %s, want the candidate %s", frozen, candidate)
	}
	listed := runCostStored(t, s)
	slow, ok := runCostEntry(listed, "TestSlow")
	if !ok {
		t.Fatalf("stored slowdowns = %+v, want TestSlow listed", listed)
	}
	if _, steady := runCostEntry(listed, "TestSteady"); steady {
		t.Errorf("stored slowdowns = %+v, want TestSteady left out, since it is as it was", listed)
	}
	if slow.Gate != runCostGate || slow.Package != "p" || slow.Candidate.Run != seeded.candidate ||
		slow.Candidate.Duration != 30*time.Second {
		t.Errorf("TestSlow = %+v, want gate %s, package p and the candidate run %d at 30s",
			slow, runCostGate, seeded.candidate)
	}
	if slow.Added != 20*time.Second || slow.New {
		t.Errorf("TestSlow added %v (new %v), want 20s over its history", slow.Added, slow.New)
	}
	if got, want := runCostIDs(slow.History), runCostNewestFirst(seeded.history); !reflect.DeepEqual(got, want) {
		t.Errorf("history of TestSlow = runs %v, want the other epic's runs %v: the epic's own runs are left out",
			got, want)
	}
	if slow.Base == nil || slow.Base.Run != seeded.base || slow.Base.Duration != 10*time.Second {
		t.Errorf("base of TestSlow = %+v, want the base cost run %d at 10s beside it", slow.Base, seeded.base)
	}
}

// TestRunCostSlowdownsFloorsFromTheProjectFileAtBase: a test_floor of 60 seconds in the project file at the base raises the
// test floor over the default of 5 seconds, so TestSlow, 20 seconds over its history, is not listed.
func TestRunCostSlowdownsFloorsFromTheProjectFileAtBase(t *testing.T) {
	t.Parallel()
	s, path := openNodeStore(t)
	repo, base, candidate := runCostRepo(t, "[run_cost]\ntest_floor = 60\n")
	runCostSetup(t, s, path, repo, base, candidate)
	runCostSeed(t, s, repo)

	runCostFreeze(t, s)

	if listed := runCostStored(t, s); len(listed) != 0 {
		t.Errorf("stored slowdowns = %+v, want none: the project file's test_floor of 60s is over the 20s of TestSlow",
			listed)
	}
}

// TestRunCostSlowdownsNoneWithoutRecordedRuns: when no Done gate check of the test epic has a recorded run, preparing its
// review stores no slowdowns and the review still freezes at the stored base. The epic's repository does not exist, so a
// read of its project file would fail the prepare.
func TestRunCostSlowdownsNoneWithoutRecordedRuns(t *testing.T) {
	t.Parallel()
	s, path := openNodeStore(t)
	runCostSetup(t, s, path, runRepo, runBase, "")

	runCostFreeze(t, s)

	review := runCostReview(t, s)
	if review.Frozen != runBase {
		t.Errorf("review frozen at %s, want the stored base %s", review.Frozen, runBase)
	}
	if review.Slowdowns != "" {
		t.Errorf("stored slowdowns = %q, want none without a recorded run", review.Slowdowns)
	}
}
