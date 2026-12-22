package interpret

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// sendBackLate gives the world a controller whose next end of a run, the one at path whose gate ends with exit, meets a
// send_back of T2 once its git work is done and before it is written. cut is the error the end then returns, nil when it
// is written.
func (w *takeWorld) sendBackLate(path string, exit int, cut error) {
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
			w.sendBackLate(takePath, 0, nil)
			return w, bad
		},
		"a failed batch ends": func(t *testing.T) (takeWorld, string) {
			t.Helper()
			w, _, bad := jointOnMovedBase(t)
			w.sendBackLate("plan/S3/integrate", 1, nil)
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

// TestIntegrationGroupSentBackAfterTheBranchMoved: the controller stops once the branch is at the whole pair's candidate
// and before the batch's end is written, and T2 is sent back before the next controller starts. The pair has landed, so
// the batch ends passed there, and T2's correction lands on it.
func TestIntegrationGroupSentBackAfterTheBranchMoved(t *testing.T) {
	t.Parallel()
	w, _, _ := jointOnMovedBase(t)
	next := w.candidate("plan/S3/integrate")
	w.sendBackLate("plan/S3/integrate", 0, errTakeMainCut)
	if tip := w.git("rev-parse", integrateBranch); tip != next || epicOf(t, w.s).StoredBase == next {
		t.Fatalf("branch %s, want it moved to %s ahead of the stored base", tip, next)
	}
	restartTake(&w, cutStore{Store: w.s})
	w.pass()
	w.requireAdvanced("plan/S3/integrate")

	w.reaccept(2, next, w.commit(next, "b.go", "good\n"))
	w.pass()
	const corrected = "plan/L2g1/integrate"
	w.requireComposed(corrected, 2)
	w.green(corrected)
	if got := w.file(w.requireAdvanced(corrected), "b.go"); got != "good" {
		t.Errorf("b.go = %q, want the correction", got)
	}
}
