package interpret

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/runcost"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// runCostLoopFlow is the workflow the run-cost loop tests pin: the plan that builds and integrates the epic's first task,
// then the review, the correction loop of at most two rounds, each a fix plan then closure, then conclude and release.
// Release is stubbed (runCostLoopWorld), so the test sees the release run begin and nothing more.
const runCostLoopFlow = `name: run-cost-loop
nodes:
  - id: plan
    kind: plan
    body:
      - id: build
        kind: build
      - id: integrate
        kind: integrate
  - id: review
    kind: review
  - id: correct
    loop:
      max: 2
      until: closure.passed
      spent: continue
    body:
      - id: fix
        kind: plan
        body:
          - id: rebuild
            kind: build
          - id: reintegrate
            kind: integrate
      - id: closure
        kind: closure
  - id: conclude
    kind: conclude
  - id: release
    kind: release
`

// runCostLoopArgv is the argv of the loop's gate. It is a path, as a gate's argv must be, so it differs from runCostArgv.
func runCostLoopArgv() []string {
	return []string{"./bin/lint"}
}

// The names the run-cost loop tests give the epic's gate and its two tasks: the first task adds a file to package p, and the
// task that cuts the cost of TestSlow adds another. The candidate's Done gate records TestSlow at runCostFirstSeconds, and
// the rebuilt candidate's at runCostRebuiltSeconds, which is still listed.
const (
	runCostLoopFirstTitle   = "add the p feature"
	runCostLoopFirstFile    = "p/feature.txt"
	runCostLoopCutTitle     = "cut the p cost"
	runCostLoopCutFile      = "p/cheaper.txt"
	runCostFirstSeconds     = 30
	runCostRebuiltSeconds   = 18
	runCostLoopFindingClaim = "TestSlow adds 20.0 s over its history"
	runCostLoopHoldReason   = "the rewritten test is the one the contract asks for, and no cheaper way gets it"
	runCostLoopOffer        = "; a cost ruling: plan a task that cuts the added time, or plan none and the epic releases " +
		"with this ruling recorded"
)

// runCostLoopHoldReturn is the return a cost reviewer keeps when its one must_not holds with a reason.
const runCostLoopHoldReturn = `{"status":"done","results":[{"id":"run-cost-1","evidence":"the gate's time",` +
	`"result":"holds","reason":"` + runCostLoopHoldReason + `"}]}`

// runCostLoopFindingReturn is the return a cost reviewer keeps when its must_not fails with one finding.
const runCostLoopFindingReturn = `{"status":"done","findings":[{"id":"f1","claim":"` + runCostLoopFindingClaim +
	`","citation":"p/slow_test.go:12","location":"p","evidence":"the candidate run took 30.0 s","verify_by":"make lint"}]}`

// runCostLoopPolicy plans the turn that claims the causes given: its tasks are committed on the world's base, and the plan
// it returns completes the turn.
type runCostLoopPolicy func(w *runCostLoopWorld, causes []string) store.PlannerTurnResult

// runCostLoopWorld is the world of one run-cost loop case: the repository, its base and the epic's branch, the epic stored on
// them, the runner and the fakes it reports through, and the commit of each task the planner has planned, in seq order.
type runCostLoopWorld struct {
	t         *testing.T
	s         *store.Store
	repo      string
	base      string
	runner    *Runner
	steps     *runCostLoopSteps
	checks    *fakeChecks
	reviewers *reviewLoopReviewers
	commits   []string
	accepted  int
}

// runCostLoopSteps stands in for the step service: a verification step ends at once as asBeforeReturn has it, as it does
// in the integrate tests, and every other step is the review loop's.
type runCostLoopSteps struct {
	verify *fakeSteps
	loop   *reviewLoopSteps
}

// Start starts a verification step with the verification fake and any other step with the review loop's.
func (f *runCostLoopSteps) Start(ctx context.Context, start enginehost.StepStart) (string, error) {
	if start.Schema == VerifySchema {
		return f.verify.Start(ctx, start)
	}
	return f.loop.Start(ctx, start)
}

