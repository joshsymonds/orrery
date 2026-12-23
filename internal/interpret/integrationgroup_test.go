package interpret

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// joint returns task as a member of integration group 1.
func joint(task store.ChangeTask) store.ChangeTask {
	task.IntegrationGroup = 1
	return task
}

// jointFailed returns the integrate run at batchPath, ended failed once it composed tasks 1 and 2.
func jointFailed() store.NodeRun {
	run := ended(batchRun("bad"), outcomeFailed)
	run.Result = `{"base":"main","candidate":"bad",` +
		`"composed":[{"task":1,"commit":"c1"},{"task":2,"commit":"c2"}],"leftOut":[]}`
	return run
}

// TestIntegrationGroupStartsNoBatchForOneContribution: a done task whose peer builds starts no batch, and an unrelated
// done task starts one of its own.
func TestIntegrationGroupStartsNoBatchForOneContribution(t *testing.T) {
	t.Parallel()
	turns := []store.EpicTurn{turnAt(1, "work")}
	reg := integrateKinds(kinds.Integrate{})
	pair := []store.ChangeTask{joint(openTask(1, 1)), joint(doneTask(2, 1))}
	if acts := Decide(
		rollingFlow(),
		rowsOf(turns, pair, runningPlan(0)),
		reg,
	); startsIntegrate(acts) ||
		endsPlan(acts) {
		t.Errorf("Decide = %+v, want no batch and the plan running while T1 builds", acts)
	}
	unrelated := append([]store.ChangeTask{doneTask(3, 1)}, pair...)
	if acts := Decide(
		rollingFlow(),
		rowsOf(turns, unrelated, runningPlan(0)),
		reg,
	); !startsAt(
		acts,
		"plan/S3/integrate",
	) {
		t.Errorf("Decide = %+v, want the batch of unrelated T3 started", acts)
	}
}

// TestIntegrationGroupLostPeerParksTheCompletedPlan: a plan the planner declared complete does not end while a
// contribution waits for a peer that ended as a gap, whether a failed batch composed it or none did. The epic parks and
// wakes the planner with the wait.
func TestIntegrationGroupLostPeerParksTheCompletedPlan(t *testing.T) {
	t.Parallel()
	turns := []store.EpicTurn{turnAt(1, "work"), turnAt(2, "complete")}
	lost := joint(store.ChangeTask{Seq: 2, Turn: 1, Status: "gap"})
	for name, first := range map[string]store.ChangeTask{
		"never composed": joint(doneTask(1, 1)), "composed by a failed batch": joint(claimed(1, batchPath)),
	} {
		rows := rowsOf(turns, []store.ChangeTask{first, lost}, runningPlan(0), jointFailed())
		acts := Decide(rollingFlow(), rows, integrateKinds(kinds.Integrate{}))
		if len(acts) != 1 || acts[0].Kind != ActParkEpic || acts[0].Trigger == nil ||
			!strings.Contains(acts[0].Reason, "T1 waits to integrate together with T2, which ended as a gap") {
			t.Errorf("%s: Decide = %+v, want the epic parked with a trigger naming the lost peer", name, acts)
		}
	}
}

// TestIntegrationGroupPassedBatchWakesForALostPeer: a passed batch of unrelated work wakes the planner when the only
// work left is a contribution whose peer is lost, since no later batch will take it. While the peer builds it does not.
func TestIntegrationGroupPassedBatchWakesForALostPeer(t *testing.T) {
	t.Parallel()
	run := batchRun("good")
	run.Result = `{"base":"main","candidate":"good","composed":[{"task":3,"commit":"c3"}],"leftOut":[]}`
	for status, wakes := range map[string]bool{"gap": true, taskOpen: false} {
		peer := joint(store.ChangeTask{Seq: 2, Turn: 1, Status: status})
		rows := rowsOf([]store.EpicTurn{turnAt(1, "work")},
			[]store.ChangeTask{joint(doneTask(1, 1)), peer, claimed(3, batchPath)}, runningPlan(0), run)
		p := newPass(rows, integrateKinds(kinds.Integrate{}), rollingFlow())
		if act := p.batch(run, kinds.Action{Outcome: outcomePassed}); (act.Trigger != nil) != wakes {
			t.Errorf("peer %s: batch = %+v, want a trigger %v", status, act, wakes)
		}
	}
}

