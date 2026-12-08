package interpret

import (
	"context"
	"slices"
	"sync"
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

// gathererRiskGatherers is the Gatherers of the orphan test: it records each epic it is woken for.
type gathererRiskGatherers struct {
	mu    sync.Mutex
	epics []string
}

// Wake records epic.
func (g *gathererRiskGatherers) Wake(_ context.Context, epic string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epics = append(g.epics, epic)
}

// woken returns the epics woken, in order.
func (g *gathererRiskGatherers) woken() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.epics)
}

// TestGathererRiskOrphanIsReleasedToWaiting leaves a brief gathering under a gatherer that has ended, with its capture
// ended and delivered and the brief never settled, so nothing works on it, under a runner with gatherers to wake. The
// pass sends the brief back to waiting with no gatherer and wakes the epic's gatherers rather than stalling the epic,
// and the ended gatherer's end stays in the brief's history for the next gatherer. The flow then reads the brief as
// waiting for a gatherer, under way, and not as one nothing works on.
func TestGathererRiskOrphanIsReleasedToWaiting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gatherers := &gathererRiskGatherers{}
	rig := newStallRig(t, func(cfg *Config) { cfg.Gatherers = gatherers })
	rig.wake.edit = stallOpenTask
	gathererDeliversCaptureEnded(true)(t, rig.store)

	rig.runner.Pass(ctx)

	run, err := rig.store.EvidenceRun(ctx, misfireWorkID)
	if err != nil || run.State != store.RunWaiting || run.Gatherer != "" {
		t.Fatalf("brief = %s held by %q, %v; want it waiting with no gatherer", run.State, run.Gatherer, err)
	}
	if woken := gatherers.woken(); !slices.Equal(woken, []string{runEpic}) {
		t.Fatalf("gatherers woken = %v, want the epic's once", woken)
	}
	requireNoMisfire(t, rig.store, 0, "the pass that sent the brief back")
	history, err := rig.store.BriefHistory(ctx, misfireWorkID)
	if err != nil {
		t.Fatalf("BriefHistory: %v", err)
	}
	if len(history.Gatherers) != 1 || history.Gatherers[0].Step != gathererDeliversStep ||
		history.Gatherers[0].EndReason != "done; its note says: "+gathererDeliversNote {
		t.Fatalf("brief history gatherers = %+v, want %s with its end", history.Gatherers, gathererDeliversStep)
	}
	underway := gathererDeliversUnderway(t, rig.store)
	if !slices.Equal(underway.Evidence, []string{misfireWorkID}) || len(underway.Unserved) != 0 {
		t.Fatalf("underway evidence %q, unserved %+v; want the brief under way, waiting for a gatherer",
			underway.Evidence, underway.Unserved)
	}
}
