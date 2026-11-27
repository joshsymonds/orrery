package enginehost

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// briefOpenRunID is the id of the brief the brief tests file.
const briefOpenRunID = "brief-1"

// briefOpenEnded is the state of a run that has ended, as the store names it.
const briefOpenEnded = "ended"

// briefOpenNow returns the time the brief tests' gatherers are recorded at.
func briefOpenNow() time.Time {
	return time.Unix(1700000005, 0)
}

// briefOpenSteps is the EvidenceSteps of the brief tests. Start records each start, and the briefs the store holds open
// as the start begins, so a test sees what the store held when the next gatherer started. Subscribe keeps each step's
// subscription, so a test ends a step by offering its end to it.
type briefOpenSteps struct {
	st *store.Store
	// unstored, when set, makes the first step started one with no row: Subscribe to it fails with store.ErrNoStep.
	unstored bool

	mu     sync.Mutex
	starts []StepStart
	open   [][]store.EvidenceRun
	subs   map[string]*StepSubscription
}

// Start records start, with the briefs the store holds open, stores its step's row, as Steps.Start does, and returns
// its id.
func (s *briefOpenSteps) Start(ctx context.Context, start StepStart) (string, error) {
	open, err := s.st.OpenBriefs(ctx, start.Epic)
	if err != nil {
		return "", err
	}
	add := store.StepAdd{
		ID: start.ID, Prompt: start.Prompt, DoneValue: stepLoopEndDone, Workspace: start.Workspace,
		Revision: start.Revision, ReadOnly: true,
	}
	if addErr := s.st.ApplyEngine(ctx, []store.EngineOp{add}, briefOpenNow()); addErr != nil {
		return "", addErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts = append(s.starts, start)
	s.open = append(s.open, open)
	return start.ID, nil
}

// Subscribe keeps the subscription to ids, so a test can offer their ends to it. A subscription to the first step
// started fails with store.ErrNoStep when unstored is set.
func (s *briefOpenSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unstored && len(s.starts) > 0 && ids[0] == s.starts[0].ID {
		return nil, fmt.Errorf("subscribe to %s: %w", ids[0], store.ErrNoStep)
	}
	sub := NewStepSubscription(ids)
	for _, id := range ids {
		s.subs[id] = sub
	}
	return sub, nil
}

// startedSteps returns the starts recorded so far, in order.
func (s *briefOpenSteps) startedSteps() []StepStart {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.starts)
}

// openAt returns the briefs the store held open when the start numbered n, from 1, began.
func (s *briefOpenSteps) openAt(n int) []store.EvidenceRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.open[n-1])
}

// subscription returns the subscription to step, or nil when the loop has not watched step yet.
func (s *briefOpenSteps) subscription(step string) *StepSubscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subs[step]
}

// briefOpenSetup stores gathererTestEpic over a repository, with one waiting captured brief per id in briefs. It
// returns the store, the steps, and a Gatherers over them. Its clock is fixed and its timers never fire, so a gatherer
// moves on only when a test offers its end.
func briefOpenSetup(t *testing.T, briefs ...string) (*store.Store, *briefOpenSteps, *Gatherers) {
	t.Helper()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	for _, id := range briefs {
		gathererTestAddBrief(t, st, id, base, []string{"/bin/sh", "-c", "cat marker"})
	}
	steps := &briefOpenSteps{st: st, subs: map[string]*StepSubscription{}}
	g := NewGatherers(GatherersConfig{
		Store: st, Steps: steps, Deliver: (&captureTestDeliveries{}).deliver,
		Getenv: gathererTestGetenv(t, gathererTestRoles),
		Now:    briefOpenNow,
		After:  func(time.Duration) <-chan time.Time { return nil },
		NewTimer: func(time.Duration) (<-chan time.Time, func() bool) {
			return nil, func() bool { return true }
		},
	})
	t.Cleanup(g.Close)
	return st, steps, g
}

// briefOpenAwaitStart waits until n gatherer steps have started, and returns the n-th, numbered from 1.
func briefOpenAwaitStart(t *testing.T, steps *briefOpenSteps, n int) StepStart {
	t.Helper()
	waittest.Until(t, nil, fmt.Sprintf("gatherer %d starts", n), func() bool {
		return len(steps.startedSteps()) >= n
	})
	return steps.startedSteps()[n-1]
}