// TestIntegrationGroupWalksAgainAfterEachCorrection: T2 leads the group's walk, and the walks its first correction of
// T1 allowed have run. Each later correction of T1 still opens a walk of its own, and no correction opens two.
func TestIntegrationGroupWalksAgainAfterEachCorrection(t *testing.T) {
	t.Parallel()
	rows := func(generation int64, runs ...store.NodeRun) kinds.Rows {
		first := joint(reopened(taskDone, generation))
		used := []store.NodeRun{
			runningPlan(0), ended(startOf("plan/S2/integrate", "integrate", "integrate", 0), outcomePassed),
			ended(startOf("plan/L2g1/integrate", "integrate", "integrate", 0), outcomePassed),
		}
		return rowsOf([]store.EpicTurn{turnAt(1, "work")}, []store.ChangeTask{first, joint(doneTask(2, 1))},
			slices.Concat(used, runs)...)
	}
	reg := integrateKinds(kinds.Integrate{})
	if acts := Decide(rollingFlow(), rows(1), reg); startsIntegrate(acts) {
		t.Errorf("generation 1: Decide = %+v, want no second walk", acts)
	}
	if acts := Decide(rollingFlow(), rows(2), reg); !startsAt(acts, "plan/L2g2/integrate") {
		t.Errorf("generation 2: Decide = %+v, want the walk at plan/L2g2/integrate", acts)
	}
}

func jointPlan() store.PlannerTurnResult {
	plan := runPlan("work")
	plan.Tasks[0].IntegrationGroup, plan.Tasks[1].IntegrationGroup = 1, 1
	return plan
}

// requireComposed fails unless the batch at path composed exactly tasks.
func (w *integrateWorld) requireComposed(path string, tasks ...int64) {
	w.t.Helper()
	var result batchResult
	if err := json.Unmarshal([]byte(runAt(w.t, w.s, path).Result), &result); err != nil {
		w.t.Fatalf("result of %s: %v", path, err)
	}
	composed := make([]int64, 0, len(result.Composed))
	for _, commit := range result.Composed {
		composed = append(composed, commit.Task)
	}
	if !slices.Equal(composed, tasks) {
		w.t.Fatalf("batch %s composed %v, want %v", path, composed, tasks)
	}
}

// planUnrelated plans one more task, which the next accept can take.
func (w *integrateWorld) planUnrelated(title string) {
	w.t.Helper()
	w.kick()
	completeTurn(w.t, w.s, store.PlannerTurnResult{
		Decisions: []string{},
		Tasks:     []store.EpicTaskInput{runTask(title, title+".go")},
		Outline:   title,
		Outcome:   "work",
	})
	w.pass()
}

// TestIntegrationGroupRepairsOnePeerAndKeepsTheOther runs a pair through the store and a repository. T1 waits for T2
// while T3 lands. The whole pair fails its gate and only T2 is sent back. A retry of the failed candidate fails without
// a gate. T4 lands without the stranded T1, and T1's
// first commit then lands with T2's correction.
func TestIntegrationGroupRepairsOnePeerAndKeepsTheOther(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t)
	first := w.commit(w.base, "internal/a/x.go", "one\n")
	bad := w.commit(w.base, "b.go", "bad\n")
	w.pass()
	completeTurn(t, w.s, jointPlan())
	w.pass()
	w.planUnrelated("third")
	w.accept(1, w.base, first)
	w.pass()
	if startsAny := slices.ContainsFunc(runsOf(t, w.s), func(run store.NodeRun) bool {
		return run.Kind == kindIntegrate
	}); startsAny {
		t.Fatalf("a batch started for T1 alone: %+v", runsOf(t, w.s))
	}
	w.accept(3, w.base, w.commit(w.base, "third.go", "three\n"))
	w.pass()
	w.requireComposed("plan/S3/integrate", 3)
	w.green("plan/S3/integrate")
	w.requireAdvanced("plan/S3/integrate")

	w.accept(2, w.base, bad)
	w.pass()
	w.requireComposed(integrateBatch, 1, 2)
	w.endGate(integrateBatch, 1, "lint failed")
	w.pass()
	if run := runAt(t, w.s, integrateBatch); run.Outcome != outcomeFailed {
		t.Fatalf("batch = %+v, want ended failed", run)
	}
	w.carryOut(w.actionTurn(store.EpicActionInput{Kind: store.ActionSendBack, Task: 2, Reason: "b.go is wrong"}))
	w.pass()

	// A retry reuses the failed candidate, which holds the T2 that was sent back.
	gates := len(w.fakes.checks.calls)
	if err := w.s.RetryNode(
		t.Context(),
		runEpic,
		"integrate",
		store.Maker{By: store.MakerOwner},
		runClock(),
	); err != nil {
		t.Fatalf("RetryNode: %v", err)
	}
	w.pass()
	if run := runAt(t, w.s, integrateBatch); run.Outcome != outcomeFailed || run.Attempt != 1 ||
		!strings.Contains(run.Output, "T1 integrates only together with T2, which is open") {
		t.Fatalf("retried batch = %+v, want attempt 1 failed naming the open peer", run)
	}
	if got := len(w.fakes.checks.calls); got != gates || epicOf(t, w.s).Candidate != "" {
		t.Fatalf("gates %d, want %d, and candidate %q, want none", got, gates, epicOf(t, w.s).Candidate)
	}

	w.planUnrelated("fourth")
	w.accept(4, w.base, w.commit(w.base, "fourth.go", "four\n"))
	w.pass()
	w.requireComposed("plan/S4/integrate", 4)
	w.green("plan/S4/integrate")
	landed := w.requireAdvanced("plan/S4/integrate")
	if w.holds(landed, first) || w.holds(landed, bad) {
		t.Fatal("the branch holds a contribution of the incomplete pair")
	}

	w.reaccept(2, w.base, w.commit(w.base, "b.go", "good\n"))
	w.pass()
	const corrected = "plan/L2g1/integrate"
	w.requireComposed(corrected, 1, 2)
	w.green(corrected)
	landed = w.requireAdvanced(corrected)
	for path, text := range map[string]string{
		"internal/a/x.go": "one", "b.go": "good", "third.go": "three", "fourth.go": "four",
	} {
		if got := w.file(landed, path); got != text {
			t.Errorf("%s = %q, want %q", path, got, text)
		}
	}
	if kept := mergeTask(t, w.s, 1); kept.Generation != 0 || kept.Build.Revision != first || kept.Batch != corrected {
		t.Errorf("T1 = generation %d, revision %s, batch %s, want its first contribution landed by %s",
			kept.Generation, kept.Build.Revision, kept.Batch, corrected)
	}
}

