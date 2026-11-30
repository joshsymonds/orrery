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

// briefOpenReportProgress waits until step is the running gatherer of the epic, which the store records after the step
// starts, then records that the gatherer made progress.
func briefOpenReportProgress(t *testing.T, st *store.Store, step string) {
	t.Helper()
	waittest.Until(t, nil, "gatherer "+step+" is recorded", func() bool {
		running, found, err := st.RunningEvidenceGatherer(t.Context(), gathererTestEpic)
		return err == nil && found && running.Step == step
	})
	if err := st.MarkEvidenceGathererProgress(t.Context(), step); err != nil {
		t.Fatalf("MarkEvidenceGathererProgress %s: %v", step, err)
	}
}

// briefOpenEnd ends step, a gatherer step, done with note as its return. An empty note is a return with none.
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

// TestBriefOpenStaysWaitingWhenGathererEnds ends a gatherer that made progress and took a brief without attaching it. The
// brief is waiting with no gatherer when the next gatherer starts, and the ended gatherer is recorded as ended.
func TestBriefOpenStaysWaitingWhenGathererEnds(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenReportProgress(t, st, first.ID)
	briefOpenEnd(t, steps, first.ID, "nothing attached")
	briefOpenAwaitStart(t, steps, 2)

	open := steps.openAt(2)
	if len(open) != 1 || open[0].ID != briefOpenRunID || open[0].State != store.RunWaiting ||
		open[0].Gatherer != "" {
		t.Fatalf("briefs open at the second start = %+v, want the brief waiting with no gatherer", open)
	}
	ended, found, err := st.EvidenceGathererOf(t.Context(), first.ID)
	if err != nil || !found {
		t.Fatalf("EvidenceGathererOf %s = found %t, err %v", first.ID, found, err)
	}
	if !ended.Ended.Equal(briefOpenNow()) {
		t.Fatalf("first gatherer ended at %v, want %v", ended.Ended, briefOpenNow())
	}
}

