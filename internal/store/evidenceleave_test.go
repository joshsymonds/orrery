package store

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// The brief the leave tests hold, and the gatherer steps that take it: leaveFirst takes it first, and leaveSecond starts
// after leaveFirst ends.
const (
	leaveBrief  = "brief-1"
	leaveFirst  = "leave-gatherer-1"
	leaveSecond = "leave-gatherer-2"
)

// leaveStep returns the step of the n-th gatherer a leave test starts.
func leaveStep(n int) string {
	return fmt.Sprintf("leave-gatherer-%d", n)
}

// leaveCaptureID returns the id of the capture the n-th gatherer of a leave test starts.
func leaveCaptureID(n int) string {
	return fmt.Sprintf("leave-capture-%d", n)
}

// leaveSeed stores leaveBrief as a waiting captured run.
func leaveSeed(t *testing.T, s *Store) {
	t.Helper()
	brief := newRun(leaveBrief, runCreatedAt())
	brief.State = RunWaiting
	if err := s.AddEvidenceRun(t.Context(), brief); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", leaveBrief, err)
	}
}

// leaveRun returns leaveBrief as stored, and fails the test when it cannot be read.
func leaveRun(t *testing.T, s *Store) EvidenceRun {
	t.Helper()
	run, err := s.EvidenceRun(t.Context(), leaveBrief)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", leaveBrief, err)
	}
	return run
}

// leaveGatherer returns the gatherer of step as stored, and fails the test when step has none.
func leaveGatherer(t *testing.T, s *Store, step string) EvidenceGatherer {
	t.Helper()
	gatherer, found, err := s.EvidenceGathererOf(t.Context(), step)
	if err != nil || !found {
		t.Fatalf("EvidenceGathererOf %s = found %t, err %v", step, found, err)
	}
	return gatherer
}

// leaveUnchanged fails the test unless the brief and the gatherer step of gatherer read back as run and gatherer.
func leaveUnchanged(t *testing.T, s *Store, run EvidenceRun, gatherer EvidenceGatherer) {
	t.Helper()
	if got := leaveRun(t, s); !reflect.DeepEqual(got, run) {
		t.Fatalf("brief after a refused leave = %+v, want %+v", got, run)
	}
	if got := leaveGatherer(t, s, gatherer.Step); !reflect.DeepEqual(got, gatherer) {
		t.Fatalf("gatherer %s after a refused leave = %+v, want %+v", gatherer.Step, got, gatherer)
	}
}

// TestBriefLeftByJudgement holds one brief for five gatherers in turn. Each starts a capture for it, ends while the capture
// runs, and then the capture times out: the brief goes back to waiting after each, counting the gatherers that left it, and
// the next gatherer takes it. BriefHistory then lists the five gatherers, oldest first, and the five failed captures.
func TestBriefLeftByJudgement(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	const gatherers = 5
	for n := 1; n <= gatherers; n++ {
		step := leaveStep(n)
		settleStartGatherer(t, s, step)
		settleAddCaptureBy(t, s, leaveCaptureID(n), step, leaveBrief)
		settleEndGatherer(t, s, step)
		moved := settleEndNamedCapture(t, s, leaveCaptureID(n), EvidenceCapture{TimedOut: true})
		if ids := settleIDs(moved); len(ids) != 1 || ids[0] != leaveBrief {
			t.Fatalf("SettleCaptureBriefs moved %v, want %s", ids, leaveBrief)
		}
		settleWant(t, s, leaveBrief, RunWaiting, "", n, "")
	}

	history, err := s.BriefHistory(t.Context(), leaveBrief)
	if err != nil {
		t.Fatalf("BriefHistory: %v", err)
	}
	if len(history.Gatherers) != gatherers || len(history.Captures) != gatherers {
		t.Fatalf("BriefHistory = %d gatherers and %d captures, want %d of each",
			len(history.Gatherers), len(history.Captures), gatherers)
	}
	for i, gatherer := range history.Gatherers {
		if gatherer.Step != leaveStep(i+1) || gatherer.EndReason != "returned" || gatherer.Ended.IsZero() {
			t.Fatalf("BriefHistory gatherer %d = %+v, want ended gatherer %s that returned",
				i, gatherer, leaveStep(i+1))
		}
	}
	for i, capture := range history.Captures {
		if capture.ID != leaveCaptureID(i+1) || capture.NotCaptured != notCapturedKilled {
			t.Fatalf("BriefHistory capture %d = %s not captured %q, want %s killed at its limit",
				i, capture.ID, capture.NotCaptured, leaveCaptureID(i+1))
		}
	}
}