// TestIntegrationGroupConflictLeavesNoHalfCandidate: T2 conflicts with T1 and its integrator round clashes. The batch
// fails before its gate and leaves no candidate that holds T1 alone, T2 is sent back, and T1 lands with the correction.
func TestIntegrationGroupConflictLeavesNoHalfCandidate(t *testing.T) {
	t.Parallel()
	w := roundWorldFor(t, jointPlan())
	endTaskStep(t, w.s, w.roundID(1), "returned", "clash", taskReturn(verdictClash, "", "both sides decide the title"))
	w.pass()
	run := runAt(t, w.s, integrateBatch)
	if run.State != store.NodeEnded || run.Outcome != outcomeFailed ||
		!strings.Contains(run.Output, "T1 integrates only together with T2") {
		t.Fatalf("batch = %+v, want ended failed naming the missing peer", run)
	}
	if len(w.fakes.checks.calls) != 0 {
		t.Errorf("checks = %+v, want no gate on half a pair", w.fakes.checks.calls)
	}
	epic := epicOf(t, w.s)
	if epic.Candidate != "" || epic.StoredBase != w.base || w.pending() == 0 {
		t.Errorf("candidate %q, stored base %q, pending %d, want none, %s and the planner woken",
			epic.Candidate, epic.StoredBase, w.pending(), w.base)
	}
	if one, two := taskStatus(t, w.s, 1), taskStatus(t, w.s, 2); one != taskDone || two != taskOpen {
		t.Errorf("T1 %s and T2 %s, want done and open", one, two)
	}

	w.reaccept(2, w.base, w.commit(w.base, "c.go", "two\n"))
	w.pass()
	const corrected = "plan/L2g1/integrate"
	w.requireComposed(corrected, 1, 2)
	w.green(corrected)
	w.requireAdvanced(corrected)
}

// jointTakingMain fails the batch of the pair T1 and T2, whose revision stays the candidate, and starts a take_main whose
// merge is clean and whose gate runs. It returns the world, T1's contribution and T2's.
func jointTakingMain(t *testing.T) (takeWorld, string, string) {
	t.Helper()
	return takingMainWithTasks(t, jointPlan())
}

func takingMainWithTasks(t *testing.T, plan store.PlannerTurnResult) (takeWorld, string, string) {
	t.Helper()
	w := newTakeWorld(t)
	first := w.commit(w.base, "internal/a/x.go", "one\n")
	bad := w.commit(w.base, "b.go", "bad\n")
	w.pass()
	completeTurn(t, w.s, plan)
	w.pass()
	w.accept(1, w.base, first)
	w.accept(2, w.base, bad)
	w.pass()
	w.endGate(integrateBatch, 1, "lint failed")
	w.pass()

	mergeOriginCommit(t, w.origin, "main.go")
	w.ask()
	w.pass()
	return w, first, bad
}

// jointOnMovedBase lets the merge of jointTakingMain move the stored base under the pair's candidate, and starts the
// batch of unrelated T3 on the merge of the two, whose gate runs. It returns what jointTakingMain does.
func jointOnMovedBase(t *testing.T) (takeWorld, string, string) {
	t.Helper()
	return onMovedBaseWithTasks(t, jointPlan())
}

