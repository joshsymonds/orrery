package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// settleGatherer and settleNextGatherer are the gatherer steps the settle tests start, one after the other.
const (
	settleGatherer     = "settle-gatherer"
	settleNextGatherer = "settle-next-gatherer"
	settleCapture      = "settle-capture"
)

// settleAt returns the time the settle tests end gatherers, captures and briefs at.
func settleAt() time.Time {
	return time.Unix(1700000100, 0)
}

// settleStartGatherer starts step as the gatherer of runEpic, which takes each waiting brief, and fails the test unless the
// gatherer is recorded under step.
func settleStartGatherer(t *testing.T, s *Store, step string) {
	t.Helper()
	gatherer, err := s.StartEvidenceGatherer(context.Background(), runEpic, step, runCreatedAt())
	if err != nil {
		t.Fatalf("StartEvidenceGatherer %s: %v", step, err)
	}
	if gatherer.Step != step || gatherer.Epic != runEpic {
		t.Fatalf("StartEvidenceGatherer %s = %+v, want step %s of epic %s", step, gatherer, step, runEpic)
	}
}

// settleSeed stores a waiting brief for each id in s and starts settleGatherer, which takes them all.
func settleSeed(t *testing.T, s *Store, ids ...string) {
	t.Helper()
	ctx := context.Background()
	for _, id := range ids {
		brief := newRun(id, runCreatedAt())
		brief.State = RunWaiting
		if err := s.AddEvidenceRun(ctx, brief); err != nil {
			t.Fatalf("AddEvidenceRun %s: %v", id, err)
		}
	}
	settleStartGatherer(t, s, settleGatherer)
}

// settleAddCapture stores id as a running capture by settleGatherer, at the briefs' commit, started for briefs.
func settleAddCapture(t *testing.T, s *Store, id string, briefs ...string) {
	t.Helper()
	settleAddCaptureOf(t, s, id, settleGatherer, []string{"go", "test"}, briefs...)
}

// settleAddCaptureOf stores id as a running capture of argv by step, at the briefs' commit, started for briefs.
func settleAddCaptureOf(t *testing.T, s *Store, id, step string, argv []string, briefs ...string) {
	t.Helper()
	if err := s.AddCapture(context.Background(), Capture{
		ID: id, Epic: runEpic, Repository: "/repo", Step: step, Role: "evidence gatherer", Runner: "local",
		Commit: "abc1234", Argv: argv, Briefs: briefs, Limit: 60, Created: runCreatedAt(),
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", id, err)
	}
}

// settleEndGatherer ends step, the running gatherer of runEpic, as a gatherer that crashed ends, so every brief it
// holds that no running capture answers goes back to waiting, and returns those briefs.
func settleEndGatherer(t *testing.T, s *Store, step string) []EvidenceRun {
	t.Helper()
	return settleEndGathererLeft(t, s, step, GathererLeft{})
}

// settleEndGathererLeft ends step, the running gatherer of runEpic, as left says, and returns the briefs its end sent
// back to waiting.
func settleEndGathererLeft(t *testing.T, s *Store, step string, left GathererLeft) []EvidenceRun {
	t.Helper()
	released, err := s.EndEvidenceGatherer(context.Background(), runEpic, step, left, settleAt())
	if err != nil {
		t.Fatalf("EndEvidenceGatherer %s: %v", step, err)
	}
	return released
}

// settleEndCapture ends settleCapture as end says, then settles its briefs, and returns the runs the settle moved.
func settleEndCapture(t *testing.T, s *Store, end EvidenceCapture) []EvidenceRun {
	t.Helper()
	return settleEndCaptureOf(t, s, settleCapture, end)
}

// settleEndCaptureOf ends the capture id as end says, then settles its briefs, and returns the runs the settle moved.
func settleEndCaptureOf(t *testing.T, s *Store, id string, end EvidenceCapture) []EvidenceRun {
	t.Helper()
	end.At = settleAt()
	if err := s.RecordCaptureEnd(context.Background(), id, end); err != nil {
		t.Fatalf("RecordCaptureEnd %s: %v", id, err)
	}
	moved, err := s.SettleCaptureBriefs(context.Background(), id, settleAt())
	if err != nil {
		t.Fatalf("SettleCaptureBriefs %s: %v", id, err)
	}
	return moved
}

// settleWant fails the test unless the run with id is stored in state, held by gatherer, with capture attached.
func settleWant(t *testing.T, s *Store, id, state, gatherer, capture string) EvidenceRun {
	t.Helper()
	run, err := s.EvidenceRun(context.Background(), id)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", id, err)
	}
	if run.State != state || run.Gatherer != gatherer || run.Capture != capture {
		t.Fatalf("run %s = state %q gatherer %q capture %q, want %q %q %q",
			id, run.State, run.Gatherer, run.Capture, state, gatherer, capture)
	}
	return run
}

