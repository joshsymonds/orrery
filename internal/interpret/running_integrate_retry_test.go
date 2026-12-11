package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// runningRetryParked is the reason the running-retry test parks its epic with, so the failed Done gate's triage never
// starts while the planner has not retried the run.
const runningRetryParked = "epic not built: lint is not green"

// TestRunningIntegrateRetryEndsTheRunFailed: a Done gate that failed while its epic is parked gets no triage, so its
// batch keeps running. The planner's retry_node on that running batch records the triage of the failed gate as a
// change, and the next pass ends the batch failed, so it is no longer running.
func TestRunningIntegrateRetryEndsTheRunFailed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newIntegrateWorld(t)
	w.toGate()
	gate := workID(t, w.s, integrateBatch, "done 1")
	nodeEndCheck(t, w.s, gate, 1, "lint failed")
	trigger := store.NodeTrigger{ID: "workflow:park:" + runningRetryParked, Cause: runningRetryParked}
	if err := w.s.ParkEpicWaking(ctx, runEpic, runningRetryParked, trigger, runClock()); err != nil {
		t.Fatalf("ParkEpicWaking: %v", err)
	}
	w.pass()
	if n := triageStarts(w.fakes.steps); n != 0 {
		t.Fatalf("triage starts = %d while the epic is parked, want none", n)
	}
	if run := runAt(t, w.s, integrateBatch); run.State != store.NodeRunning {
		t.Fatalf("batch = %+v before the retry, want it still running", run)
	}

	w.carryOut(w.actionTurn(store.EpicActionInput{
		Kind: store.ActionRetryNode, Node: "integrate", Reason: "the lint gate failed and its triage never started",
	}))
	if got := triageOf(t, w.s, gate); got.Verdict != kinds.TriageChange {
		t.Fatalf("triage = %+v after the retry, want a change", got)
	}
	w.pass()

	run := runAt(t, w.s, integrateBatch)
	if run.State != store.NodeEnded || run.Outcome != outcomeFailed {
		t.Errorf("batch = %+v, want ended failed", run)
	}
	if !strings.Contains(run.Output, "triage: change: the planner's retry_node of node integrate") {
		t.Errorf("batch output = %q, want the triage the retry recorded", run.Output)
	}
	if n := triageStarts(w.fakes.steps); n != 0 {
		t.Errorf("triage starts = %d, want none: the retry's triage was recorded, not started", n)
	}
}