// briefOpenEnd ends step, a gatherer step, done with note as its return. It waits until the loop watches step, then
// offers the step's end to its subscription.
func briefOpenEnd(t *testing.T, steps *briefOpenSteps, step, note string) {
	t.Helper()
	briefOpenEndAs(t, steps, store.StepRow{
		ID: step, End: stepLoopEndDone, Result: `{"status":"done","note":"` + note + `"}`,
	})
}

// briefOpenEndAs ends the gatherer step row names as row says: it stores the end, as the step loop does, waits until
// the loop watches the step, then offers row to its subscription.
func briefOpenEndAs(t *testing.T, steps *briefOpenSteps, row store.StepRow) {
	t.Helper()
	if err := steps.st.ApplyEngine(t.Context(), []store.EngineOp{store.StepEnd{
		ID: row.ID, End: row.End, Reason: row.Reason,
	}}, briefOpenNow()); err != nil {
		t.Fatalf("end step %s: %v", row.ID, err)
	}
	waittest.Until(t, nil, "the loop watches "+row.ID, func() bool { return steps.subscription(row.ID) != nil })
	steps.subscription(row.ID).Offer(row)
}

// briefOpenWantEnded waits until the brief ends, then fails the test unless it ended not captured with reason, at the
// gatherers' clock, with no judge and no gatherer step started past the first want, so nothing else started for it.
func briefOpenWantEnded(t *testing.T, st *store.Store, steps *briefOpenSteps, g *Gatherers, reason string, want int) {
	t.Helper()
	waittest.Until(t, nil, "the brief ends not captured", func() bool {
		return briefOpenRun(t, st).State == briefOpenEnded
	})
	waittest.Until(t, nil, "the gatherer loop ends", g.idle)
	starts := steps.startedSteps()
	if len(starts) != want {
		t.Fatalf("started %d steps, want the %d gatherers and no judge", len(starts), want)
	}
	for _, start := range starts {
		if start.Task != gathererTask {
			t.Fatalf("started a step of task %q, want only gatherers", start.Task)
		}
	}
	run := briefOpenRun(t, st)
	if run.NotCaptured != reason || !run.Ended.Equal(briefOpenNow()) {
		t.Fatalf("brief = not captured %q, ended %v; want %q at %v", run.NotCaptured, run.Ended, reason, briefOpenNow())
	}
	if run.JudgeStep != "" || run.Judges != 0 {
		t.Fatalf("brief has judge step %q and %d judges, want none", run.JudgeStep, run.Judges)
	}
}

// briefOpenRun returns the stored brief of the brief tests, and fails the test when it cannot be read.
func briefOpenRun(t *testing.T, st *store.Store) store.EvidenceRun {
	t.Helper()
	run, err := st.EvidenceRun(t.Context(), briefOpenRunID)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", briefOpenRunID, err)
	}
	return run
}

// TestBriefOpenDoneGathererEndsTheBriefItLeftWithItsNote ends a gatherer done with a note, holding the brief it was
// given with no capture: it left the brief on purpose. The brief ends not captured at once, with the gatherer's note as
// its reason, which the brief's reader acts on, and no second gatherer starts for it. The gatherer is recorded as
// ended.
func TestBriefOpenDoneGathererEndsTheBriefItLeftWithItsNote(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEnd(t, steps, first.ID, "R1's evidence needs amending: no command at the commit runs TestMarker")

	briefOpenWantEnded(
		t,
		st,
		steps,
		g,
		"left without a capture by its gatherer: R1's evidence needs amending: no command at the commit runs TestMarker",
		1,
	)
	ended, found, err := st.EvidenceGathererOf(t.Context(), first.ID)
	if err != nil || !found || !ended.Ended.Equal(briefOpenNow()) {
		t.Fatalf("EvidenceGathererOf %s = %+v found %t err %v, want ended at %v", first.ID, ended, found, err,
			briefOpenNow())
	}
}