// settleIDs returns the ids of runs, in order.
func settleIDs(runs []EvidenceRun) []string {
	ids := make([]string, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	return ids
}

// TestEndEvidenceGathererKeepsABriefARunningCaptureAnswers ends a gatherer that holds two briefs while a capture it
// started for the first still runs. The first stays gathering for its capture; only the second goes back to waiting.
func TestEndEvidenceGathererKeepsABriefARunningCaptureAnswers(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-answered", "brief-unanswered")
	settleAddCapture(t, s, settleCapture, "brief-answered")

	released := settleEndGatherer(t, s, settleGatherer)

	if ids := settleIDs(released); len(ids) != 1 || ids[0] != "brief-unanswered" {
		t.Fatalf("EndEvidenceGatherer released %v, want only brief-unanswered", ids)
	}
	settleWant(t, s, "brief-answered", RunGathering, settleGatherer, "")
	settleWant(t, s, "brief-unanswered", RunWaiting, "", "")
}

// TestSettleCaptureBriefsAttachesACaptureWhoseGathererEnded ends the gatherer while its capture runs, then ends the capture
// with a failing exit, which a red run captures. The settle attaches the capture to the brief, which moves to judging
// with the capture's exit and log, and a second settle moves nothing.
func TestSettleCaptureBriefsAttachesACaptureWhoseGathererEnded(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleEndGatherer(t, s, settleGatherer)

	moved := settleEndCapture(t, s, EvidenceCapture{Exit: 1, LogHash: "sha256-log", LogBytes: 10})

	if ids := settleIDs(moved); len(ids) != 1 || ids[0] != "brief-1" {
		t.Fatalf("SettleCaptureBriefs moved %v, want brief-1", ids)
	}
	run := settleWant(t, s, "brief-1", "judging", settleGatherer, settleCapture)
	if run.Exit != 1 || run.LogHash != "sha256-log" || run.NotCaptured != "" {
		t.Fatalf("run brief-1 = exit %d log %q not captured %q, want the capture's exit 1 and log, captured",
			run.Exit, run.LogHash, run.NotCaptured)
	}
	again, err := s.SettleCaptureBriefs(context.Background(), settleCapture, settleAt())
	if err != nil || len(again) != 0 {
		t.Fatalf("second SettleCaptureBriefs = %v, %v, want nothing moved", settleIDs(again), err)
	}
}

// TestSettleCaptureBriefsAttachesWhileItsGathererRuns ends a capture while the gatherer that started it still runs. The
// brief takes the capture all the same, so the gatherer need not attach it.
func TestSettleCaptureBriefsAttachesWhileItsGathererRuns(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")

	settleEndCapture(t, s, EvidenceCapture{})

	settleWant(t, s, "brief-1", "judging", settleGatherer, settleCapture)
}

// TestSettleCaptureBriefsReleasesABriefItsTimedOutCaptureLeft ends the gatherer while its capture runs, then times the
// capture out. The brief, which no one answers now, goes back to waiting, so the next gatherer takes it.
func TestSettleCaptureBriefsReleasesABriefItsTimedOutCaptureLeft(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleEndGatherer(t, s, settleGatherer)

	moved := settleEndCapture(t, s, EvidenceCapture{TimedOut: true})

	if ids := settleIDs(moved); len(ids) != 1 || ids[0] != "brief-1" {
		t.Fatalf("SettleCaptureBriefs moved %v, want brief-1", ids)
	}
	settleWant(t, s, "brief-1", RunWaiting, "", "")
}

// TestSettleCaptureBriefsLeavesAFailedCaptureToItsRunningGatherer times out a capture while the gatherer that started it
// still runs. The brief stays with that gatherer, which is told the capture ended and chooses what comes next.
func TestSettleCaptureBriefsLeavesAFailedCaptureToItsRunningGatherer(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")

	moved := settleEndCapture(t, s, EvidenceCapture{TimedOut: true})

	if len(moved) != 0 {
		t.Fatalf("SettleCaptureBriefs moved %v, want nothing", settleIDs(moved))
	}
	settleWant(t, s, "brief-1", RunGathering, settleGatherer, "")
}

// TestSettleCaptureBriefsLeavesAFailedCaptureToAnotherRunningCapture starts two captures for one brief and ends the
// gatherer, then times the first out. The brief stays gathering for the second capture.
func TestSettleCaptureBriefsLeavesAFailedCaptureToAnotherRunningCapture(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleAddCapture(t, s, "settle-capture-2", "brief-1")
	settleEndGatherer(t, s, settleGatherer)

	moved := settleEndCapture(t, s, EvidenceCapture{TimedOut: true})

	if len(moved) != 0 {
		t.Fatalf("SettleCaptureBriefs moved %v, want nothing", settleIDs(moved))
	}
	settleWant(t, s, "brief-1", RunGathering, settleGatherer, "")
}

// TestSettleCaptureBriefsEndsABriefWhoseCommandCapturedNothingAgain has each of two gatherers start the same command
// for a brief at its commit and end while it runs, and each capture times out. The first goes back to waiting for the
// next gatherer. The second repeats a capture that captured nothing, which made no progress: the brief takes it and
// ends not captured, with its reason and the earlier capture's, so no third gatherer is offered it.
func TestSettleCaptureBriefsEndsABriefWhoseCommandCapturedNothingAgain(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleEndGatherer(t, s, settleGatherer)
	settleEndCapture(t, s, EvidenceCapture{TimedOut: true})
	settleWant(t, s, "brief-1", RunWaiting, "", "")

	settleStartGatherer(t, s, settleNextGatherer)
	settleAddCaptureOf(t, s, "settle-capture-2", settleNextGatherer, []string{"go", "test"}, "brief-1")
	settleEndGatherer(t, s, settleNextGatherer)
	settleEndCaptureOf(t, s, "settle-capture-2", EvidenceCapture{TimedOut: true})

	run := settleWant(t, s, "brief-1", runEnded, settleNextGatherer, "settle-capture-2")
	want := notCapturedKilled + "; capture " + settleCapture + " of the same command at the same commit captured " +
		"nothing too (" + notCapturedKilled + "), so orrery offers the brief to no more gatherers"
	if run.NotCaptured != want {
		t.Fatalf("run brief-1 not captured = %q, want %q", run.NotCaptured, want)
	}
}

// TestSettleCaptureBriefsReoffersABriefWhoseCommandFailedAnotherWay has the second gatherer of a brief run the first's
// command again, and that capture captures nothing for another reason than the first: it was killed at its limit where
// the first could not start. Failing another way is progress, so the brief goes back to waiting for the next gatherer,
// and a third run of the command that fails as an earlier one did, its numbers and ids aside, ends the brief.
func TestSettleCaptureBriefsReoffersABriefWhoseCommandFailedAnotherWay(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleEndGatherer(t, s, settleGatherer)
	settleEndCapture(t, s, EvidenceCapture{NotCaptured: "could not start: grant 7f3a9c2b1e refused after 12s"})
	settleStartGatherer(t, s, settleNextGatherer)
	settleAddCaptureOf(t, s, "settle-capture-2", settleNextGatherer, []string{"go", "test"}, "brief-1")
	settleEndGatherer(t, s, settleNextGatherer)
	settleEndCaptureOf(t, s, "settle-capture-2", EvidenceCapture{TimedOut: true})
	settleWant(t, s, "brief-1", RunWaiting, "", "")

	const third = "settle-gatherer-3"
	settleStartGatherer(t, s, third)
	settleAddCaptureOf(t, s, "settle-capture-3", third, []string{"go", "test"}, "brief-1")
	settleEndGatherer(t, s, third)
	settleEndCaptureOf(t, s, "settle-capture-3",
		EvidenceCapture{NotCaptured: "could not start: grant 00aa11bb22 refused after 1m2s"})
	run := settleWant(t, s, "brief-1", runEnded, third, "settle-capture-3")
	if !strings.Contains(run.NotCaptured, "capture "+settleCapture+" of the same command at the same commit") {
		t.Fatalf("run brief-1 not captured = %q, want it ended as a repeat of %s", run.NotCaptured, settleCapture)
	}
}

// TestSettleCaptureBriefsReoffersABriefWhoseNewCommandCapturedNothing has the second gatherer of a brief start another
// command than the first's, which captured nothing, and that capture captures nothing too. The new command was
// progress, so the brief goes back to waiting for the next gatherer.
func TestSettleCaptureBriefsReoffersABriefWhoseNewCommandCapturedNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-1")
	settleAddCapture(t, s, settleCapture, "brief-1")
	settleEndGatherer(t, s, settleGatherer)
	settleEndCapture(t, s, EvidenceCapture{TimedOut: true})
	settleStartGatherer(t, s, settleNextGatherer)
	settleAddCaptureOf(t, s, "settle-capture-2", settleNextGatherer, []string{"go", "test", "-run", "TestX"}, "brief-1")
	settleEndGatherer(t, s, settleNextGatherer)

	settleEndCaptureOf(t, s, "settle-capture-2", EvidenceCapture{TimedOut: true})

	settleWant(t, s, "brief-1", RunWaiting, "", "")
}