// newRunCostLoopWorld stores the test epic on a repository whose project file sets the gate floor to 5 seconds, with its
// gate lint run as the history was recorded, its history of ten passing runs, and its branch at the base. The epic is
// pinned to runCostLoopFlow.
func newRunCostLoopWorld(t *testing.T) *runCostLoopWorld {
	t.Helper()
	ctx := context.Background()
	s, _ := openNodeStore(t)
	repo, base, _ := runCostRepo(t, "[run_cost]\ngate_floor = 5\n")
	nodeGit(t, repo, "update-ref", integrateBranch, base)
	for i, seconds := range runCostHistorySeconds() {
		runCostLoopRecord(t, s, repo, runCostOtherEpic, "", int64(i), runCostPassed(time.Duration(seconds)*time.Second))
	}
	read := func(string) ([]byte, bool, error) { return []byte(runCostLoopFlow), true, nil }
	pinned, err := workflow.Load("run-cost-loop", read)
	if err != nil {
		t.Fatalf("Load run-cost-loop: %v", err)
	}
	if err = s.CreateEpic(ctx, store.ChangeRow{
		ID: runEpic, Repository: repo, Base: base, Title: "Cut the run cost", Phase: runPhase,
		Created: runClock(), Changed: runClock(),
		Gates:     []store.EpicGate{{Name: runCostGate, Argv: runCostLoopArgv(), Limit: 60}},
		DoneGates: []string{runCostGate},
		Workflow: store.EpicWorkflow{
			Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
		},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	w := &runCostLoopWorld{
		t: t, s: s, repo: repo, base: base,
		steps: &runCostLoopSteps{
			verify: &fakeSteps{store: s, verified: asBeforeReturn},
			loop:   &reviewLoopSteps{store: s},
		},
		checks:    &fakeChecks{store: s},
		reviewers: &reviewLoopReviewers{reviewWorkReviewers: &reviewWorkReviewers{}},
	}
	w.runner = New(Config{
		Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: w.checks,
		Evidence: &fakeEvidence{store: s}, Steps: w.steps, Reviewers: w.reviewers, Ending: s,
		Getenv: reviewWorkGetenv(t), Now: runClock,
	})
	w.runner.kinds[kindRelease] = runnerEnds(kinds.Action{Kind: kinds.ActNone})
	w.steps.verify.wake = w.runner.Wake
	return w
}

// planTasks commits each task of tasks on the base, and returns the plan that names them, which completes the turn.
func (w *runCostLoopWorld) planTasks(tasks ...store.EpicTaskInput) store.PlannerTurnResult {
	for _, task := range tasks {
		w.commits = append(w.commits, runCostCommit(w.t, w.repo, w.base, task.Files[0], task.Title+"\n"))
	}
	return store.PlannerTurnResult{Decisions: []string{}, Tasks: tasks, Outline: "the run cost", Outcome: "complete"}
}

// runCostTask returns a planner's task titled title, on file, which claims no Requirement of the epic.
func runCostTask(title, file string) store.EpicTaskInput {
	return store.EpicTaskInput{
		Title: title, Deliverable: title, Files: []string{file}, Requirements: []string{}, Contributes: []string{},
		Gate: runCostGate,
	}
}

// runCostNoTask returns the plan of a turn that plans no task and completes.
func runCostNoTask() store.PlannerTurnResult {
	return store.PlannerTurnResult{Decisions: []string{}, Outline: "no task", Outcome: "complete"}
}

// runCostPlanFirst plans the first task when the epic is created, and no task on any later turn.
func runCostPlanFirst(w *runCostLoopWorld, causes []string) store.PlannerTurnResult {
	if slices.Contains(causes, reviewLoopCreatedCause) {
		return w.planTasks(runCostTask(runCostLoopFirstTitle, runCostLoopFirstFile))
	}
	return runCostNoTask()
}

// runCostPlanCut plans the first task, then on the first correction round's ledger trigger a task that cuts the cost, and
// on any later turn no task.
func runCostPlanCut(w *runCostLoopWorld, causes []string) store.PlannerTurnResult {
	if slices.ContainsFunc(causes, func(cause string) bool { return strings.HasPrefix(cause, "ledger round 1:") }) {
		return w.planTasks(runCostTask(runCostLoopCutTitle, runCostLoopCutFile))
	}
	return runCostPlanFirst(w, causes)
}

// runCostLoopRecord records a passing run of the loop's gate in repo under epic, with output and tests, which ended the
// given seconds after the test clock's base. It is runCostRecord with the argv of the loop's gate, and it returns the
// run's id.
func runCostLoopRecord(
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
		Kind: store.ProcessRunNodeCheck, Repository: repo, Epic: epic, Argv: runCostLoopArgv(), Machine: runCostMachine,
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

// runCostCommit writes text to file on top of parent in repo and returns the commit. The checkout is left on main.
func runCostCommit(t *testing.T, repo, parent, file, text string) string {
	t.Helper()
	nodeGit(t, repo, "checkout", "-q", "--detach", parent)
	nodeWrite(t, repo, file, text)
	nodeGit(t, repo, "add", file)
	nodeGit(t, repo, "commit", "-q", "-m", "work on "+file)
	head := nodeGit(t, repo, "rev-parse", "HEAD")
	nodeGit(t, repo, "checkout", "-q", "main")
	return head
}

// runCostLoopSeconds returns the seconds TestSlow runs in the n-th candidate the loop's gate checks: the first candidate's
// run, then the rebuilt candidate's, and each later one's the rebuilt's.
func runCostLoopSeconds(n int) time.Duration {
	if n == 0 {
		return runCostFirstSeconds * time.Second
	}
	return runCostRebuiltSeconds * time.Second
}

// endChecks records the run of each Done gate check started since the last call, with its duration, and ends it passed.
// A check is recorded once, however many times the runner started it.
func (w *runCostLoopWorld) endChecks() {
	ctx := context.Background()
	var seen []string
	for _, started := range w.checks.calls {
		if slices.Contains(seen, started.ID) {
			continue
		}
		n := len(seen)
		seen = append(seen, started.ID)
		check, err := w.s.NodeCheck(ctx, started.ID)
		if err != nil {
			w.t.Fatalf("NodeCheck %s: %v", started.ID, err)
		}
		if check.State == store.NodeEnded {
			continue
		}
		runCostLoopRecord(w.t, w.s, w.repo, runEpic, "node check "+started.ID, int64(100+n),
			runCostPassed(runCostLoopSeconds(n)))
		nodeEndCheck(w.t, w.s, started.ID, 0, "")
	}
}

// acceptTasks stores each planned task's build as built at its commit and accepts it, once.
func (w *runCostLoopWorld) acceptTasks() {
	ctx := context.Background()
	for w.accepted < len(w.commits) {
		seq := int64(w.accepted + 1)
		built := store.TaskBuild{Stage: "green", Base: w.base, Revision: w.commits[w.accepted]}
		if err := w.s.SetTaskBuild(ctx, runEpic, seq, store.TaskBuild{}, built); err != nil {
			w.t.Fatalf("SetTaskBuild %d: %v", seq, err)
		}
		if err := w.s.AcceptTask(ctx, runEpic, seq, built, "reviewed"); err != nil {
			w.t.Fatalf("AcceptTask %d: %v", seq, err)
		}
		w.accepted++
	}
}

// claimTurn claims the planner turn the epic waits on, if it waits on one, and completes it with the plan policy gives its
// causes.
func (w *runCostLoopWorld) claimTurn(policy runCostLoopPolicy) {
	ctx := context.Background()
	turn, err := w.s.ClaimTurn(ctx, runEpic, runClock())
	if errors.Is(err, store.ErrNotClaimable) {
		return
	}
	if err != nil {
		w.t.Fatalf("ClaimTurn: %v", err)
	}
	triggers, err := w.s.TurnTriggers(ctx, runEpic, turn.Seq)
	if err != nil {
		w.t.Fatalf("TurnTriggers of turn %d: %v", turn.Seq, err)
	}
	causes := make([]string, 0, len(triggers))
	for _, trigger := range triggers {
		causes = append(causes, trigger.Cause)
	}
	if err = w.s.CompleteTurn(ctx, runEpic, turn.Seq, policy(w, causes), runClock()); err != nil {
		w.t.Fatalf("CompleteTurn of turn %d: %v", turn.Seq, err)
	}
}

// drive passes the runner over the test epic, answers the review steps of script, records and ends each Done gate check,
// accepts the tasks planned, and completes the planner turn the epic waits on with policy, until a pass changes nothing.
func (w *runCostLoopWorld) drive(script []reviewLoopEnd, policy runCostLoopPolicy) {
	w.t.Helper()
	before := reviewLoopFlowOf(w.t, w.s)
	for range reviewLoopPasses {
		w.runner.passSettled(context.Background())
		reviewLoopAnswer(w.t, w.s, script)
		w.endChecks()
		w.acceptTasks()
		w.claimTurn(policy)
		after := reviewLoopFlowOf(w.t, w.s)
		if reflect.DeepEqual(after, before) {
			return
		}
		before = after
	}
	w.t.Fatalf("the flow still changes after %d passes", reviewLoopPasses)
}

// review returns the review of the test epic as the store holds it.
func (w *runCostLoopWorld) review() store.Review {
	w.t.Helper()
	review, err := w.s.EpicReview(context.Background(), runEpic)
	if err != nil {
		w.t.Fatalf("EpicReview: %v", err)
	}
	return review
}

// stepOf returns the step of the node run at path with part, as the store holds it.
func (w *runCostLoopWorld) stepOf(path, part string) store.StepRow {
	w.t.Helper()
	id := workID(w.t, w.s, path, part)
	steps := reviewLoopFlowOf(w.t, w.s).Steps
	i := slices.IndexFunc(steps, func(step store.StepRow) bool { return step.ID == id })
	if i < 0 {
		w.t.Fatalf("no step %s", id)
	}
	return steps[i]
}

// prompt returns the prompt the step of the node run at path with part was started with.
func (w *runCostLoopWorld) prompt(path, part string) string {
	w.t.Helper()
	id := workID(w.t, w.s, path, part)
	i := slices.IndexFunc(w.steps.loop.calls, func(start enginehost.StepStart) bool { return start.ID == id })
	if i < 0 {
		w.t.Fatalf("no step %s was started", id)
	}
	return w.steps.loop.calls[i].Prompt
}

// runCostLoopHoldsScript returns the answers of a loop whose security and tests reviewers hold, and whose cost reviewer holds
// its must_not with a reason.
func runCostLoopHoldsScript() []reviewLoopEnd {
	return []reviewLoopEnd{
		{path: reviewLoopReview, part: "reviewer 1", end: "done", status: "done"},
		{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
		{path: reviewLoopReview, part: "reviewer 3", end: "done", status: "done", result: runCostLoopHoldReturn},
	}
}

// runCostLoopFindingScript returns the answers of a loop whose security and tests reviewers hold, whose cost reviewer's
// must_not fails with one finding, and whose closure verifier of that finding answers in each round with the results given.
func runCostLoopFindingScript(closures ...string) []reviewLoopEnd {
	script := make([]reviewLoopEnd, 0, len(closures)+3)
	script = append(script,
		reviewLoopEnd{path: reviewLoopReview, part: "reviewer 1", end: "done", status: "done"},
		reviewLoopEnd{path: reviewLoopReview, part: "reviewer 2", end: "done", status: "done"},
		reviewLoopEnd{
			path: reviewLoopReview, part: "reviewer 3", end: "gate_failed", status: "done",
			result: runCostLoopFindingReturn,
		},
	)
	for round, result := range closures {
		script = append(script, reviewLoopEnd{
			path: fmt.Sprintf("correct@%d/closure", round+1), part: "close run_cost-1", end: "done", status: "done",
			result: fmt.Sprintf(reviewLoopCloseFormat, result),
		})
	}
	return script
}

// runCostLoopRuling is the ledger finding of the cost reviewer's failed must_not: run_cost-1, confirmed and unverified,
// with the given closures.
func runCostLoopRuling(closures ...store.Closure) store.LedgerFinding {
	return store.LedgerFinding{
		ID: "run_cost-1", Position: 1, Reviewer: runcost.ReviewerName, Finding: "f1",
		Claim: runCostLoopFindingClaim, Citation: "p/slow_test.go:12", Location: "p",
		Evidence: "the candidate run took 30.0 s", VerifyBy: "make lint", Result: "confirmed", Unverified: true,
		Reason: "unverified: reviewer run_cost has verify off", Closures: closures,
	}
}

// closure returns the closure of run_cost-1 in round, which left it with result: the closure step of that round's closure
// run names it.
func (w *runCostLoopWorld) closure(round int64, result string) store.Closure {
	w.t.Helper()
	path := fmt.Sprintf("correct@%d/closure", round)
	return store.Closure{
		Finding: "run_cost-1", Round: round, Step: workID(w.t, w.s, path, "close run_cost-1"), Result: result,
		Reason: "checked",
	}
}

// TestRunCostReviewerJustifiedRulingRecorded: a run_cost return that holds its must_not with a reason ends the review with
// run_cost holds, and that reason is in the stored step result. The epic has no finding, so it ends clean.
func TestRunCostReviewerJustifiedRulingRecorded(t *testing.T) {
	t.Parallel()
	w := newRunCostLoopWorld(t)
	w.drive(runCostLoopHoldsScript(), runCostPlanFirst)

	review := w.review()
	want := []store.ReviewVerdict{
		{Position: 1, Reviewer: "security", Step: workID(t, w.s, reviewLoopReview, "reviewer 1"), Verdict: "holds"},
		{Position: 2, Reviewer: "tests", Step: workID(t, w.s, reviewLoopReview, "reviewer 2"), Verdict: "holds"},
		{
			Position: 3,
			Reviewer: runcost.ReviewerName,
			Step:     workID(t, w.s, reviewLoopReview, "reviewer 3"),
			Verdict:  "holds",
		},
	}
	if !reflect.DeepEqual(review.Verdicts, want) {
		t.Errorf("verdicts = %+v, want %+v", review.Verdicts, want)
	}
	if len(review.Ledger) != 0 {
		t.Errorf("ledger = %+v, want none: a justified ruling is no finding", review.Ledger)
	}
	if reason := w.stepOf(reviewLoopReview, "reviewer 3").Result; !strings.Contains(reason, runCostLoopHoldReason) {
		t.Errorf("stored result of the cost reviewer = %q, want the reason %q in it", reason, runCostLoopHoldReason)
	}
}

// TestRunCostReviewerNotJustifiedBecomesAFinding: a failed must_not with a finding becomes ledger finding run_cost-1,
// confirmed and unverified. The ledger trigger lists it, and the planner plans a task that cuts the cost. The rebuilt
// candidate's Done gate records TestSlow faster, still listed, and the closure verifier's prompt holds that candidate's
// recorded durations.
func TestRunCostReviewerNotJustifiedBecomesAFinding(t *testing.T) {
	t.Parallel()
	w := newRunCostLoopWorld(t)
	w.drive(runCostLoopFindingScript("open", "open"), runCostPlanCut)

	review := w.review()
	if len(review.Ledger) != 1 {
		t.Fatalf("ledger = %+v, want the one finding run_cost-1", review.Ledger)
	}
	want := runCostLoopRuling(w.closure(1, "open"), w.closure(2, "open"))
	if got := review.Ledger[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("ledger finding = %+v, want %+v", got, want)
	}
	ledgerCause := "ledger round 1: open findings to correct\nrun_cost-1 (run_cost): claim: " + runCostLoopFindingClaim +
		"; citation: p/slow_test.go:12; location: p; evidence: the candidate run took 30.0 s; reason: " +
		"unverified: reviewer run_cost has verify off" + runCostLoopOffer
	if !slices.Contains(triggerCausesOf(t, w.s, runEpic), ledgerCause) {
		t.Errorf(
			"the planner's triggers do not list run_cost-1 in its ledger round 1: %q",
			triggerCausesOf(t, w.s, runEpic),
		)
	}
	if tasks := epicOf(t, w.s).Tasks; len(tasks) != 2 || !slices.Contains(tasks[1].Files, runCostLoopCutFile) {
		t.Fatalf("tasks = %+v, want the cut task T2 on %s", tasks, runCostLoopCutFile)
	}
	if len(review.Rounds) != 2 {
		t.Fatalf("rounds = %+v, want two correction rounds", review.Rounds)
	}
	rebuilt := review.Rounds[0].Revision
	if rebuilt == review.Frozen || review.Rounds[1].Revision != rebuilt {
		t.Fatalf("closure revisions %q and %q, want the rebuilt candidate, not the frozen %q",
			review.Rounds[0].Revision, review.Rounds[1].Revision, review.Frozen)
	}
	for _, path := range []string{"correct@1/closure", "correct@2/closure"} {
		prompt := w.prompt(path, "close run_cost-1")
		for _, line := range []string{
			"Recorded durations at " + rebuilt + ":",
			fmt.Sprintf("- test TestSlow in p, run by gate lint: candidate %d.0 s, history mean 10.0 s, "+
				"deviation 1.5 s, seconds added 8.0 s", runCostRebuiltSeconds),
		} {
			if !strings.Contains(prompt, line) {
				t.Errorf("closure prompt of %s lacks %q:\n%s", path, line, prompt)
			}
		}
		if strings.Contains(prompt, fmt.Sprintf("candidate %d.0 s", runCostFirstSeconds)) {
			t.Errorf("closure prompt of %s holds the first candidate's durations:\n%s", path, prompt)
		}
	}
}

// TestRunCostReviewerNoTaskReleasesWithTheRuling: the planner plans no task for the cost ruling, so the correction rounds
// close it open and nothing cuts the cost. The ruling gives no gap, the epic concludes clean with the ruling in its output,
// and the release begins.
func TestRunCostReviewerNoTaskReleasesWithTheRuling(t *testing.T) {
	t.Parallel()
	w := newRunCostLoopWorld(t)
	w.drive(runCostLoopFindingScript("open", "open"), runCostPlanFirst)

	review := w.review()
	if len(review.Ledger) != 1 || review.Ledger[0].ID != "run_cost-1" {
		t.Fatalf("ledger = %+v, want the one finding run_cost-1", review.Ledger)
	}
	if len(epicOf(t, w.s).Tasks) != 1 {
		t.Fatalf("tasks = %+v, want the first task only: no task cuts the cost", epicOf(t, w.s).Tasks)
	}
	if len(review.Rounds) != 2 || review.Rounds[1].Outcome != "failed" {
		t.Fatalf("rounds = %+v, want two failed correction rounds", review.Rounds)
	}
	stored := epicOf(t, w.s).StoredBase
	want := strings.Join([]string{
		"epic " + runEpic + " ended clean at " + stored,
		"Cost rulings released open:",
		"- run_cost-1: " + runCostLoopFindingClaim,
	}, "\n")
	if output := runAt(t, w.s, "conclude").Output; output != want {
		t.Errorf("conclude output = %q, want %q", output, want)
	}
	if run := runAt(t, w.s, kindRelease); run.State != store.NodeRunning {
		t.Errorf("release run = %+v, want it begun once the epic concluded clean", run)
	}
}
