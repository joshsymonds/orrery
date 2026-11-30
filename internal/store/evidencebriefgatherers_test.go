package store

import (
	"context"
	"testing"
)

// endedLeft returns how a gatherer ends that did not restart, with ending as its step's end and reason, having been given
// the briefs given. It gives no note, as a gatherer that ended other than done gives none.
func endedLeft(ending string, given ...string) GathererLeft {
	return GathererLeft{Given: given, Ending: ending}
}

// TestEndEvidenceGathererEndsAGivenBriefOnlyWhenItsGathererMadeNoProgress: a brief a gatherer was given and holds ends not
// captured when the gatherer made no progress and did not restart, however it ended. A brief filed after a gatherer
// started, which it was never given, goes back to waiting, and so does one a restart ended. A gatherer that made progress
// hands each brief it holds on, past three gatherers that ended alike or differently, until one ends without progress.
func TestEndEvidenceGathererEndsAGivenBriefOnlyWhenItsGathererMadeNoProgress(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-old")
	settleEndGathererLeft(t, s, settleGatherer, endedLeft("failed: claude exited 1", "brief-old"))

	old := settleWant(t, s, "brief-old", runEnded, "", "")
	want := "evidence gatherer " + settleGatherer + " ended (failed: claude exited 1) having started, attached, joined or " +
		"left no brief"
	if old.NotCaptured != want {
		t.Fatalf("brief-old not captured %q, want %q", old.NotCaptured, want)
	}

	late := newRun("brief-new", runCreatedAt())
	late.State = RunWaiting
	if err := s.AddEvidenceRun(ctx, late); err != nil {
		t.Fatalf("AddEvidenceRun brief-new: %v", err)
	}
	gatherers := []string{"settle-g2", "settle-g3", "settle-g4", "settle-g5", "settle-g6", "settle-g7"}
	settleStartGatherer(t, s, gatherers[0])
	first := endedLeft("failed: claude exited 1")
	if ids := settleIDs(settleEndGathererLeft(t, s, gatherers[0], first)); len(ids) != 1 || ids[0] != "brief-new" {
		t.Fatalf("gatherer never given brief-new released %v, want only brief-new", ids)
	}

	settleStartGatherer(t, s, gatherers[1])
	restarted := GathererLeft{Given: []string{"brief-new"}, Restarted: true, Ending: "engine_restarted"}
	if ids := settleIDs(settleEndGathererLeft(t, s, gatherers[1], restarted)); len(ids) != 1 || ids[0] != "brief-new" {
		t.Fatalf("restarted gatherer released %v, want only brief-new", ids)
	}

	endings := []string{"failed: claude exited 1", "checks_failed: the gate failed", "failed: claude exited 1"}
	for i, ending := range endings {
		step := gatherers[2+i]
		settleStartGatherer(t, s, step)
		if err := s.MarkEvidenceGathererProgress(ctx, step); err != nil {
			t.Fatalf("MarkEvidenceGathererProgress %s: %v", step, err)
		}
		if ids := settleIDs(settleEndGathererLeft(t, s, step, endedLeft(ending, "brief-new"))); len(ids) != 1 ||
			ids[0] != "brief-new" {
			t.Fatalf("progressed gatherer %s released %v, want only brief-new", step, ids)
		}
	}

	settleStartGatherer(t, s, gatherers[5])
	last := endedLeft("failed: claude exited 1", "brief-new")
	if ids := settleIDs(settleEndGathererLeft(t, s, gatherers[5], last)); len(ids) != 0 {
		t.Fatalf("gatherer without progress released %v, want no brief back to waiting", ids)
	}
	brief := settleWant(t, s, "brief-new", runEnded, "", "")
	want = "evidence gatherer " + gatherers[5] + " ended (failed: claude exited 1) having started, attached, joined or " +
		"left no brief"
	if brief.NotCaptured != want {
		t.Fatalf("brief-new not captured %q, want %q", brief.NotCaptured, want)
	}
}
