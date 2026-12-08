package build

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The tests in this file show that a try which repeats an earlier try of its task, the same failure at the same tree,
// hands the task to the planner, and that any other try gets the orchestrator's turn as before. Each failure is driven
// through the pass that reads it: a checks_failed implementer step through its gate, a confirmed finding through its
// verifier, and a green run that was not met through its judge. The epic, task, steps and trees are invented. The
// outputs carry timings, addresses, step ids and a model's wording, which differ on every try, so a repeat is found by
// what the failure is and not by its text.

// repeatCheck is the gate the checks_failed steps of these tests fail.
const repeatCheck = "test"

// repeatEvidence is the fixture's evidence, whose runs read back the logs the test gives them, so a green run's
// signature reads the test names its log holds.
type repeatEvidence struct {
	*passEvidence
	logs map[string]string
}

// Artifact returns the log the test gave run, which is the stdout log a green run's signature reads.
func (e repeatEvidence) Artifact(_ context.Context, run, _ string) ([]byte, string, error) {
	return []byte(e.logs[run]), "", nil
}

// repeatUseLogs makes the fixture's runner read each run's log from the map it returns, keyed by run id.
func repeatUseLogs(f *passFixture) map[string]string {
	logs := map[string]string{}
	f.runner = New(Config{
		Store: f.store, Steps: f.steps, Evidence: repeatEvidence{passEvidence: f.evidence, logs: logs},
		Getenv: f.getenv, StateDir: f.stateDir, Now: passClock,
	})
	return logs
}

// repeatFail ends task 1's implementer step at attempt as checks_failed, with repeatCheck failing with output and the
// model's reason, and runs the passes that read it: the failing pass and one after it. It returns the steps the runner
// had started before the failing pass. The step keeps the workspace its start recorded.
func repeatFail(f *passFixture, attempt int64, output, reason string) int {
	f.t.Helper()
	before := len(f.steps.starts)
	id := passStep(StageImplement, attempt, 0)
	f.steps.rows[id] = store.StepRow{
		ID: id, End: endChecksFailed, Reason: reason, Workspace: f.steps.rows[id].Workspace,
		Checks: []store.StepCheck{{Round: 1, Name: repeatCheck, OK: false, Stdout: output}},
	}
	f.pass()
	f.pass()
	return before
}

// repeatCommit commits a change to task 1's implement worktree, so that its HEAD holds a tree it did not hold before.
func repeatCommit(f *passFixture) {
	f.t.Helper()
	dir := ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1})
	if err := os.WriteFile(filepath.Join(dir, "invented.txt"), []byte("an invented change\n"), 0o600); err != nil {
		f.t.Fatalf("write change: %v", err)
	}
	buildRun(f.t, dir, "add", "invented.txt")
	buildRun(f.t, dir, "commit", "-q", "-m", "invented change")
}

// repeatReset resets task 1's implement worktree to the base, so its HEAD holds the tree the first try ran against.
func repeatReset(f *passFixture) {
	f.t.Helper()
	buildRun(f.t, ImplementWorktree(f.stateDir, passEpic, store.EpicTask{Seq: 1}), "reset", "-q", "--hard", f.base)
}

// repeatTurnOf returns the derived id of task 1's orchestrate step on the build's current try: the turn that decides a
// failed try.
func repeatTurnOf(f *passFixture) string {
	build := f.task().Build
	return StepID(unitScope(passEpic, f.task()), 1, StageOrchestrate, build.Attempt, build.Rerun, build.Decisions, 0)
}

// repeatTurnStarted fails the test unless the failed try has its orchestrator turn: task 1 is open, unheld and at
// orchestrate, its epic is not parked, and the last step started since before is that turn.
func repeatTurnStarted(f *passFixture, before int) {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Stage != StageOrchestrate || task.Build.Held != "" ||
		f.epic().Parked != "" {
		f.t.Errorf("build %+v parked %q, want open at orchestrate, unheld, with the epic unparked",
			task.Build, f.epic().Parked)
	}
	if len(f.steps.starts) <= before || f.lastStart().ID != repeatTurnOf(f) {
		f.t.Errorf("steps started after %d = %d, want the orchestrator turn %s last", before,
			len(f.steps.starts)-before, repeatTurnOf(f))
	}
}