// TestBriefOpenLaterGathererTakesTheBriefsLeft ends a gatherer that made progress and left a brief unattached, then checks
// the next gatherer takes the brief: it is gathering, held by that gatherer.
func TestBriefOpenLaterGathererTakesTheBriefsLeft(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenReportProgress(t, st, first.ID)
	briefOpenEnd(t, steps, first.ID, "nothing attached")
	second := briefOpenAwaitStart(t, steps, 2)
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

// TestBriefOpenGathererWithoutProgressEndsBriefNotCaptured ends a gatherer that made no progress, having started, attached,
// joined and left nothing. The brief it held ends not captured with a reason naming that gatherer and the note its return
// gave, so the planner decides what comes of it: no further gatherer starts for it, and no judge starts for it either.
func TestBriefOpenGathererWithoutProgressEndsBriefNotCaptured(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEnd(t, steps, first.ID, "nothing attached")
	waittest.Until(t, nil, "the brief ends not captured", func() bool {
		return briefOpenRun(t, st).State == briefOpenEnded
	})
	waittest.Until(t, nil, "the gatherer loop ends", g.idle)

	starts := steps.startedSteps()
	if len(starts) != 1 {
		t.Fatalf("started %d steps, want the one gatherer and no judge", len(starts))
	}
	if starts[0].Task != gathererTask {
		t.Fatalf("started a step of task %q, want only gatherers", starts[0].Task)
	}
	reason := fmt.Sprintf(
		"evidence gatherer %s ended (done) having started, attached, joined or left no brief, and its note says: "+
			"nothing attached", first.ID,
	)
	run := briefOpenRun(t, st)
	if run.NotCaptured != reason || !run.Ended.Equal(briefOpenNow()) {
		t.Fatalf("brief = not captured %q, ended %v; want %q at %v",
			run.NotCaptured, run.Ended, reason, briefOpenNow())
	}
	if run.JudgeStep != "" || run.Judges != 0 || run.Gatherer != "" {
		t.Fatalf("brief has judge step %q, %d judges, gatherer %q; want none",
			run.JudgeStep, run.Judges, run.Gatherer)
	}
}

// TestBriefOpenDoneGathererWithoutProgressEndsItsBriefWithoutANote ends a gatherer done with no note, having made no progress,
// while it holds the brief it was given. The brief ends not captured at once, with a reason that names the gatherer's step
// and how it ended, and no second gatherer starts for it.
func TestBriefOpenDoneGathererWithoutProgressEndsItsBriefWithoutANote(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEnd(t, steps, first.ID, "")
	reason := fmt.Sprintf(
		"evidence gatherer %s ended (done) having started, attached, joined or left no brief", first.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 1)
}

// TestBriefOpenCrashedGathererWithoutProgressEndsItsBrief ends a gatherer failed while it holds the brief, having made no
// progress. It was given the brief, so the brief ends not captured with a reason that names the step and how it ended, and
// no second gatherer starts for it.
func TestBriefOpenCrashedGathererWithoutProgressEndsItsBrief(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenEndAs(t, steps, store.StepRow{ID: first.ID, End: stepLoopEndFailed, Reason: "claude exited 1"})
	reason := fmt.Sprintf(
		"evidence gatherer %s ended (failed: claude exited 1) having started, attached, joined or left no brief",
		first.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 1)
}

// TestBriefOpenGatherersThatMadeProgressHandItOnPastThree has four gatherers in turn each make progress, then end, each
// another way than the gatherers before it: the brief is handed on past three gatherers each time, with no count. A fifth
// gatherer, which made no progress, ends done with a note, so the brief ends with that note.
func TestBriefOpenGatherersThatMadeProgressHandItOnPastThree(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	ends := []string{stepLoopEndFailed, stepLoopEndChecksFailed, stepLoopEndGateFailed, stepStoppedEnd}
	for n, end := range ends {
		step := briefOpenAwaitStart(t, steps, n+1)
		briefOpenReportProgress(t, st, step.ID)
		briefOpenEndAs(t, steps, store.StepRow{ID: step.ID, End: end, Reason: "crash"})
	}
	fifth := briefOpenAwaitStart(t, steps, 5)
	briefOpenEnd(t, steps, fifth.ID, "nothing shows it")

	reason := fmt.Sprintf(
		"evidence gatherer %s ended (done) having started, attached, joined or left no brief, "+
			"and its note says: nothing shows it", fifth.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 5)
}

// TestBriefOpenGathererWithoutProgressEndsTheBriefAfterAHandOn has a gatherer that made progress and failed hand the brief
// on, then a second gatherer fail the same way without progress: the brief ends not captured with a reason that names the
// second gatherer, and no third gatherer starts for it.
func TestBriefOpenGathererWithoutProgressEndsTheBriefAfterAHandOn(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenReportProgress(t, st, first.ID)
	briefOpenEndAs(t, steps, store.StepRow{ID: first.ID, End: stepLoopEndFailed, Reason: "claude exited 1"})
	second := briefOpenAwaitStart(t, steps, 2)
	waittest.Until(t, nil, "the second gatherer takes the brief", func() bool {
		return briefOpenRun(t, st).Gatherer == second.ID
	})
	briefOpenEndAs(t, steps, store.StepRow{ID: second.ID, End: stepLoopEndFailed, Reason: "claude exited 2"})

	reason := fmt.Sprintf(
		"evidence gatherer %s ended (failed: claude exited 2) having started, attached, joined or left no brief",
		second.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 2)
}

// TestBriefOpenGathererWithoutProgressEndsTheBriefAfterTwoHandOns has two gatherers that made progress and ended hand the
// brief on, one failing and one failing another way, then a third gatherer fails as the first did, without progress. The
// brief ends not captured with a reason that names the third gatherer, and no fourth gatherer starts for it.
func TestBriefOpenGathererWithoutProgressEndsTheBriefAfterTwoHandOns(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	ends := []string{stepLoopEndFailed, stepLoopEndChecksFailed, stepLoopEndFailed}
	var last StepStart
	for n, end := range ends {
		step := briefOpenAwaitStart(t, steps, n+1)
		waittest.Until(t, nil, "the gatherer takes the brief", func() bool {
			return briefOpenRun(t, st).Gatherer == step.ID
		})
		if n < len(ends)-1 {
			briefOpenReportProgress(t, st, step.ID)
		}
		briefOpenEndAs(t, steps, store.StepRow{ID: step.ID, End: end, Reason: "crash"})
		last = step
	}

	reason := fmt.Sprintf(
		"evidence gatherer %s ended (failed: crash) having started, attached, joined or left no brief", last.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 3)
}

// TestBriefOpenBriefFiledAfterAHandOnIsHandedOnAgain has the first gatherer of a brief make progress and fail, handing the
// brief on. While the second gatherer runs, a second brief is filed and delivered to it. The second gatherer makes progress
// and fails too, so both briefs are handed on, and a third gatherer takes each.
func TestBriefOpenBriefFiledAfterAHandOnIsHandedOnAgain(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	briefOpenReportProgress(t, st, first.ID)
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
	briefOpenReportProgress(t, st, second.ID)
	briefOpenEndAs(t, steps, store.StepRow{ID: second.ID, End: stepLoopEndFailed, Reason: "claude exited 2"})

	third := briefOpenAwaitStart(t, steps, 3)
	waittest.Until(t, nil, "the third gatherer takes both briefs", func() bool {
		lateRun, err := st.EvidenceRun(t.Context(), late)
		return err == nil && lateRun.Gatherer == third.ID && briefOpenRun(t, st).Gatherer == third.ID
	})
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

// TestBriefOpenGathererWithNoStepEndsTheBriefWithItsReason starts a gatherer whose step has no row, so nothing will ever end
// it. Its end is recorded at once as failed, with no progress, so the brief it was given ends not captured with a reason
// that names the step and how it ended, and no second gatherer starts for it.
func TestBriefOpenGathererWithNoStepEndsTheBriefWithItsReason(t *testing.T) {
	t.Parallel()
	st, steps, g := briefOpenSetup(t, briefOpenRunID)
	steps.unstored = true
	g.Wake(t.Context(), gathererTestEpic)
	first := briefOpenAwaitStart(t, steps, 1)
	reason := fmt.Sprintf(
		"evidence gatherer %s ended (failed: its step is not stored) having started, attached, joined or left no brief",
		first.ID,
	)
	briefOpenWantEnded(t, st, steps, g, reason, 1)
}
