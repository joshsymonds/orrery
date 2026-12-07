package interpret

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// gathererRiskStartFailure is the reason the GathererRisk stall tests record for the epic's failed gatherer start.
const gathererRiskStartFailure = "start gatherer of epic " + runEpic + ": agent evidence-agent is not installed"

// gathererRiskWaiting stores the brief misfireWorkID of the test epic, a captured run of R1 in phase green at the epic's
// base, waiting with no gatherer, filed at filed.
func gathererRiskWaiting(t *testing.T, s *store.Store, filed time.Time) {
	t.Helper()
	if err := s.AddEvidenceRun(context.Background(), store.EvidenceRun{
		ID: misfireWorkID, Epic: runEpic, Item: "R1", Revision: runBase, Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured, State: store.RunWaiting, Created: filed,
	}); err != nil {
		t.Fatalf("AddEvidenceRun: %v", err)
	}
}

// TestGathererRiskWaitingRunPastAFailedStartReachesTheStallCause leaves a brief waiting with no gatherer running for
// it, and records a failed gatherer start of the epic after the brief was filed. The brief is not under way, so the
// otherwise idle epic stalls, and the stall's cause names it with the failed start, which wakes the planner with the
// fact. A brief filed after that failure waits for the next start, so it is under way and the epic does not stall.
func TestGathererRiskWaitingRunPastAFailedStartReachesTheStallCause(t *testing.T) {
	t.Parallel()
	failedAt := runClock().Add(time.Minute)

	t.Run("filed before the failed start", func(t *testing.T) {
		t.Parallel()
		rig := newStallRig(t)
		rig.wake.edit = stallOpenTask
		gathererRiskWaiting(t, rig.store, runClock())
		if err := rig.store.RecordGathererStartFailure(
			context.Background(), runEpic, gathererRiskStartFailure, failedAt,
		); err != nil {
			t.Fatalf("RecordGathererStartFailure: %v", err)
		}

		rig.runner.Pass(context.Background())
		failed := failedAt.UTC().Format(time.RFC3339)
		cause := stallWakeHead + "\nevidence runs that wait for a gatherer: the last start of a gatherer for the epic " +
			"failed after each was filed, no gatherer has started since, and the gatherers try the start again:\n" +
			"- " + misfireWorkID + " (R1, green, at " + runBase + "): the start failed at " + failed + ": " +
			gathererRiskStartFailure + stallWakeTasks
		if got := stallCausesOf(t, rig.store); !slices.Equal(got, []string{cause}) {
			t.Fatalf("stall causes = %q, want the one stall %q", got, cause)
		}
	})

	t.Run("filed after the failed start", func(t *testing.T) {
		t.Parallel()
		rig := newStallRig(t)
		rig.wake.edit = stallOpenTask
		if err := rig.store.RecordGathererStartFailure(
			context.Background(), runEpic, gathererRiskStartFailure, failedAt,
		); err != nil {
			t.Fatalf("RecordGathererStartFailure: %v", err)
		}
		gathererRiskWaiting(t, rig.store, failedAt.Add(time.Second))

		rig.runner.Pass(context.Background())
		requireNoMisfire(t, rig.store, 0, "a pass with the brief filed after the failed start")
	})
}
