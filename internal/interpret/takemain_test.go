package interpret

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// takePath is the path of the run of the test epic's first request to take main.
const takePath = "M1/take_main"

// takeWorld is an integrate world whose repository has an origin, the bare repository at origin, which holds main as
// the epic branched from it.
type takeWorld struct {
	*integrateWorld
	origin string
}

// newTakeWorld returns a takeWorld with the test epic stored at its base, its branch at base and no task.
func newTakeWorld(t *testing.T) takeWorld {
	t.Helper()
	var origin string
	w := newIntegrateWorld(t, madeBy(func(t *testing.T) (string, string) {
		t.Helper()
		repo, base := nodeRepo(t)
		origin = mergeRemote(t, repo)
		return repo, base
	}))
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	return takeWorld{integrateWorld: w, origin: origin}
}

// integrated runs the first batch to its advance and returns the stored base it leaves, which holds task 1's
// internal/a/x.go and task 2's b.go.
func (w takeWorld) integrated() string {
	w.t.Helper()
	candidate := w.toGatePassed()
	w.pass()
	if epic := epicOf(w.t, w.s); epic.StoredBase != candidate {
		w.t.Fatalf("stored base = %q after the first batch, want its candidate %s", epic.StoredBase, candidate)
	}
	return candidate
}

// ask asks the test epic to take main, as its owner.
func (w takeWorld) ask() {
	w.t.Helper()
	err := w.s.TakeMain(w.t.Context(), runEpic, "main holds the new gate script", store.Maker{By: store.MakerOwner},
		runClock())
	if err != nil {
		w.t.Fatalf("TakeMain: %v", err)
	}
}

// took returns the run of the first request, which must have started.
func (w takeWorld) took() store.NodeRun {
	w.t.Helper()
	return runAt(w.t, w.s, takePath)
}

// started reports whether the run of the first request has started.
func (w takeWorld) started() bool {
	w.t.Helper()
	return slices.ContainsFunc(runsOf(w.t, w.s), func(run store.NodeRun) bool { return run.Path == takePath })
}

// checked ends the Done gate of the take main run passed, then advances the epic. This fixture has no test items.
func (w takeWorld) checked() {
	w.t.Helper()
	w.endGate(takePath, 0, "")
	w.pass()
}

// requireUnmoved fails unless the test epic's base, stored base and branch are still base and stored.
func (w takeWorld) requireUnmoved(base, stored string) {
	w.t.Helper()
	epic := epicOf(w.t, w.s)
	if epic.Base != base || epic.StoredBase != stored {
		w.t.Errorf("epic base %q and stored base %q, want %q and %q unmoved", epic.Base, epic.StoredBase, base, stored)
	}
	if tip := w.git("rev-parse", integrateBranch); tip != stored {
		w.t.Errorf("branch = %s, want it left at the stored base %s", tip, stored)
	}
}

// requireFailed fails unless the take main run ended failed with an output that holds each of wants, and told the
// steerer and woke the planner with that output and that nothing moved. pending is the count of pending triggers before
// the run ended.
func (w takeWorld) requireFailed(pending int, wants ...string) {
	w.t.Helper()
	run := w.took()
	if run.State != store.NodeEnded || run.Outcome != outcomeFailed {
		w.t.Fatalf("take main run = %+v, want ended failed", run)
	}
	for _, want := range wants {
		if !strings.Contains(run.Output, want) {
			w.t.Errorf("take main output = %q, want it to hold %q", run.Output, want)
		}
	}
	said := "take main failed: " + run.Output + "; the epic's branch, base and stored base did not move"
	if tells := nodeTells(w.t, w.path); !slices.Contains(tells, said) {
		w.t.Errorf("tells = %q, want %q among them", tells, said)
	}
	if causes := triggerCausesOf(w.t, w.s, runEpic); !slices.Contains(causes, said) {
		w.t.Errorf("trigger causes = %q, want %q among them", causes, said)
	}
	if got := w.pending(); got != pending+1 {
		w.t.Errorf("pending triggers = %d, want %d: a failed take main wakes the planner once", got, pending+1)
	}
}