// TestBriefOpenCrashedGathererHandsTheBriefOn ends a gatherer failed while it holds the brief. It did not leave the
// brief on purpose, so the brief goes back to waiting, and the next gatherer takes it: it is gathering, held by that
// gatherer.
func TestBriefOpenCrashedGathererHandsTheBriefOn(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEndAs(t, steps, store.StepRow{ID: first.ID, End: stepLoopEndFailed, Reason: "claude exited 1"})
	second := briefOpenAwaitStart(t, steps, 2)

	open := steps.openAt(2)
	if len(open) != 1 || open[0].ID != briefOpenRunID || open[0].State != store.RunWaiting || open[0].Gatherer != "" {
		t.Fatalf("briefs open at the second start = %+v, want the brief waiting with no gatherer", open)
	}
	waittest.Until(t, nil, "the second gatherer takes the brief", func() bool {
		run := briefOpenRun(t, st)
		return run.State == store.RunGathering && run.Gatherer == second.ID
	})
	running, found, err := st.RunningEvidenceGatherer(t.Context(), gathererTestEpic)
	if err != nil || !found || running.Step != second.ID || running.Seq != 2 {
		t.Fatalf("running gatherer = %+v found %t err %v, want step %s as gatherer 2",
			running, found, err, second.ID)
	}
}

// TestBriefOpenGatherersThatCrashDifferentlyHandItOnPastThree ends four gatherers in turn, each failing another way
// than every gatherer before it, so each made progress over those before: the brief is handed on to a fifth with no
// count of gatherers, which ends done leaving it, so the brief ends with that gatherer's note.
func TestBriefOpenGatherersThatCrashDifferentlyHandItOnPastThree(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	ends := []string{stepLoopEndFailed, stepLoopEndChecksFailed, stepLoopEndGateFailed, stepStoppedEnd}
	for n, end := range ends {
		step := briefOpenAwaitStart(t, steps, n+1)
		briefOpenEndAs(t, steps, store.StepRow{ID: step.ID, End: end, Reason: "crash"})
	}
	fifth := briefOpenAwaitStart(t, steps, 5)
	briefOpenEnd(t, steps, fifth.ID, "nothing shows it")

	briefOpenWantEnded(t, st, steps, g, "left without a capture by its gatherer: nothing shows it", 5)
}

// TestBriefOpenGathererCrashingAsTheOneBeforeItEndsTheBrief ends two gatherers in turn, each failed while it holds the
// brief. The second ended as the first did, whatever reason each gave, which made no progress on the brief, so the
// brief ends not captured with the reason that says so and names both, and no third gatherer starts.
func TestBriefOpenGathererCrashingAsTheOneBeforeItEndsTheBrief(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEndAs(t, steps, store.StepRow{ID: first.ID, End: stepLoopEndFailed, Reason: "claude exited 1"})
	second := briefOpenAwaitStart(t, steps, 2)
	waittest.Until(t, nil, "the second gatherer takes the brief", func() bool {
		return briefOpenRun(t, st).Gatherer == second.ID
	})
	briefOpenEndAs(t, steps, store.StepRow{ID: second.ID, End: stepLoopEndFailed, Reason: "claude exited 2"})

	briefOpenWantEnded(t, st, steps, g, "its gatherer "+second.ID+" ended failed: claude exited 2 holding it with no "+
		"capture, as gatherer "+first.ID+", given it before, crashed failed too, so the gatherers made no progress on "+
		"it", 2)
}

// TestBriefOpenGathererCrashingAsAnEarlierOneEndsTheBrief ends three gatherers in turn, each failing while it holds the
// brief: the first failed, the second ran past its checks, and the third failed as the first did. The third repeats a
// gatherer before the one before it, so the brief ends not captured naming the first, and no fourth gatherer starts.
func TestBriefOpenGathererCrashingAsAnEarlierOneEndsTheBrief(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	ends := []string{stepLoopEndFailed, stepLoopEndChecksFailed, stepLoopEndFailed}
	started := make([]StepStart, 0, len(ends))
	for n, end := range ends {
		step := briefOpenAwaitStart(t, steps, n+1)
		waittest.Until(t, nil, "the gatherer takes the brief", func() bool {
			return briefOpenRun(t, st).Gatherer == step.ID
		})
		briefOpenEndAs(t, steps, store.StepRow{ID: step.ID, End: end, Reason: "crash"})
		started = append(started, step)
	}

	briefOpenWantEnded(t, st, steps, g, "its gatherer "+started[2].ID+" ended failed: crash holding it with no "+
		"capture, as gatherer "+started[0].ID+", given it before, crashed failed too, so the gatherers made no "+
		"progress on it", 3)
}