// repeatParkedFor fails the test unless task 1 is open on try attempt, held parked, and holds a task park for the
// planner, and returns the task's park reason.
func repeatParkedFor(f *passFixture, attempt int64) string {
	f.t.Helper()
	task := f.task()
	if task.Status != taskOpen || task.Build.Attempt != attempt || task.Build.Held != HeldParked {
		f.t.Fatalf("build %+v status %q, want try %d open and held parked", task.Build, task.Status, attempt)
	}
	park := task.Park
	if park.Class != store.ParkClassTask || park.Reason == "" {
		f.t.Fatalf("task park %q class %q, want a task park for the planner", park.Reason, park.Class)
	}
	return park.Reason
}

// repeatNoTurn fails the test unless the runner started no step since before.
func repeatNoTurn(f *passFixture, before int) {
	f.t.Helper()
	if len(f.steps.starts) != before {
		f.t.Errorf("the runner started %d steps after the repeat, want none: the task waits for the planner",
			len(f.steps.starts)-before)
	}
}

// repeatCause returns the cause a checks_failed implementer step with reason gives its try, as endText gives it.
func repeatCause(reason string) string {
	return endChecksFailed + ": " + reason
}

// repeatRoles writes the orchestrator and planner the repeat tests' turns and parks name.
func repeatRoles(f *passFixture) {
	f.writeRoles("orchestrator = \"" + orchAgent + "\"\nplanner = \"" + plannerAgent + "\"\n")
}

func TestFailureRepeatHandsOffChecksRepeatParksForPlanner(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	repeatRoles(f)
	repeatTurnStarted(f, repeatFail(f, 1, testOutput("TestInvoiceTotals", "0.03"), "the model wanted more"))
	tree := f.task().Rungs[0].Tree
	if tree == "" {
		t.Fatal("try 1 recorded no tree, want the tree of its worktree")
	}
	ladderNextTry(f, writerImplementer)
	before := repeatFail(f, 2, testOutput("TestInvoiceTotals", "7.41"), "the model wrote something else")
	parked := repeatParkedFor(f, 2)
	repeatNoTurn(f, before)
	named := "try 1 (step " + passStep(StageImplement, 1, 0) + ": " + repeatCause("the model wanted more") + ")"
	if want := named + " at the same tree " + tree; !strings.Contains(parked, want) {
		t.Errorf("park reason %q, want it to name %q", parked, want)
	}
	if !strings.Contains(parked, "the failure repeats") || !strings.Contains(parked, "so the planner decides") {
		t.Errorf("park reason %q, want it to say the failure repeats the earlier try for the planner", parked)
	}
}

func TestFailureRepeatHandsOffSameFailureAtAnotherTreeGoesToOrchestrator(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	repeatRoles(f)
	repeatTurnStarted(f, repeatFail(f, 1, testOutput("TestInvoiceTotals", "0.03"), "the model wanted more"))
	ladderNextTry(f, writerImplementer)
	repeatCommit(f)
	before := repeatFail(f, 2, testOutput("TestInvoiceTotals", "7.41"), "the model wrote something else")
	rungs := f.task().Rungs
	if len(rungs) != 2 || rungs[0].Signature == "" || rungs[0].Signature != rungs[1].Signature {
		t.Fatalf("rungs = %+v, want two failed tries with one signature", rungs)
	}
	if rungs[0].Tree == rungs[1].Tree {
		t.Fatalf("rungs = %+v, want the tries at two trees", rungs)
	}
	repeatTurnStarted(f, before)
	if got := f.task().Park; got.Class == store.ParkClassTask {
		t.Errorf("task park %q class %q, want no task park for a failure at another tree", got.Reason, got.Class)
	}
}