// resolverStart returns the start of the resolver step of the take main run, which must have started exactly once.
func (w takeWorld) resolverStart() enginehost.StepStart {
	w.t.Helper()
	var starts []enginehost.StepStart
	for _, start := range w.fakes.steps.calls {
		if start.Schema == TakeMainSchema {
			starts = append(starts, start)
		}
	}
	if len(starts) != 1 {
		w.t.Fatalf("%d resolver steps started, want one: %+v", len(starts), starts)
	}
	return starts[0]
}

// TestTakeMainMergesOriginAndMovesBaseAndStoredBaseTogether: a request on an epic whose stored base holds a batch, with
// origin's main one commit past the epic's base, starts a run that merges origin's commit into the stored base, the
// stored base its first parent. The epic's one Done gate runs at the merge. Until it passes
// nothing of the epic moves. Then the branch and the stored base move to
// the merge and the base to origin's commit, the steerer is told, and the planner is woken, since no task is left to
// build or integrate.
func TestTakeMainMergesOriginAndMovesBaseAndStoredBaseTogether(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	origin := mergeOriginCommit(t, w.origin, "main.go")
	checks, captures := len(w.fakes.checks.calls), len(w.fakes.evidence.calls)
	w.ask()
	w.pass()

	merge := w.candidate(takePath)
	if got := w.git("rev-list", "--parents", "-n", "1", merge); got != merge+" "+stored+" "+origin {
		t.Errorf("merge and its parents = %q, want %s on the stored base %s and then origin's %s", got, merge, stored,
			origin)
	}
	if got := w.fakes.checks.calls[checks:]; len(got) != 1 || got[0].Revision != merge || got[0].Gate != "lint" ||
		got[0].Path != takePath {
		t.Errorf("checks started = %+v, want the Done gate lint at the merge %s", got, merge)
	}
	w.requireUnmoved(w.base, stored)

	pending := w.pending()
	w.endGate(takePath, 0, "")
	w.pass()
	if got := w.fakes.evidence.calls[captures:]; len(got) != 0 {
		t.Errorf("unproved requirements unexpectedly captured: %+v", got)
	}

	run := w.took()
	var prior struct{ PreviousOrigin, Base string }
	if err := json.Unmarshal([]byte(run.Result), &prior); err != nil ||
		prior.PreviousOrigin != w.base || prior.Base != stored {
		t.Errorf("lost comparison pair at take_main: %+v, %v", prior, err)
	}
	line := "merged origin's main at " + origin + " into the stored base " + stored + " as " + merge
	if run.State != store.NodeEnded || run.Outcome != outcomePassed || !strings.HasPrefix(run.Output, line) {
		t.Errorf("take main run = %+v, want ended passed with an output that starts %q", run, line)
	}
	epic := epicOf(t, w.s)
	if epic.Base != origin || epic.StoredBase != merge || epic.Candidate != "" {
		t.Errorf("epic base %q, stored base %q, candidate %q, want origin's %s, the merge %s and no candidate",
			epic.Base, epic.StoredBase, epic.Candidate, origin, merge)
	}
	if tip := w.git("rev-parse", integrateBranch); tip != merge {
		t.Errorf("branch = %s, want the merge %s", tip, merge)
	}
	if got := w.git("ls-tree", "-r", "--name-only", merge); got != "README\nb.go\ninternal/a/x.go\nmain.go" {
		t.Errorf("paths of the merge = %q, want the epic's two and origin's one beside the README", got)
	}
	said := "take main passed: " + run.Output
	if tells := nodeTells(t, w.path); !slices.Contains(tells, said) {
		t.Errorf("tells = %q, want %q among them", tells, said)
	}
	if got := w.pending(); got != pending+1 {
		t.Errorf("pending triggers = %d, want %d: a merge that leaves no work wakes the planner", got, pending+1)
	}
	if taking, err := w.s.EpicsTakingMain(t.Context()); err != nil || taking[runEpic] {
		t.Errorf("EpicsTakingMain = %v, %v after the run ended, want the request settled", taking, err)
	}
}

