package build

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

const confirmedFinding = `{"results":[{"evidence":"the claim holds","result":"confirmed"}]}`

// directCorrectionStarted fails the test unless the only step started since before is the engineer's second try of task
// 1, with no decision made.
func directCorrectionStarted(f *passFixture, before int) {
	f.t.Helper()
	build, starts := f.task().Build, f.steps.starts[before:]
	if len(starts) != 1 || starts[0].Role != roleImplementer || build.Stage != StageImplement || build.Attempt != 2 ||
		build.Step != starts[0].ID || build.Decisions != 0 {
		f.t.Fatalf("started %d steps, the last as %s, on build %+v, want the engineer's second try alone",
			len(starts), f.lastStart().Role, build)
	}
}

// failCapture commits content, hands it off and fails the capture that follows, up to the pass that ends the try.
func failCapture(f *passFixture, content string, end store.NodeCheckEnd) {
	f.t.Helper()
	guardCommitFiles(f.t, ImplementWorktree(f.stateDir, passEpic, f.task()), map[string]string{"thing.go": content})
	unchangedHandoff(f, true)
	f.finishCheck(f.lastCheck().ID, end)
	f.pass()
}

func failedLedger() store.NodeCheckEnd {
	return store.NodeCheckEnd{Exit: 1, Stdout: testOutput("TestLedgerBalances", "0.03")}
}

// A capture that failed names what to fix, so its engineer gets it back with no model in between. The same failure
// on changed work shows the correction did not converge, which is the orchestrator's to judge.
func TestDirectCorrectionReturnsAFailedCaptureOnce(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	before := len(f.steps.starts)
	failCapture(f, "package thing\n", failedLedger())
	f.pass()
	directCorrectionStarted(f, before)
	if prompt := f.lastStart().Prompt; !strings.Contains(prompt, "TestLedgerBalances") {
		t.Errorf("brief lost the failed capture:\n%s", prompt)
	}

	before = len(f.steps.starts)
	failCapture(f, "package thing\n\nconst Held = true\n", failedLedger())
	f.pass()
	repeatTurnStarted(f, before)
}

// A correction carries the kept work as any next try does. When git refuses the move, the spec names the ref it is on.
func TestDirectCorrectionNamesWorkItCouldNotMove(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	identify(t, f.repo)
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	ladderCarryCandidate(f, commitOff(t, f.repo, f.base, "thing.go", "package thing // theirs\n"))
	before := len(f.steps.starts)
	failCapture(f, "package thing // mine\n", failedLedger())
	directCorrectionStarted(f, before)
	task := f.task()
	if task.Build.Base != f.base || len(task.Versions) != 1 {
		t.Fatalf(
			"base %s with versions %+v, want the task's base and one carry version",
			task.Build.Base,
			task.Versions,
		)
	}
	version, ref := task.Versions[0], CarryRef(passEpic, 1, 2)
	if version.Source != store.SourceCarry || version.State != store.VersionApplied || version.Decision != "" ||
		!strings.Contains(task.Deliverable, ref) || !strings.Contains(f.lastStart().Prompt, ref) {
		t.Errorf("version %+v, want an applied carry with no decision that names %s to the engineer", version, ref)
	}
}

// A capture that timed out shows no defect. Whether another sample would help is a judgment.
func TestDirectCorrectionLeavesATimeoutToTheOrchestrator(t *testing.T) {
	t.Parallel()
	f := newImplementerFixture(t)
	f.writeRoles(orchAgent, plannerAgent, recoveryProfile)
	before := len(f.steps.starts)
	failCapture(f, "package thing\n", store.NodeCheckEnd{Exit: 1, TimedOut: true})
	f.pass()
	repeatTurnStarted(f, before)
}

func TestDirectCorrectionReturnsAConfirmedFinding(t *testing.T) {
	t.Parallel()
	f := newVerifyingFixture(t)
	repeatRoles(f)
	f.setStep(passStep(StageVerify, 1, 0), endDone, confirmedFinding)
	before := len(f.steps.starts)
	f.pass()
	f.pass()
	directCorrectionStarted(f, before)
	// No one restates the finding, so the brief carries where it is and what shows it.
	prompt := f.lastStart().Prompt
	for _, want := range []string{"F1 the thing is wrong", "thing.go:3", "line 3", "the claim holds"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("brief lacks %q:\n%s", want, prompt)
		}
	}
}

// The correction is a start like any other: it waits for a pause and for either park. A defect the task failed on
// before, and every failure that names none, starts the orchestrator.
func TestDirectCorrectionKeepsHoldsAndNoProgress(t *testing.T) {
	t.Parallel()
	const key = "earlier decision"
	finding := signatureOf(findingFacts("review"))
	for name, tc := range map[string]struct {
		change func(*View)
		want   ActionKind
	}{
		"new defect":     {func(*View) {}, ActTry},
		"paused":         {func(v *View) { v.Paused = true }, ActNone},
		"change parked":  {func(v *View) { v.Parked = true }, ActNone},
		"task parked":    {func(v *View) { v.TaskParked = true }, ActNone},
		"seen before":    {func(v *View) { v.Task.Rungs[0].Signature = finding }, ActStartStep},
		"unsigned":       {func(v *View) { v.Task.Rungs[1].Signature = "" }, ActStartStep},
		"failed checks":  {func(v *View) { v.Task.Rungs[1].Signature = "checks" }, ActStartStep},
		"open request":   {func(v *View) { v.Task.Rungs[1].Outcome = "" }, ActStartStep},
		"judge underway": {func(v *View) { v.Step = &store.StepRow{} }, ActNone},
	} {
		view := View{Epic: passEpic, ReviewGates: []string{"review"}, Task: store.ChangeTask{
			Seq: 1, Status: taskOpen,
			Rungs: []store.TaskRung{
				{Rung: 1, Outcome: store.RungFailed, Signature: "capture"},
				{Rung: 2, Outcome: store.RungFailed, Signature: finding},
			},
			Build: store.TaskBuild{
				Stage: StageOrchestrate, Attempt: 2, Decisions: 1, Failure: "confirmed: F1",
				Decided: remember("", seen{Name: "T1-request-1", Key: key, Remeasure: true}),
			},
		}}
		tc.change(&view)
		got := Decide(view)
		if got.Kind != tc.want {
			t.Errorf("%s: %s, want %s", name, got.Kind, tc.want)
		}
		if tc.want != ActTry {
			continue
		}
		_, kept := repeatOf(got.Next.Decided, key)
		if got.Next.Attempt != 3 || got.Next.Decisions != 1 || got.Decision != nil || !kept ||
			remeasures(got.Next.Decided) {
			t.Errorf("%s: %+v, want try 3 with its decision history and no sample owed", name, got)
		}
	}
}
