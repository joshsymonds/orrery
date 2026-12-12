package interpret

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
)

// The gatherer step of the test epic that the GathererDelivers stall tests store, and the capture it starts for the
// brief misfireWorkID.
const (
	gathererDeliversStep    = "gatherer-delivers-step"
	gathererDeliversCapture = "gatherer-delivers-capture"
)

// gathererDeliversNote is the note the gatherer's return gave, which its end carries.
const gathererDeliversNote = "started gatherer-delivers-capture for the brief"

// gathererDeliversUnservedLines are the lines of a stall cause that name the brief misfireWorkID once nothing works on
// it: the gatherer that held it ended, and its capture ended with its end recorded and the brief never settled.
const gathererDeliversUnservedLines = "\nevidence runs nothing works on: each is held by a gatherer that has ended, and no " +
	"capture is running for it or waiting to be settled, so no judge starts for it:\n" +
	"- " + misfireWorkID + " (R1, green, at " + runBase + "): held by gatherer " + gathererDeliversStep +
	"; it ended done; its note says: " + gathererDeliversNote

// gathererDeliversTake stores the brief misfireWorkID of the test epic, a captured run of R1 in phase green at the
// epic's base, waiting, and starts gathererDeliversStep as the epic's gatherer, which takes it.
func gathererDeliversTake(t *testing.T, s *store.Store) {
	t.Helper()
	ctx := context.Background()
	run := store.EvidenceRun{
		ID: misfireWorkID, Epic: runEpic, Item: "R1", Revision: runBase, Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured, State: store.RunWaiting, Created: runClock(),
	}
	if err := s.AddEvidenceRun(ctx, run); err != nil {
		t.Fatalf("AddEvidenceRun: %v", err)
	}
	if _, err := s.StartEvidenceGatherer(ctx, runEpic, gathererDeliversStep, runClock()); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
}

// gathererDeliversCaptured is gathererDeliversTake, then gathererDeliversCapture started by the gatherer for the brief.
func gathererDeliversCaptured(t *testing.T, s *store.Store) {
	t.Helper()
	gathererDeliversTake(t, s)
	if err := s.AddCapture(context.Background(), store.Capture{
		ID: gathererDeliversCapture, Epic: runEpic, Repository: "/repo", Step: gathererDeliversStep,
		Role: "evidence gatherer", Runner: "box", Commit: runBase, Argv: []string{"go", "test", "./..."},
		Briefs: []string{misfireWorkID}, Limit: 60, Created: runClock(),
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
}

// gathererDeliversEnded is gathererDeliversCaptured, then the gatherer's end, done with gathererDeliversNote. The
// gatherer made progress and a running capture answers the brief, so the brief stays gathering for that capture.
func gathererDeliversEnded(t *testing.T, s *store.Store) {
	t.Helper()
	gathererDeliversCaptured(t, s)
	left := store.GathererLeft{Given: []string{misfireWorkID}, Ending: "done", Note: gathererDeliversNote}
	if _, err := s.EndEvidenceGatherer(
		context.Background(),
		runEpic,
		gathererDeliversStep,
		left,
		runClock(),
	); err != nil {
		t.Fatalf("EndEvidenceGatherer: %v", err)
	}
}

// gathererDeliversCaptureEnded is gathererDeliversEnded, then the capture's end stored. When recorded is set, the end is
// recorded in the capture's pending work too, with the brief never settled, which leaves the brief held by the ended gatherer
// with nothing in flight for it.
func gathererDeliversCaptureEnded(recorded bool) func(*testing.T, *store.Store) {
	return func(t *testing.T, s *store.Store) {
		t.Helper()
		ctx := context.Background()
		gathererDeliversEnded(t, s)
		if err := s.RecordCaptureEnd(ctx, gathererDeliversCapture, store.EvidenceCapture{At: runClock()}); err != nil {
			t.Fatalf("RecordCaptureEnd: %v", err)
		}
		if !recorded {
			return
		}
		if err := s.RecordWorkEnd(ctx, "capture", gathererDeliversCapture, runClock()); err != nil {
			t.Fatalf("RecordWorkEnd: %v", err)
		}
	}
}

// gathererDeliversUnderway returns the work the store holds as under way for the test epic.
func gathererDeliversUnderway(t *testing.T, s *store.Store) store.Underway {
	t.Helper()
	flow, err := s.EpicFlow(context.Background(), runEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	return flow.Underway
}

// TestGathererDeliversStallSeesAnOrphanedGatheringRun leaves a brief gathering under a gatherer that has ended, with its
// capture ended with its end recorded and the brief never settled, so nothing works on it. The epic's flow holds the brief as
// unserved, not under way, so the otherwise idle epic stalls, and the stall's cause names the brief, its gatherer and
// how that gatherer ended, which wakes the planner with the fact.
func TestGathererDeliversStallSeesAnOrphanedGatheringRun(t *testing.T) {
	t.Parallel()
	rig := newStallRig(t)
	rig.wake.edit = stallOpenTask
	gathererDeliversCaptureEnded(true)(t, rig.store)

	underway := gathererDeliversUnderway(t, rig.store)
	want := []store.UnservedRun{{
		ID: misfireWorkID, Item: "R1", Phase: evidence.PhaseGreen, Revision: runBase, Gatherer: gathererDeliversStep,
		Recorded: true, GathererEnd: "done; its note says: " + gathererDeliversNote,
	}}
	if len(underway.Evidence) != 0 || !reflect.DeepEqual(underway.Unserved, want) {
		t.Fatalf("underway evidence %q, unserved %+v; want none under way and %+v unserved", underway.Evidence,
			underway.Unserved, want)
	}

	rig.runner.Pass(context.Background())
	cause := stallWakeHead + gathererDeliversUnservedLines + stallWakeTasks
	if got := stallCausesOf(t, rig.store); !slices.Equal(got, []string{cause}) {
		t.Fatalf("stall causes = %q, want the one stall %q", got, cause)
	}
}

// TestGathererDeliversHealthyGathererCountsAsUnderway checks that a brief something works on keeps an otherwise idle
// epic from stalling: one its running gatherer holds with no capture yet, one whose gatherer ended while the capture it
// started still runs, as a capture queued for its grant does, and one whose capture has ended and has not recorded its end
// yet, whose briefs are settled before that end is recorded. Each is under way, and none is unserved.
func TestGathererDeliversHealthyGathererCountsAsUnderway(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		stage func(*testing.T, *store.Store)
	}{
		{name: "a running gatherer with no capture yet", stage: gathererDeliversTake},
		{name: "a running gatherer with its capture running", stage: gathererDeliversCaptured},
		{name: "an ended gatherer with its capture running", stage: gathererDeliversEnded},
		{
			name:  "an ended gatherer with its capture ended and its end not yet recorded",
			stage: gathererDeliversCaptureEnded(false),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newStallRig(t)
			rig.wake.edit = stallOpenTask
			tc.stage(t, rig.store)

			underway := gathererDeliversUnderway(t, rig.store)
			if !slices.Equal(underway.Evidence, []string{misfireWorkID}) || len(underway.Unserved) != 0 {
				t.Fatalf("underway evidence %q, unserved %+v; want the brief under way and none unserved",
					underway.Evidence, underway.Unserved)
			}
			rig.runner.Pass(context.Background())
			requireNoMisfire(t, rig.store, 0, "a pass with the brief served")
		})
	}
}