// TestTakeMainPlannerActionIsCarriedOutAsTheVerbIs: a planner turn that returns a take_main action records a request as
// a call of the verb does, and the interpreter carries it out the same way: the run merges origin's commit, its checks
// pass, and the epic's base and stored base move together. The decision names the planner's reason.
func TestTakeMainPlannerActionIsCarriedOutAsTheVerbIs(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	origin := mergeOriginCommit(t, w.origin, "main.go")
	completeTurn(t, w.s, store.PlannerTurnResult{
		Decisions: []string{}, Outline: "take main", Outcome: "complete",
		Actions: []store.EpicActionInput{{Kind: store.ActionTakeMain, Reason: "main holds the new gate script"}},
	})
	gapTurnCarryOut(t, w.s)
	w.pass()

	merge := w.candidate(takePath)
	if got := w.git("rev-list", "--parents", "-n", "1", merge); got != merge+" "+stored+" "+origin {
		t.Fatalf("merge and its parents = %q, want %s on the stored base %s and then origin's %s", got, merge, stored,
			origin)
	}
	w.checked()
	if run := w.took(); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Errorf("take main run = %+v, want ended passed", run)
	}
	if epic := epicOf(t, w.s); epic.Base != origin || epic.StoredBase != merge {
		t.Errorf("epic base %q and stored base %q, want origin's %s and the merge %s", epic.Base, epic.StoredBase,
			origin, merge)
	}
	decisions := epicOf(t, w.s).Decisions
	want := "planner take main: main holds the new gate script"
	if !slices.ContainsFunc(decisions, func(decision store.EpicDecision) bool { return decision.Text == want }) {
		t.Errorf("decisions = %+v, want one with the text %q", decisions, want)
	}
}

// TestTakeMainWaitsForARunningBatch: a request made while a batch's Done gate runs starts no run. Once the batch has
// advanced the epic, the run starts and merges origin's commit into the stored base the batch left.
func TestTakeMainWaitsForARunningBatch(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	candidate := w.toGate()
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	if w.started() {
		t.Fatalf("take main run = %+v while the batch's gate runs, want none until the batch ends", w.took())
	}
	if taking, err := w.s.EpicsTakingMain(t.Context()); err != nil || !taking[runEpic] {
		t.Errorf("EpicsTakingMain = %v, %v, want the epic listed while its request waits", taking, err)
	}
	if run := runAt(t, w.s, integrateBatch); run.State != store.NodeRunning {
		t.Errorf("batch = %+v, want it still running", run)
	}

	w.endGate(integrateBatch, 0, "")
	w.pass()
	if run := runAt(t, w.s, integrateBatch); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Fatalf("batch = %+v, want ended passed", run)
	}
	merge := w.candidate(takePath)
	if got := w.git("rev-list", "--parents", "-n", "1", merge); got != merge+" "+candidate+" "+origin {
		t.Errorf("merge and its parents = %q, want it on the batch's candidate %s and origin's %s", got, candidate,
			origin)
	}
}