// TestEndEvidenceGathererEndsTheBriefsItWasGivenWithItsReason ends a gatherer with a reason, as one that left its
// briefs on purpose ends. A brief it was given and holds with no capture ends not captured with that reason and no
// judge; a brief it holds that it was never given goes back to waiting, and one a running capture answers stays
// gathering.
func TestEndEvidenceGathererEndsTheBriefsItWasGivenWithItsReason(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	settleSeed(t, s, "brief-given", "brief-not-given", "brief-answered")
	settleAddCapture(t, s, settleCapture, "brief-answered")
	const reason = "left without a capture by its gatherer: R1's evidence needs amending"

	released := settleEndGathererLeft(t, s, settleGatherer, GathererLeft{
		Reason: reason, Given: []string{"brief-given", "brief-answered"},
	})

	if ids := settleIDs(released); len(ids) != 1 || ids[0] != "brief-not-given" {
		t.Fatalf("EndEvidenceGatherer released %v, want only brief-not-given", ids)
	}
	run := settleWant(t, s, "brief-given", runEnded, settleGatherer, "")
	if run.NotCaptured != reason || !run.Ended.Equal(settleAt()) || run.JudgeStep != "" || run.Verdict != "" {
		t.Fatalf("run brief-given = not captured %q ended %v judge %q verdict %q, want %q at %v with no judge",
			run.NotCaptured, run.Ended, run.JudgeStep, run.Verdict, reason, settleAt())
	}
	settleWant(t, s, "brief-not-given", RunWaiting, "", "")
	settleWant(t, s, "brief-answered", RunGathering, settleGatherer, "")
}