// TestBriefLeftByJudgementLeaveEndsWithReason has the gatherer that holds a brief leave it with a reason. The brief ends not
// captured with the reason naming the gatherer, no gatherer holds it, and the gatherer records that it made progress.
func TestBriefLeftByJudgementLeaveEndsWithReason(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)

	left, err := s.LeaveEvidenceBriefs(
		t.Context(), runEpic, leaveFirst, "the fixture is missing", []string{leaveBrief}, settleAt(),
	)
	if err != nil {
		t.Fatalf("LeaveEvidenceBriefs: %v", err)
	}
	if ids := settleIDs(left); len(ids) != 1 || ids[0] != leaveBrief {
		t.Fatalf("LeaveEvidenceBriefs = %v, want %s", ids, leaveBrief)
	}
	want := "left by evidence gatherer " + leaveFirst + ": the fixture is missing"
	run := leaveRun(t, s)
	if run.State != runEnded || run.NotCaptured != want || run.Gatherer != "" || !run.Ended.Equal(settleAt()) {
		t.Fatalf("brief = state %q not captured %q gatherer %q ended %v, want ended with %q, held by none, at %v",
			run.State, run.NotCaptured, run.Gatherer, run.Ended, want, settleAt())
	}
	if !reflect.DeepEqual(left[0], run) {
		t.Fatalf("LeaveEvidenceBriefs returned %+v, want the brief as stored %+v", left[0], run)
	}
	if !leaveGatherer(t, s, leaveFirst).Progress {
		t.Fatalf("gatherer %s did not record progress", leaveFirst)
	}
}

// TestBriefLeftByJudgementEmptyReasonChangesNothing refuses a leave with no reason. The gatherer holding the brief is still
// running, and neither the brief nor the gatherer changes.
func TestBriefLeftByJudgementEmptyReasonChangesNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)
	run, gatherer := leaveRun(t, s), leaveGatherer(t, s, leaveFirst)

	_, err := s.LeaveEvidenceBriefs(t.Context(), runEpic, leaveFirst, "", []string{leaveBrief}, settleAt())

	if !errors.Is(err, ErrEvidenceState) {
		t.Fatalf("LeaveEvidenceBriefs with no reason = %v, want ErrEvidenceState", err)
	}
	leaveUnchanged(t, s, run, gatherer)
}

// TestBriefLeftByJudgementHeldByAnotherStepChangesNothing has a gatherer end with a capture running for the brief, so the
// brief stays gathering for that gatherer. A later gatherer that tries to leave it is refused, and neither changes.
func TestBriefLeftByJudgementHeldByAnotherStepChangesNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)
	settleAddCaptureBy(t, s, leaveCaptureID(1), leaveFirst, leaveBrief)
	settleEndGatherer(t, s, leaveFirst)
	settleStartGatherer(t, s, leaveSecond)
	settleWant(t, s, leaveBrief, RunGathering, leaveFirst, 0, "")
	run, gatherer := leaveRun(t, s), leaveGatherer(t, s, leaveSecond)

	_, err := s.LeaveEvidenceBriefs(t.Context(), runEpic, leaveSecond, "reason", []string{leaveBrief}, settleAt())

	if !errors.Is(err, ErrEvidenceState) {
		t.Fatalf("LeaveEvidenceBriefs of a brief another gatherer holds = %v, want ErrEvidenceState", err)
	}
	leaveUnchanged(t, s, run, gatherer)
}