// TestTakeMainHoldsTheNextBatchWhichComposesOnTheMerge: tasks that build on the old stored base while the epic takes
// main keep their builds. A batch of them does not start while the take main run runs. Once the run has moved the epic,
// the batch composes them onto the merge, and the passed take main wakes no planner turn, since the tasks are still to
// be integrated.
func TestTakeMainHoldsTheNextBatchWhichComposesOnTheMerge(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	w.planTurn()
	third := w.commit(stored, "c.go", "three\n")
	fourth := w.commit(stored, "d.go", "four\n")
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	merge := w.candidate(takePath)

	w.accept(3, stored, third)
	w.accept(4, stored, fourth)
	w.pass()
	if slices.ContainsFunc(runsOf(t, w.s), func(run store.NodeRun) bool { return run.Path == integrateNextBatch }) {
		t.Fatalf("batch %s started while the take main run runs, want it held", integrateNextBatch)
	}
	pending := w.pending()
	w.checked()

	if run := w.took(); run.State != store.NodeEnded || run.Outcome != outcomePassed {
		t.Fatalf("take main run = %+v, want ended passed", run)
	}
	if got := w.pending(); got != pending {
		t.Errorf("pending triggers = %d, want %d: a merge taken while tasks wait to integrate wakes no turn", got,
			pending)
	}
	next := w.candidate(integrateNextBatch)
	if got := resultBaseOf(t, runAt(t, w.s, integrateNextBatch)); got != merge {
		t.Errorf("batch composed on %q, want the merge %s, the stored base the epic took", got, merge)
	}
	w.endGate(integrateNextBatch, 0, "")
	w.pass()

	epic := epicOf(t, w.s)
	if epic.Base != origin || epic.StoredBase != next {
		t.Errorf("epic base %q and stored base %q, want origin's %s and the batch's candidate %s", epic.Base,
			epic.StoredBase, origin, next)
	}
	want := "README\nb.go\nc.go\nd.go\ninternal/a/x.go\nmain.go"
	if got := w.git("ls-tree", "-r", "--name-only", next); got != want {
		t.Errorf("paths of the batch's candidate = %q, want %q: both tasks on origin's commit", got, want)
	}
}

// resultBaseOf returns the base the result of the integrate run run composed its candidate on.
func resultBaseOf(t *testing.T, run store.NodeRun) string {
	t.Helper()
	result, err := kinds.ParseTakeMainResult(run.Result)
	if err != nil {
		t.Fatalf("result of %s: %v", run.Path, err)
	}
	return result.Base
}

func TestTakeMainResolverFallsBackToReleaseWithoutIntegrator(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	w.runner.getenv = releaseRoles(t)
	w.integrated()
	mergeOriginCommit(t, w.origin, "b.go")
	w.ask()
	w.pass()
	if got := w.resolverStart().Agent; got != roleRelease {
		t.Errorf("resolver without an integrator role started as %q, want %q", got, roleRelease)
	}
}