func onMovedBaseWithTasks(t *testing.T, plan store.PlannerTurnResult) (takeWorld, string, string) {
	t.Helper()
	w, first, bad := takingMainWithTasks(t, plan)
	failed := w.candidate(integrateBatch)
	w.checked()
	joined := epicOf(t, w.s).Candidate
	if joined == failed || !w.holds(joined, failed) || !w.holds(joined, epicOf(t, w.s).StoredBase) {
		t.Fatalf("candidate %q, want the merge of the failed %s and the moved stored base", joined, failed)
	}

	w.planUnrelated("third")
	w.accept(3, w.base, w.commit(w.base, "third.go", "three\n"))
	w.pass()
	w.requireComposed("plan/S3/integrate", 3)
	if !w.holds(w.candidate("plan/S3/integrate"), joined) {
		t.Fatal("T3's batch does not build on the joined candidate")
	}
	return w, first, bad
}

// sendBackPeer sends T2 back while other work of the epic runs.
func (w *integrateWorld) sendBackPeer() {
	w.t.Helper()
	w.kick()
	w.carryOut(w.actionTurn(store.EpicActionInput{Kind: store.ActionSendBack, Task: 2, Reason: "b.go is wrong"}))
}

// TestIntegrationGroupLandsWholeUnderAMovedBase: a merged candidate that still holds the whole pair lands it with the
// unrelated work composed on it.
func TestIntegrationGroupLandsWholeUnderAMovedBase(t *testing.T) {
	t.Parallel()
	w, first, second := jointOnMovedBase(t)
	w.green("plan/S3/integrate")
	landed := w.requireAdvanced("plan/S3/integrate")
	if !w.holds(landed, first) || !w.holds(landed, second) {
		t.Error("the branch lacks a contribution of the pair")
	}
}

// TestIntegrationGroupSentBackUnderAMovedBase: whatever the gate of unrelated work on a merged candidate says, a peer
// sent back meanwhile keeps that candidate from advancing and from being built on. The kept contribution and the
// unrelated work then land with the correction.
func TestIntegrationGroupSentBackUnderAMovedBase(t *testing.T) {
	t.Parallel()
	for name, exit := range map[string]int{"gate passes": 0, "gate fails": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, first, bad := jointOnMovedBase(t)
			stored := epicOf(t, w.s).StoredBase
			w.sendBackPeer()
			w.endGate("plan/S3/integrate", exit, "")
			w.pass()
			run := runAt(t, w.s, "plan/S3/integrate")
			if run.State != store.NodeEnded || run.Outcome != outcomeFailed ||
				exit == 0 && !strings.Contains(run.Output, "T1 integrates only together with T2, which is open") {
				t.Errorf("T3's batch = %+v, want ended failed, naming the open peer when its gate passed", run)
			}
			epic := epicOf(t, w.s)
			tip := w.git("rev-parse", integrateBranch)
			if epic.StoredBase != stored || tip != stored || epic.Candidate != "" {
				t.Fatalf(
					"stored base %s, branch %s and candidate %q, want %s, %s and none: holds T1 %v, the T2 sent back %v",
					epic.StoredBase,
					tip,
					epic.Candidate,
					stored,
					stored,
					w.holds(tip, first),
					w.holds(tip, bad),
				)
			}

			w.reaccept(2, w.base, w.commit(w.base, "b.go", "good\n"))
			w.pass()
			const corrected = "plan/L2g1/integrate"
			w.requireComposed(corrected, 1, 2, 3)
			w.green(corrected)
			landed := w.requireAdvanced(corrected)
			if got := w.file(landed, "b.go"); got != "good" || w.holds(landed, bad) {
				t.Errorf("b.go = %q, holds the T2 sent back %v, want only the correction", got, w.holds(landed, bad))
			}
		})
	}
}

// Even an independent contribution can still be present below another
// batch when a planner sends it back during the gate.
func TestWithdrawnTaskUnderMovedBase(t *testing.T) {
	t.Parallel()
	w, _, bad := onMovedBaseWithTasks(t, runPlan("work"))
	stored := epicOf(t, w.s).StoredBase
	w.sendBackPeer()
	w.endGate("plan/S3/integrate", 0, "")
	w.pass()
	now := epicOf(t, w.s)
	if now.StoredBase != stored || now.Candidate != "" || w.holds(w.git("rev-parse", integrateBranch), bad) {
		t.Fatal("a withdrawn task advanced under unrelated green work")
	}
	w.reaccept(2, w.base, w.commit(w.base, "b.go", "good\n"))
	w.pass()
	const corrected = "plan/L2g1/integrate"
	w.requireComposed(corrected, 1, 2, 3)
	w.green(corrected)
	if w.holds(w.requireAdvanced(corrected), bad) {
		t.Fatal("withdrawn task survived in the correction")
	}
}