// TestBriefOpenBriefFiledAfterACrashIsComparedOnlyWithItsGatherers crashes the first gatherer holding the first brief,
// then files a second brief while the next gatherer runs, which is delivered to it as an event. That gatherer crashes
// the same way as the first: the first brief ends, since a gatherer given it crashed so before, and the second, whose
// first crash this was, goes on to a third gatherer.
func TestBriefOpenBriefFiledAfterACrashIsComparedOnlyWithItsGatherers(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEndAs(t, steps, store.StepRow{ID: first.ID, End: stepLoopEndFailed, Reason: "claude exited 1"})
	second := briefOpenAwaitStart(t, steps, 2)
	waittest.Until(t, nil, "the second gatherer takes the first brief", func() bool {
		return briefOpenRun(t, st).Gatherer == second.ID
	})
	const late = "brief-2"
	gathererTestAddBrief(t, st, late, briefOpenRun(t, st).Revision, []string{"/bin/sh", "-c", "cat marker"})
	g.Wake(t.Context(), gathererTestEpic)
	waittest.Until(t, nil, "the second gatherer is given the late brief", func() bool {
		lateRun, err := st.EvidenceRun(t.Context(), late)
		return err == nil && lateRun.Gatherer == second.ID
	})
	briefOpenEndAs(t, steps, store.StepRow{ID: second.ID, End: stepLoopEndFailed, Reason: "claude exited 2"})

	third := briefOpenAwaitStart(t, steps, 3)
	waittest.Until(t, nil, "the third gatherer takes the late brief", func() bool {
		lateRun, err := st.EvidenceRun(t.Context(), late)
		return err == nil && lateRun.State == store.RunGathering && lateRun.Gatherer == third.ID
	})
	old := briefOpenRun(t, st)
	want := "its gatherer " + second.ID + " ended failed: claude exited 2 holding it with no capture, as gatherer " +
		first.ID + ", given it before, crashed failed too, so the gatherers made no progress on it"
	if old.State != briefOpenEnded || old.NotCaptured != want {
		t.Fatalf("first brief = %s not captured %q, want ended %q", old.State, old.NotCaptured, want)
	}
}

// TestBriefOpenRestartedGatherersHandItOn ends two gatherers in turn as a restart ends them. A restart's end was not
// the gatherers' doing, so the second is not compared with the first, and a third gatherer takes the brief.
func TestBriefOpenRestartedGatherersHandItOn(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	for n := 1; n <= 2; n++ {
		step := briefOpenAwaitStart(t, steps, n)
		briefOpenEndAs(t, steps, store.StepRow{ID: step.ID, End: stepRestartedEnd})
	}
	third := briefOpenAwaitStart(t, steps, 3)
	waittest.Until(t, nil, "the third gatherer takes the brief", func() bool {
		run := briefOpenRun(t, st)
		return run.State == store.RunGathering && run.Gatherer == third.ID
	})
}

// TestBriefOpenGathererWithNoStepHandsTheBriefOn starts a gatherer whose step has no row, so nothing will ever end it.
// Its end is recorded at once as a crash, and the brief goes to the next gatherer, which takes it.
func TestBriefOpenGathererWithNoStepHandsTheBriefOn(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	steps.unstored = true
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	second := briefOpenAwaitStart(t, steps, 2)
	waittest.Until(t, nil, "the second gatherer takes the brief", func() bool {
		run := briefOpenRun(t, st)
		return run.State == store.RunGathering && run.Gatherer == second.ID
	})
	ended, found, err := st.EvidenceGathererOf(t.Context(), first.ID)
	if err != nil || !found || ended.Ended.IsZero() {
		t.Fatalf("EvidenceGathererOf %s = %+v found %t err %v, want it ended", first.ID, ended, found, err)
	}
}