// TestTakeMainResolverFinishesAConflictedMerge: origin's commit writes b.go, which task 2 wrote on the stored base, so
// git's merge conflicts. One resolver step starts under the integrator's agent, in a worktree that holds the merge in
// progress, with a prompt that names the conflicted path. Its merge commit, checked by the engine, becomes the merge
// the Done gate and the capture run at, and the epic moves to it.
func TestTakeMainResolverFinishesAConflictedMerge(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	w.runner.getenv = integratorRoles(t)
	stored := w.integrated()
	origin := mergeOriginCommit(t, w.origin, "b.go")
	w.ask()
	w.pass()

	start := w.resolverStart()
	if start.Role != "take-main" || start.Agent != integratorAgent || start.ID != kinds.TakeMainStepID(w.took()) ||
		!start.Unowned {
		t.Errorf("resolver start = %+v, want the integrator's agent under the run's step id, unowned", start)
	}
	for _, want := range []string{
		"You are the merge resolver for one epic.", "## Conflicted paths\n- AA b.go\n  epic: ", "\n  origin: ",
		"Commit message: " + takeMainMessage(stored, origin), "Stored base: " + stored, "Origin's commit: " + origin,
	} {
		if !strings.Contains(start.Prompt, want) {
			t.Errorf("resolver prompt lacks %q:\n%s", want, start.Prompt)
		}
	}
	if got := nodeGit(t, start.Workspace, "rev-parse", "HEAD", "MERGE_HEAD"); got != stored+"\n"+origin {
		t.Errorf("worktree HEAD and MERGE_HEAD = %q, want the stored base %s and origin's %s", got, stored, origin)
	}
	if run := w.took(); run.Revision != "" {
		t.Fatalf("take main run has revision %s before its resolver returned, want none", run.Revision)
	}

	nodeWrite(t, start.Workspace, "b.go", "two\norigin\n")
	nodeGit(t, start.Workspace, "add", "b.go")
	nodeGit(t, start.Workspace, "commit", "-q", "-m", takeMainMessage(stored, origin))
	head := nodeGit(t, start.Workspace, "rev-parse", "HEAD")
	merged := taskReturn(verdictMerged, head, "b.go keeps both lines")
	encoded, err := json.Marshal(merged)
	if err != nil {
		t.Fatalf("encode return: %v", err)
	}
	row, err := w.s.Step(t.Context(), start.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := ReadoptCheck(w.s, hostexec.LocalHosts())(t.Context(), row)
	if err != nil || restored == nil {
		t.Fatalf("restore resolver check: %v", err)
	}
	if failures := restored(t.Context(), encoded); len(failures) != 0 {
		t.Fatalf("restored resolver check = %q", failures)
	}
	if failures := start.ReturnCheck(t.Context(), encoded); len(failures) != 0 {
		t.Fatalf("return check of the resolver's merge = %q, want it accepted", failures)
	}
	endTaskStep(t, w.s, start.ID, "done", "done", merged)
	w.pass()

	if merge := w.candidate(takePath); merge != head {
		t.Fatalf("take main run's merge = %s, want the resolver's commit %s", merge, head)
	}
	w.checked()
	run := w.took()
	if run.State != store.NodeEnded || run.Outcome != outcomePassed ||
		!strings.Contains(run.Output, "its resolver resolved the conflicts at b.go") {
		t.Errorf("take main run = %+v, want ended passed saying its resolver resolved b.go", run)
	}
	epic := epicOf(t, w.s)
	if epic.Base != origin || epic.StoredBase != head {
		t.Errorf("epic base %q and stored base %q, want origin's %s and the resolver's merge %s", epic.Base,
			epic.StoredBase, origin, head)
	}
	if tip := w.git("rev-parse", integrateBranch); tip != head {
		t.Errorf("branch = %s, want the resolver's merge %s", tip, head)
	}
	if got := w.git("show", head+":b.go"); got != "two\norigin" {
		t.Errorf("b.go at the merge = %q, want both sides' lines", got)
	}
}

// TestTakeMainClashFailsWithThePathsAndMovesNothing: a resolver that returns clash ends the run failed. The output, the
// tell and the planner's trigger carry the resolver's reason and the conflicted path, and say nothing moved. No gate
// ran, and the epic's branch, base and stored base are as they were. A request after it starts a run of its own.
func TestTakeMainClashFailsWithThePathsAndMovesNothing(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	w.runner.getenv = integratorRoles(t)
	stored := w.integrated()
	mergeOriginCommit(t, w.origin, "b.go")
	checks := len(w.fakes.checks.calls)
	w.ask()
	w.pass()
	start := w.resolverStart()
	pending := w.pending()

	const why = "b.go: the epic needs two, origin needs origin, and the contract picks neither"
	endTaskStep(t, w.s, start.ID, "returned", "clash", taskReturn(verdictClash, "", why))
	w.pass()

	w.requireFailed(pending, "the resolver could not finish the merge: "+why, "the merge conflicts at b.go")
	w.requireUnmoved(w.base, stored)
	if got := len(w.fakes.checks.calls); got != checks {
		t.Errorf("%d checks started for a merge with no commit, want none", got-checks)
	}

	w.ask()
	w.pass()
	if run := runAt(t, w.s, store.TakeMainPath(2)); run.State != store.NodeRunning {
		t.Errorf("run of the second request = %+v, want it running: each request has its own run", run)
	}
}

// TestTakeMainRedGateMovesNothing: a Done gate that fails at the merge ends the run failed naming the gate, and the
// epic's branch, base and stored base stay where they were. The runner names no role file, so the gate's triage records
// a change at once.
func TestTakeMainRedGateMovesNothing(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	merge := w.candidate(takePath)
	pending := w.pending()
	captures := len(w.fakes.evidence.calls)

	w.endGate(takePath, 1, "lint failed")
	w.pass()

	w.requireFailed(pending, "Done gate lint failed")
	w.requireUnmoved(w.base, stored)
	if got := len(w.fakes.evidence.calls); got != captures {
		t.Errorf("%d captures started after a failed gate, want none", got-captures)
	}
	if epic := epicOf(t, w.s); epic.Candidate != "" {
		t.Errorf("epic candidate = %q after a failed take main at %s, want none", epic.Candidate, merge)
	}
}

// TestTakeMainOriginPastItsLimitFailsAndMovesNothing: git still reading origin at the limit is stopped, and the run
// ends failed saying git did not finish within the limit, with nothing moved. The limit is ended by the test, so no
// time passes.
func TestTakeMainOriginPastItsLimitFailsAndMovesNothing(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	mergeOriginCommit(t, w.origin, "main.go")
	var limits []time.Duration
	w.runner.limitOrigin = func(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
		limits = append(limits, limit)
		ended, cancel := context.WithCancelCause(ctx)
		cancel(errOriginLimit)
		return ended, func() {}
	}
	pending := w.pending()
	w.ask()
	w.pass()

	if !slices.Equal(limits, []time.Duration{takeMainOriginLimit}) {
		t.Errorf("limits asked for = %v, want one of %s", limits, takeMainOriginLimit)
	}
	w.requireFailed(pending, "origin's default branch was not read: git did not finish within 1m0s")
	w.requireUnmoved(w.base, stored)
}

// TestTakeMainWithOriginAlreadyInTheStoredBaseMovesNothing: origin's main has not moved since the epic branched, so the
// stored base holds it. The run ends passed saying there was nothing to merge, runs no check, moves nothing, and tells
// the steerer.
func TestTakeMainWithOriginAlreadyInTheStoredBaseMovesNothing(t *testing.T) {
	t.Parallel()
	w := newTakeWorld(t)
	stored := w.integrated()
	checks := len(w.fakes.checks.calls)
	w.ask()
	w.pass()

	run := w.took()
	want := "origin's main at " + w.base + " is already in the stored base " + stored +
		", so there was nothing to merge and nothing moved"
	if run.State != store.NodeEnded || run.Outcome != outcomePassed || run.Output != want {
		t.Errorf("take main run = %+v, want ended passed with output %q", run, want)
	}
	w.requireUnmoved(w.base, stored)
	if got := len(w.fakes.checks.calls); got != checks {
		t.Errorf("%d checks started with nothing to merge, want none", got-checks)
	}
	if tells := nodeTells(t, w.path); !slices.Contains(tells, "take main passed: "+want) {
		t.Errorf("tells = %q, want the no-op told", tells)
	}
}

// TestTakeMainRequestOvertakenByReleaseEndsFailedSayingSo: a request that waited while its epic went into release
// starts its run at once, though the epic is at no quiet point, and the run ends failed with the refusal a new request
// in that phase gets. Nothing is fetched and nothing moves.
func TestTakeMainRequestOvertakenByReleaseEndsFailedSayingSo(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"releasing", "stopped", "verifying", "released", "done"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			w := newTakeWorld(t)
			w.toGate()
			before := epicOf(t, w.s)
			w.ask()
			w.pass()
			if w.started() {
				t.Fatalf("take main run started while the batch's gate runs")
			}
			execStoreFile(t, w.path, `UPDATE epics SET phase = $1 WHERE id = $2`, phase, runEpic)
			w.runner.limitOrigin = func(context.Context, time.Duration) (context.Context, context.CancelFunc) {
				t.Errorf("origin read for an epic that is %s, want no read", phase)
				return t.Context(), func() {}
			}
			w.pass()

			run := w.took()
			want := store.TakeMainRefusal(runEpic, phase)
			if run.State != store.NodeEnded || run.Outcome != outcomeFailed || run.Output != want {
				t.Errorf("take main run = %+v, want ended failed with the refusal %q", run, want)
			}
			if epic := epicOf(t, w.s); epic.Base != before.Base || epic.StoredBase != before.StoredBase {
				t.Errorf("epic base %q and stored base %q, want %q and %q unmoved", epic.Base, epic.StoredBase,
					before.Base, before.StoredBase)
			}
		})
	}
}

