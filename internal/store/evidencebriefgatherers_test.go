package store

import (
	"context"
	"testing"
)

// crashedLeft returns how a gatherer that crashed with end ends, as enginehost reads its step's end, having been given
// the briefs given.
func crashedLeft(end string, given ...string) GathererLeft {
	return GathererLeft{Given: given, Crash: end, Ending: end + ": claude exited 1"}
}

// TestEndEvidenceGathererComparesEachBriefWithTheGatherersGivenIt: a brief a crashed gatherer held goes back to waiting
// until a gatherer given that same brief crashes the way an earlier gatherer given it did. Each brief is compared only
// with the gatherers it was given, so a brief filed after another brief's first crash is not ended on that crash, and a
// crash that repeats one before the one before it ends the brief too. A gatherer a restart ended records no crash.
func TestEndEvidenceGathererComparesEachBriefWithTheGatherersGivenIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-old")
	settleEndGathererLeft(t, s, settleGatherer, crashedLeft("failed", "brief-old"))

	late := newRun("brief-new", runCreatedAt())
	late.State = RunWaiting
	if err := s.AddEvidenceRun(ctx, late); err != nil {
		t.Fatalf("AddEvidenceRun brief-new: %v", err)
	}
	gatherers := []string{"settle-g2", "settle-g3", "settle-g4", "settle-g5"}
	settleStartGatherer(t, s, gatherers[0])
	released := settleEndGathererLeft(t, s, gatherers[0], crashedLeft("failed", "brief-old", "brief-new"))
	if ids := settleIDs(released); len(ids) != 1 || ids[0] != "brief-new" {
		t.Fatalf("second gatherer's end released %v, want only brief-new, whose first crash this was", ids)
	}
	old := settleWant(t, s, "brief-old", runEnded, gatherers[0], "")
	want := "its gatherer settle-g2 ended failed: claude exited 1 holding it with no capture, as gatherer " +
		settleGatherer + ", given it before, crashed failed too, so the gatherers made no progress on it"
	if old.NotCaptured != want {
		t.Fatalf("brief-old not captured %q, want %q", old.NotCaptured, want)
	}

	ends := []struct {
		name string
		left GathererLeft
		want int
	}{
		{"a restart's end", GathererLeft{Given: []string{"brief-new"}}, 1},
		{"a crash unlike every earlier one", crashedLeft("checks_failed", "brief-new"), 1},
		{"a crash that repeats one before the one before it", crashedLeft("failed", "brief-new"), 0},
	}
	for i, end := range ends {
		settleStartGatherer(t, s, gatherers[i+1])
		if ids := settleIDs(settleEndGathererLeft(t, s, gatherers[i+1], end.left)); len(ids) != end.want {
			t.Fatalf("%s released %v, want %d briefs", end.name, ids, end.want)
		}
	}
	brief := settleWant(t, s, "brief-new", runEnded, gatherers[3], "")
	want = "its gatherer settle-g5 ended failed: claude exited 1 holding it with no capture, as gatherer settle-g2, " +
		"given it before, crashed failed too, so the gatherers made no progress on it"
	if brief.NotCaptured != want {
		t.Fatalf("brief-new not captured %q, want %q", brief.NotCaptured, want)
	}
}