// TestBriefLeftByJudgementNotRunningChangesNothing refuses a leave from a step that is not the running gatherer: one that has
// ended, and one that never started. Neither changes the brief.
func TestBriefLeftByJudgementNotRunningChangesNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)
	settleAddCaptureBy(t, s, leaveCaptureID(1), leaveFirst, leaveBrief)
	settleEndGatherer(t, s, leaveFirst)
	run, gatherer := leaveRun(t, s), leaveGatherer(t, s, leaveFirst)

	for _, step := range []string{leaveFirst, "leave-never-started"} {
		_, err := s.LeaveEvidenceBriefs(t.Context(), runEpic, step, "reason", []string{leaveBrief}, settleAt())
		if !errors.Is(err, ErrGathererNotRunning) {
			t.Fatalf("LeaveEvidenceBriefs from %s = %v, want ErrGathererNotRunning", step, err)
		}
	}
	leaveUnchanged(t, s, run, gatherer)
}

// TestBriefLeftByJudgementAnsweredByRunningCaptureChangesNothing refuses a leave of a brief that a running capture answers,
// even from the gatherer that holds it. The brief stays gathering.
func TestBriefLeftByJudgementAnsweredByRunningCaptureChangesNothing(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)
	settleAddCaptureBy(t, s, leaveCaptureID(1), leaveFirst, leaveBrief)
	run, gatherer := leaveRun(t, s), leaveGatherer(t, s, leaveFirst)

	_, err := s.LeaveEvidenceBriefs(t.Context(), runEpic, leaveFirst, "reason", []string{leaveBrief}, settleAt())

	if !errors.Is(err, ErrEvidenceState) {
		t.Fatalf("LeaveEvidenceBriefs of a brief a running capture answers = %v, want ErrEvidenceState", err)
	}
	leaveUnchanged(t, s, run, gatherer)
}

// TestBriefLeftByJudgementNoProgressEndsWithReason has a gatherer end having started no capture, attached no brief, joined
// none, and left none. The brief it held ends not captured with a reason naming the gatherer, so the planner decides, and no
// gatherer holds it.
func TestBriefLeftByJudgementNoProgressEndsWithReason(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)

	released := settleEndGatherer(t, s, leaveFirst)

	if len(released) != 0 {
		t.Fatalf("EndEvidenceGatherer released %v, want no brief back to waiting", settleIDs(released))
	}
	want := "evidence gatherer " + leaveFirst + " ended (returned) having started, attached, joined or left no brief"
	run := leaveRun(t, s)
	if run.State != runEnded || run.NotCaptured != want || run.Gatherer != "" || run.Gatherers != 1 ||
		!run.Ended.Equal(settleAt()) {
		t.Fatalf("brief = state %q not captured %q gatherer %q gatherers %d ended %v, "+
			"want ended with %q, held by none, left by one, at %v",
			run.State, run.NotCaptured, run.Gatherer, run.Gatherers, run.Ended, want, settleAt())
	}
}

// TestBriefLeftByJudgementMarkedProgressReturnsBriefToWaiting has a gatherer report progress with no capture started, then
// end. The progress keeps the brief from ending: it goes back to waiting, counting the gatherer. An unknown step is refused.
func TestBriefLeftByJudgementMarkedProgressReturnsBriefToWaiting(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	leaveSeed(t, s)
	settleStartGatherer(t, s, leaveFirst)

	err := s.MarkEvidenceGathererProgress(t.Context(), "leave-never-started")
	if !errors.Is(err, ErrGathererNotRunning) {
		t.Fatalf("MarkEvidenceGathererProgress of an unknown step = %v, want ErrGathererNotRunning", err)
	}
	if err := s.MarkEvidenceGathererProgress(t.Context(), leaveFirst); err != nil {
		t.Fatalf("MarkEvidenceGathererProgress %s: %v", leaveFirst, err)
	}

	released := settleEndGatherer(t, s, leaveFirst)

	if ids := settleIDs(released); len(ids) != 1 || ids[0] != leaveBrief {
		t.Fatalf("EndEvidenceGatherer released %v, want %s", ids, leaveBrief)
	}
	settleWant(t, s, leaveBrief, RunWaiting, "", 1, "")
}
