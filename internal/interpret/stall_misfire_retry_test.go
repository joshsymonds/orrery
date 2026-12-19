package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// carryOutPending carries out every pending planner action, as planner.Runner's pass does before it decides any epic.
func carryOutPending(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	pending, err := s.PendingActions(ctx)
	if err != nil || len(pending) == 0 {
		t.Fatalf("pending actions = %+v, %v; want the turn's actions", pending, err)
	}
	for _, action := range pending {
		if _, err = s.CarryOutAction(ctx, action, runClock()); err != nil {
			t.Fatalf("CarryOutAction of %s: %v", action.Kind, err)
		}
	}
}

// TestEpicStallMisfireRetriedNodeCarriedOutAfterTheWalk reproduces the stall parks two epics got on 2026-12-11, each a
// second after their planner's turn returned retry_node red. The built-in epic's red node, an evidence node at base,
// fails with R1 judged undetermined, and parks the epic with a node park. The planner's turn answers the park with
// retry_node red. The pass after the turn finds the epic at rest on its parked run, so it walks nothing for it, and
// then passes the planner, which carries the retry out: red runs again at its next attempt and the park ends. Nothing
// of the new attempt is stored yet, no revision, host call or evidence run, since the walk that prepares and starts it
// is the next pass's. The stall check of the pass that carried the retry out reads those rows, which no walk decided
// on, and leaves the epic as it is: it gets no stall and no stall park. The next pass prepares red and starts R1's
// evidence run at the new attempt, and a pass while that run waits adds no stall either.
func TestEpicStallMisfireRetriedNodeCarriedOutAfterTheWalk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// This case explicitly requests an evidence node for the retried capture.
	flow := strings.Replace(
		builtinPin(t).Text,
		"nodes:\n",
		"nodes:\n  - id: red\n    kind: evidence\n    at: base\n",
		1,
	)
	w := newIntegrateWorld(t, pinnedTo(flowPin(t, flow)), viaRunnerPass())
	planner, ok := w.runner.planner.(*fakePlanner)
	if !ok {
		t.Fatalf("planner = %T, want the world's *fakePlanner", w.runner.planner)
	}

	w.pass()
	first := workID(t, w.s, "red", "R1")
	if err := w.s.RecordEvidenceCapture(ctx, first, store.EvidenceCapture{At: runClock()}); err != nil {
		t.Fatalf("RecordEvidenceCapture %s: %v", first, err)
	}
	undetermined := store.EvidenceVerdict{
		Verdict: evidence.VerdictUndetermined, Reason: "the log shows no census output", At: runClock(),
	}
	if err := w.s.RecordEvidenceVerdict(ctx, first, undetermined); err != nil {
		t.Fatalf("RecordEvidenceVerdict %s: %v", first, err)
	}
	w.pass()
	if row := epicOf(t, w.s); row.ParkClass != store.ParkClassNode || row.Parked == "" {
		t.Fatalf("park after red failed = %q (class %q), want the node park of red", row.Parked, row.ParkClass)
	}
	if red := runAt(t, w.s, "red"); red.State != store.NodeParked {
		t.Fatalf("red = %+v, want it parked", red)
	}

	completeTurn(t, w.s, store.PlannerTurnResult{
		Decisions: []string{}, Outline: "rerun red", Outcome: "wait",
		Actions: []store.EpicActionInput{{
			Kind: store.ActionRetryNode, Node: "red", Reason: "the capture ran before the census file was there",
		}},
	})
	planner.afterPass = func() {
		planner.afterPass = nil
		carryOutPending(t, w.s)
	}
	w.runner.Pass(ctx)
	if planner.afterPass != nil {
		t.Fatal("the pass did not pass the planner, so the retry was not carried out between its walk and stall check")
	}
	if w.logs.Len() > 0 {
		t.Fatalf("pass logged an error: %s", w.logs.String())
	}
	red := runAt(t, w.s, "red")
	if red.State != store.NodeRunning || red.Attempt != 1 || red.Revision != "" {
		t.Fatalf("red after the retry = %+v, want it running at attempt 1, not yet prepared", red)
	}
	second := workID(t, w.s, "red", "R1")
	if _, err := w.s.EvidenceRun(ctx, second); err == nil || second == first {
		t.Fatalf("evidence run %s of the new attempt (first attempt's is %s): read error %v; want it not yet stored",
			second, first, err)
	}
	requireNoMisfire(t, w.s, 0, "the pass that carried the retry of red out")

	w.pass()
	if red = runAt(t, w.s, "red"); red.State != store.NodeRunning || red.Revision != w.base {
		t.Fatalf("red after the next pass = %+v, want it running, prepared at the base %s", red, w.base)
	}
	run, err := w.s.EvidenceRun(ctx, second)
	if err != nil || run.Item != "R1" || run.Phase != evidence.PhaseRed || !evidenceRunning(run) {
		t.Fatalf("evidence run of the new attempt = %+v, %v; want R1's red run, not ended", run, err)
	}
	calls := w.fakes.evidence.calls
	if last := calls[len(calls)-1]; last.id != second || !last.retried {
		t.Fatalf("last evidence start = %+v, want the run %s of the new attempt, started as retried", last, second)
	}
	requireNoMisfire(t, w.s, 0, "the pass that started the retried red's evidence run")

	w.pass()
	requireNoMisfire(t, w.s, 0, "a pass while the retried red's evidence run waits")
}

// TestEpicStallMisfireEpicWrittenBetweenTheWalkAndTheStallCheck checks that an epic a write changes once the pass's walk
// has decided on it is not judged for a stall in that pass, whatever the write leaves: the pass has not decided on the
// rows the epic has now. The owner pauses and resumes the epic as the planner is passed, which is between the walk and
// the stall check, and leaves it as idle as it was. The pass gives it no stall. The next pass decides on the rows as
// they are, finds the epic idle and gives it its stall, so an idle epic is still caught.
func TestEpicStallMisfireEpicWrittenBetweenTheWalkAndTheStallCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	rig := newStallRig(t)
	rig.wake.edit = stallOpenTask
	rig.planner.afterPass = func() {
		rig.planner.afterPass = nil
		owner := store.Maker{By: store.MakerOwner}
		if err := rig.store.PauseEpic(ctx, runEpic, owner, runClock()); err != nil {
			t.Fatalf("PauseEpic: %v", err)
		}
		if err := rig.store.ResumeEpic(ctx, runEpic, owner, runClock()); err != nil {
			t.Fatalf("ResumeEpic: %v", err)
		}
	}
	rig.runner.Pass(ctx)
	if rig.planner.afterPass != nil {
		t.Fatal("the pass did not pass the planner, so the epic was not written between its walk and stall check")
	}
	requireNoMisfire(t, rig.store, 0, "the pass the epic was written in")

	rig.runner.Pass(ctx)
	if got := stallCausesOf(t, rig.store); len(got) != 1 || got[0] != stallWakeCause {
		t.Errorf("stall causes after the next pass = %q, want the one stall %q: the idle epic is caught", got,
			stallWakeCause)
	}
}