// TestRestsNotWhileTakingMain: an epic whose take main run is running is not at rest, whatever its other runs say, so
// each pass reads it and carries its run on.
func TestRestsNotWhileTakingMain(t *testing.T) {
	t.Parallel()
	flow, reg := integrateFlow(), New(Config{}).kinds
	rows := kinds.Rows{Epic: store.ChangeRow{ID: runEpic, Phase: runPhase}, Runs: []store.NodeRun{
		{Path: "plan", Node: "plan", Kind: kindPlan, State: store.NodeParked},
	}}
	if !Rests(flow, rows, reg) {
		t.Fatalf("Rests = false for an epic whose plan is parked, want it at rest")
	}
	rows.Runs = append(rows.Runs, store.NodeRun{
		Path: takePath, Node: kindTakeMain, Kind: kindTakeMain, State: store.NodeRunning,
	})
	if Rests(flow, rows, reg) {
		t.Errorf("Rests = true with a take main run running, want the epic read each pass")
	}
	rows.Runs[1].State = store.NodeEnded
	if !Rests(flow, rows, reg) {
		t.Errorf("Rests = false once the take main run ended, want the epic at rest again")
	}
}

// A take_main after the final batch supplies both reviews with evidence from
// the actual merge and the base that will be current after the advance.
func TestTakeMainSuppliesCurrentReviewEvidence(t *testing.T) {
	t.Parallel()
	world := newReproWorld(t)
	w := takeWorld{integrateWorld: world, origin: mergeRemote(t, world.repo)}
	w.mergeIdentity()
	w.runner.stateDir = t.TempDir()
	stored := w.toReproGate()
	w.endGate(integrateBatch, 0, "")
	w.pass()
	nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "repro R1"), 1, "old failure")
	w.pass()
	w.requireUnmoved(w.base, stored)
	origin := mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	merge := w.candidate(takePath)
	w.endGate(takePath, 0, "merged lint")
	w.pass()
	id := workID(t, w.s, takePath, "repro R1")
	check, err := w.s.NodeCheck(t.Context(), id)
	if err != nil {
		t.Fatalf("merge reproduction: %v", err)
	}
	w.requireUnmoved(w.base, stored)
	if parent := w.git("rev-parse", check.Revision+"^"); parent != origin {
		t.Fatalf("overlay parent = %s, want incoming base %s", parent, origin)
	}
	if got := w.git("ls-tree", "-r", "--name-only", check.Revision); got != "README\n"+reproTestFile+"\nmain.go" {
		t.Fatalf("overlay files = %q", got)
	}
	nodeEndCheck(t, w.s, id, 1, "fresh failure")
	w.pass()
	flow, err := w.s.EpicFlow(t.Context(), runEpic)
	if err != nil {
		t.Fatal(err)
	}
	run := w.took()
	if flow.Epic.StoredBase != merge || flow.Epic.Base != origin || kinds.GoverningVerification(run.Result).Turn != 1 ||
		!strings.Contains(run.Output, "release proves R1") || strings.Contains(run.Output, "not yet green") {
		t.Fatalf("merge did not record deferred proof and the planner turn: %+v", run)
	}
	got, err := kinds.OrdinaryWitness(flowRows(flow))
	facts, skips := got.Output, got.Skips
	if err != nil || len(skips) != 0 || !strings.Contains(facts, "fresh failure") ||
		!strings.Contains(facts, "tests from "+merge+" on base "+origin) || strings.Contains(facts, "old failure") {
		t.Errorf("merge witness = %q, %v, %v", facts, skips, err)
	}
	checks, err := kinds.OrdinaryGateChecks(flow)
	if err != nil || len(checks) != 1 || checks[0].Stderr != "merged lint" || checks[0].Revision != merge {
		t.Errorf("merge gate output = %+v, %v", checks, err)
	}
}