// TestFailureRepeatHandsOffABASettlesOnTheSecondA: an A that fails at a tree, then a B at another tree, then the A
// again at the first tree hands the task to the planner on that second A, naming the first A and not the B.
func TestFailureRepeatHandsOffABASettlesOnTheSecondA(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	repeatRoles(f)
	repeatTurnStarted(f, repeatFail(f, 1, testOutput("TestInvoiceTotals", "0.03"), "the model wanted more"))
	ladderNextTry(f, writerImplementer)
	repeatCommit(f)
	repeatTurnStarted(f, repeatFail(f, 2, testOutput("TestInvoiceRounding", "0.04"), "another wording"))
	ladderNextTry(f, writerImplementer)
	repeatReset(f)
	before := repeatFail(f, 3, testOutput("TestInvoiceTotals", "9.12"), "a third wording")
	parked := repeatParkedFor(f, 3)
	repeatNoTurn(f, before)
	rungs := f.task().Rungs
	if len(rungs) != 3 || rungs[1].Tree == rungs[0].Tree || rungs[2].Tree != rungs[0].Tree {
		t.Fatalf("rungs = %+v, want the A at one tree, the B at another, and the second A at the first's", rungs)
	}
	first := "try 1 (step " + passStep(StageImplement, 1, 0) + ": " + repeatCause("the model wanted more") + ")"
	if !strings.Contains(parked, first) {
		t.Errorf("park reason %q, want it to name the first A, %q", parked, first)
	}
	if strings.Contains(parked, "try 2 (") {
		t.Errorf("park reason %q names try 2, which is a B and no repeat of the A", parked)
	}
}

func TestFailureRepeatHandsOffGreenNotMetRepeatParks(t *testing.T) {
	t.Parallel()
	f := newPassFixture(t)
	logs := repeatUseLogs(f)
	repeatRoles(f)
	f.setGreen(1, evidence.VerdictFails)
	logs[f.runID(StageGreen, 1, 0)] = testOutput("TestLedgerBalances", "0.03")
	before := len(f.steps.starts)
	f.pass()
	f.pass()
	repeatTurnStarted(f, before)
	ladderNextTry(f, writerImplementer)
	f.setGreen(2, evidence.VerdictFails)
	logs[f.runID(StageGreen, 2, 0)] = testOutput("TestLedgerBalances", "7.41")
	before = len(f.steps.starts)
	f.pass()
	f.pass()
	parked := repeatParkedFor(f, 2)
	repeatNoTurn(f, before)
	const cause = "green not met: exit 0, verdict fails: the judge read the log"
	if want := "try 1 (" + cause + ") at the same tree " + f.base; !strings.Contains(parked, want) {
		t.Errorf("park reason %q, want it to name %q", parked, want)
	}
}

func TestFailureRepeatHandsOffConfirmedFindingRepeatParks(t *testing.T) {
	t.Parallel()
	f := newVerifyingFixture(t)
	repeatRoles(f)
	confirmed := `{"results":[{"evidence":"the claim holds","result":"confirmed"}]}`
	f.setStep(passStep(StageVerify, 1, 0), endDone, confirmed)
	before := len(f.steps.starts)
	f.pass()
	f.pass()
	repeatTurnStarted(f, before)
	ladderNextTry(f, writerImplementer)
	repeatFindingAgain(f, 2, confirmed)
	before = len(f.steps.starts)
	f.pass()
	f.pass()
	parked := repeatParkedFor(f, 2)
	repeatNoTurn(f, before)
	const cause = "confirmed: F1 the thing is wrong"
	if want := "try 1 (" + cause + ") at the same tree " + f.base; !strings.Contains(parked, want) {
		t.Errorf("park reason %q, want it to name %q", parked, want)
	}
}

// repeatFindingAgain stores a review at attempt of task 1 with the same finding as the review of attempt 1, and its
// verifier's step as the confirmed result of the finding, so the build's next finding is confirmed at that revision.
func repeatFindingAgain(f *passFixture, attempt int64, result string) {
	f.t.Helper()
	to := store.TaskBuild{
		Stage: StageVerify, Base: f.base, Attempt: attempt, Revision: f.base, GreenRun: f.runID(StageGreen, 1, 0),
	}
	review := store.TaskReview{
		Attempt: attempt, Position: 0, Gate: "review", Step: passStep(StageReview, attempt, 0), Verdict: verdictFails,
		Findings: []store.TaskFinding{{
			Position: 0, ID: "F1", Claim: "the thing is wrong", Citation: "R1", Location: "thing.go:3",
			Evidence: "line 3", VerifyBy: "run it",
		}},
	}
	if err := f.store.AddTaskReview(f.ctx, passEpic, 1, f.task().Build, to, review); err != nil {
		f.t.Fatalf("AddTaskReview: %v", err)
	}
	f.setStep(passStep(StageVerify, attempt, 0), endDone, result)
}
