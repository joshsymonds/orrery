package interpret

import (
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// sendBackLate gives the world a controller whose next end of a run, the one at path whose gate ends with exit, meets a
// send_back of T2 once its git work is done and before it is written. cut is the error the end then returns, nil when it
// is written.
func sendBackLate(w *takeWorld, path string, exit int, cut error) {
	w.t.Helper()
	w.kick()
	action := w.actionTurn(store.EpicActionInput{Kind: store.ActionSendBack, Task: 2, Reason: "b.go is wrong"})
	sent := 0
	restartTake(w, cutStore{Store: w.s, late: func() error {
		sent++
		if _, err := w.s.CarryOutAction(w.t.Context(), action, runClock()); err != nil {
			w.t.Errorf("CarryOutAction: %v", err)
		}
		return cut
	}})
	w.endGate(path, exit, "")
	w.runner.passFlowSettled(w.t.Context(), epicOf(w.t, w.s), integrateFlow())
	if sent != 1 || taskStatus(w.t, w.s, 2) != taskOpen {
		w.t.Fatalf("T2 sent back %d times and %s, want once and open: %s", sent, taskStatus(w.t, w.s, 2), w.logs)
	}
}

// TestIntegrationGroupLateSendBackLeavesNoCandidate: a send_back that lands while the end of a take_main or of a failed
// batch joins the candidate clears that candidate, and the end does not bring it back.
func TestIntegrationGroupLateSendBackLeavesNoCandidate(t *testing.T) {
	t.Parallel()
	for name, late := range map[string]func(t *testing.T) (takeWorld, string){
		"take_main ends": func(t *testing.T) (takeWorld, string) {
			t.Helper()
			w, _, bad := jointTakingMain(t)
			sendBackLate(&w, takePath, 0, nil)
			return w, bad
		},
		"a failed batch ends": func(t *testing.T) (takeWorld, string) {
			t.Helper()
			w, _, bad := jointOnMovedBase(t)
			sendBackLate(&w, "plan/S3/integrate", 1, nil)
			return w, bad
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, bad := late(t)
			if got := epicOf(t, w.s).Candidate; got != "" {
				t.Errorf("candidate = %s, holds the T2 sent back %v, want none", got, w.holds(got, bad))
			}
		})
	}
}

// TestIntegrationGroupSentBackDuringAnUnrelatedConflict: unrelated T3 conflicts with T1 on the merged candidate, and T2 is
// sent back while T3's integrator works. The batch ends failed naming T2 once that step ends, with no gate, no further
// round and no candidate.
func TestIntegrationGroupSentBackDuringAnUnrelatedConflict(t *testing.T) {
	t.Parallel()
	w, _, _ := jointTakingMain(t)
	w.runner.getenv = integratorRoles(t)
	w.checked()
	stored := epicOf(t, w.s)
	w.planUnrelated("third")
	w.accept(3, w.base, w.commit(w.base, "internal/a/x.go", "three\n"))
	w.pass()
	steps, gates := len(w.fakes.steps.calls), len(w.fakes.checks.calls)
	round := workID(t, w.s, "plan/S3/integrate", "task integrator T3 1")
	w.sendBackPeer()
	w.pass()
	if run := runAt(t, w.s, "plan/S3/integrate"); run.State != store.NodeRunning {
		t.Fatalf("T3's batch = %+v, want it to wait for the round under way", run)
	}
	endTaskStep(t, w.s, round, "returned", "clash", taskReturn(verdictClash, "", "both sides decide the text"))
	w.pass()

	run := runAt(t, w.s, "plan/S3/integrate")
	if run.Outcome != outcomeFailed ||
		!strings.Contains(run.Output, "T1 integrates only together with T2, which is open") {
		t.Errorf("T3's batch = %s with output %q, want failed naming the open peer", run.Outcome, run.Output)
	}
	if len(w.fakes.steps.calls) != steps || len(w.fakes.checks.calls) != gates {
		t.Errorf(
			"%d steps and %d gates, want %d and %d",
			len(w.fakes.steps.calls),
			len(w.fakes.checks.calls),
			steps,
			gates,
		)
	}
	w.requireUnmoved(stored.Base, stored.StoredBase)
	if got := epicOf(t, w.s).Candidate; got != "" {
		t.Errorf("candidate = %s, want none", got)
	}
}

// TestIntegrationGroupSentBackBeforeTheBranchMoves: an advance decided on the whole pair is carried out after T2 was
// sent back. The branch does not move, and the batch ends failed naming T2 with no candidate left.
func TestIntegrationGroupSentBackBeforeTheBranchMoves(t *testing.T) {
	t.Parallel()
	w, _, _ := jointOnMovedBase(t)
	decided := epicOf(t, w.s)
	w.sendBackPeer()
	if err := w.runner.carry(t.Context(), decided, Action{
		Kind: ActWork, Work: kinds.ActAdvance, NodeKind: kindIntegrate, Path: "plan/S3/integrate",
		Run: runAt(t, w.s, "plan/S3/integrate"),
	}); err != nil {
		t.Fatalf("carry: %v", err)
	}
	w.requireUnmoved(decided.Base, decided.StoredBase)
	run := runAt(t, w.s, "plan/S3/integrate")
	if run.Outcome != outcomeFailed ||
		!strings.Contains(run.Output, "T1 integrates only together with T2, which is open") {
		t.Errorf("T3's batch = %s with output %q, want failed naming the open peer", run.Outcome, run.Output)
	}
	if got := epicOf(t, w.s).Candidate; got != "" {
		t.Errorf("candidate = %s, want none", got)
	}
}

// TestIntegrationGroupSentBackAfterTheBranchMoved: the controller stops once the branch is at the whole pair's candidate
// and before the batch's end is written, and T2 is sent back before the next controller starts. The pair has landed, so
// the batch ends passed there, and T2's correction lands on it.
func TestIntegrationGroupSentBackAfterTheBranchMoved(t *testing.T) {
	t.Parallel()
	w, _, _ := jointOnMovedBase(t)
	next := w.candidate("plan/S3/integrate")
	sendBackLate(&w, "plan/S3/integrate", 0, errTakeMainCut)
	if tip := w.git("rev-parse", integrateBranch); tip != next || epicOf(t, w.s).StoredBase == next {
		t.Fatalf("branch %s, want it moved to %s ahead of the stored base", tip, next)
	}
	restartTake(&w, cutStore{Store: w.s})
	w.pass()
	w.requireAdvanced("plan/S3/integrate")
	if n := w.pending(); n != 1 {
		t.Fatalf("got %d wakes, want one to report the late correction", n)
	}

	w.reaccept(2, next, w.commit(next, "b.go", "good\n"))
	w.pass()
	const corrected = "plan/L2g1/integrate"
	w.requireComposed(corrected, 2)
	w.green(corrected)
	if got := w.file(w.requireAdvanced(corrected), "b.go"); got != "good" {
		t.Errorf("b.go = %q, want the correction", got)
	}
}
