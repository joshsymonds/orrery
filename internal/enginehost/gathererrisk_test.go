package enginehost

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// gathererRiskGatherer is the gatherer step the GathererRisk tests record as the one that held their briefs.
const gathererRiskGatherer = "gatherer-risk-step"

// TestGathererRiskResumeWithUnknownRunnerSettlesTheBriefs restarts over a running capture whose runner the project no
// longer names, for a brief whose gatherer has ended. The capture's drive cannot rebuild its command, so the capture
// ends not captured with the runner and why, its end is delivered, and its brief goes back to waiting for the next
// gatherer, with the capture's reason in its history and the epic's gatherers woken. No clock is waited on: the test
// waits for the drive to return.
func TestGathererRiskResumeWithUnknownRunnerSettlesTheBriefs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	at := time.Unix(1700000001, 0)
	if _, err := st.StartEvidenceGatherer(ctx, captureTestEpic, gathererRiskGatherer, at); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	const id = "capture-unknown-runner"
	if err := st.AddCapture(ctx, store.Capture{
		ID: id, Epic: captureTestEpic, Repository: repo, Step: captureTestStep, Role: captureRoleStep,
		Runner: "box", Commit: head, Argv: []string{"/bin/true"}, Briefs: briefs, Limit: 60, Created: at,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	left := store.GathererLeft{Given: briefs, Ending: "done"}
	if _, err := st.EndEvidenceGatherer(ctx, captureTestEpic, gathererRiskGatherer, left, at); err != nil {
		t.Fatalf("EndEvidenceGatherer: %v", err)
	}
	rig := captureTestNewRig(t, st, "")
	gatherers := &evidenceBriefGatherers{}
	rig.briefs, _ = evidenceBriefNew(t, st.Store, &evidenceRunSteps{}, gatherers)
	c := rig.captures(t)

	if err := c.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	c.drives.Wait()

	reason := "could not resume: runner box is no longer named by the project at " + head
	stored := captureTestStored(t, st, id)
	if stored.State != "ended" || stored.NotCaptured != reason || !stored.Delivered {
		t.Fatalf("capture = %s, not captured %q, delivered %t; want ended %q and delivered",
			stored.State, stored.NotCaptured, stored.Delivered, reason)
	}
	run, err := st.EvidenceRun(ctx, briefs[0])
	if err != nil || run.State != store.RunWaiting || run.Gatherer != "" {
		t.Fatalf("brief = %s held by %q, %v; want it waiting with no gatherer", run.State, run.Gatherer, err)
	}
	history, err := st.BriefHistory(ctx, briefs[0])
	if err != nil {
		t.Fatalf("BriefHistory: %v", err)
	}
	if len(history.Captures) != 1 || history.Captures[0].ID != id || history.Captures[0].NotCaptured != reason {
		t.Fatalf("brief history captures = %+v, want %s with %q", history.Captures, id, reason)
	}
	if woken := gatherers.woken(); !slices.Equal(woken, []string{captureTestEpic}) {
		t.Fatalf("gatherers woken = %v, want the epic's once", woken)
	}
	delivered := rig.deliveries.requests()
	if len(delivered) != 1 || delivered[0].ID != captureTestStep || delivered[0].PromptID != captureEventPrefix+id {
		t.Fatalf("delivered = %+v, want the capture's end told to %s", delivered, captureTestStep)
	}
}

// gathererRiskBarNames fails the test unless the gatherer's judge bar over st, read for gathererRiskGatherer, names
// the briefs want and no other, in order.
func gathererRiskBarNames(t *testing.T, st *store.Store, moment string, want ...string) {
	t.Helper()
	lines, err := GathererJudgeBar(st)(t.Context(), gathererRiskGatherer, gathererTask)
	if err != nil {
		t.Fatalf("%s: bar: %v", moment, err)
	}
	got := make([]string, 0, len(lines))
	for _, line := range lines[min(1, len(lines)):] {
		id, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		got = append(got, id)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: bar lines = %q, want the briefs %q named", moment, lines, want)
	}
}

// TestGathererRiskSettledUndeliveredCaptureNoLongerPassesTheBar has the running gatherer hold a brief whose only capture
// ends not captured. While the capture's end waits to be settled, the brief is in flight and the bar does not name
// it. Once the capture's briefs are settled, the brief stays with the running gatherer, and the bar names it at once,
// though the capture's end has not been delivered, as when its step is busy or the delivery is left for a restart.
func TestGathererRiskSettledUndeliveredCaptureNoLongerPassesTheBar(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, "/repo", gathererDeliversCommit)
	gathererTestAddBrief(t, st, gathererDeliversUnserved, gathererDeliversCommit, []string{"go", "test", "./..."})
	at := time.Unix(1700000001, 0)
	if _, err := st.StartEvidenceGatherer(ctx, gathererTestEpic, gathererRiskGatherer, at); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}
	const capture = "capture-not-captured"
	if err := st.AddCapture(ctx, store.Capture{
		ID: capture, Epic: gathererTestEpic, Repository: "/repo", Step: gathererRiskGatherer,
		Role: captureRoleGatherer, Runner: localRunnerName, Commit: gathererDeliversCommit,
		Argv: []string{"go", "test"}, Briefs: []string{gathererDeliversUnserved}, Limit: 60, Created: at,
	}); err != nil {
		t.Fatalf("AddCapture: %v", err)
	}
	gathererRiskBarNames(t, st, "the capture running")
	if err := st.RecordCaptureEnd(ctx, capture, store.EvidenceCapture{NotCaptured: "could not start: no worktree",
		At: at}); err != nil {
		t.Fatalf("RecordCaptureEnd: %v", err)
	}
	gathererRiskBarNames(t, st, "the capture ended, its briefs not yet settled")
	moved, err := st.SettleCaptureBriefs(ctx, capture, at)
	if err != nil || len(moved) != 0 {
		t.Fatalf("SettleCaptureBriefs = %+v, %v; want the brief left with its running gatherer", moved, err)
	}
	if stored := captureTestStored(t, captureTestStore{Store: st}, capture); stored.Delivered {
		t.Fatalf("capture %s is delivered, want its end undelivered", capture)
	}
	gathererRiskBarNames(t, st, "the capture settled and not delivered", gathererDeliversUnserved)
}

// gathererRiskSteps is the EvidenceSteps of the start retry test. Start fails the first failures starts, then returns
// the step's id, and sends each start on starts. Subscribe sends the ids on subs and returns a subscription no end
// reaches, so a started gatherer runs until its loop is closed.
type gathererRiskSteps struct {
	mu       sync.Mutex
	failures int
	starts   chan StepStart
	subs     chan []string
}

// Start sends start on starts, and fails while failures remain.
func (s *gathererRiskSteps) Start(_ context.Context, start StepStart) (string, error) {
	s.mu.Lock()
	fail := s.failures > 0
	if fail {
		s.failures--
	}
	s.mu.Unlock()
	s.starts <- start
	if fail {
		return "", errors.New("agent evidence-agent is not installed")
	}
	return start.ID, nil
}

// Subscribe sends ids on subs and returns a subscription no end reaches.
func (s *gathererRiskSteps) Subscribe(_ context.Context, ids []string) (*StepSubscription, error) {
	s.subs <- ids
	return NewStepSubscription(ids), nil
}

// gathererRiskTimers is the NewTimer of the start retry test: each timer sends its duration on armed, and fires when
// the test sends on fire.
type gathererRiskTimers struct {
	armed chan time.Duration
	fire  chan time.Time
}

// newTimer sends d on armed and returns the channel the test fires.
func (f gathererRiskTimers) newTimer(d time.Duration) (<-chan time.Time, func() bool) {
	f.armed <- d
	return f.fire, func() bool { return true }
}

// TestGathererRiskFailedStartIsRetriedOnTheTimer wakes an epic with a waiting brief whose first gatherer start fails.
// The loop does not end: the failure is recorded, so the epic's flow holds the brief as waiting for a gatherer that
// failed to start, and the loop arms its timer for gathererStartRetry. When the timer fires, the start is tried again
// and succeeds, the brief is taken, and the recorded failure is gone. The test waits only on the fakes' signals and
// on the loop's return, which fails it at once when the loop drops the epic.
func TestGathererRiskFailedStartIsRetriedOnTheTimer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, base := captureTestRepo(t)
	st := epicTestStore(t)
	gathererTestEpicIn(t, st, repo, base)
	gathererTestAddBrief(t, st, "brief-1", base, []string{"/bin/sh", "-c", "cat marker"})
	steps := &gathererRiskSteps{failures: 1, starts: make(chan StepStart, 4), subs: make(chan []string, 4)}
	timers := gathererRiskTimers{armed: make(chan time.Duration, 4), fire: make(chan time.Time)}
	failedAt := time.Unix(1700000100, 0)
	g := NewGatherers(GatherersConfig{
		Store: st, Steps: steps, Deliver: (&captureTestDeliveries{}).deliver,
		Getenv: gathererTestGetenv(t, gathererTestRoles), NewTimer: timers.newTimer,
		Now: func() time.Time { return failedAt },
	})
	t.Cleanup(g.Close)
	loopsEnded := make(chan struct{})

	g.Wake(ctx, gathererTestEpic)
	go func() {
		g.drives.Wait()
		close(loopsEnded)
	}()
	first := <-steps.starts
	var armed time.Duration
	select {
	case armed = <-timers.armed:
	case <-loopsEnded:
		t.Fatal("the loop ended after the failed start, want it to arm its timer and try again")
	}
	if armed != gathererStartRetry {
		t.Fatalf("timer armed for %v, want gathererStartRetry, %v", armed, gathererStartRetry)
	}
	flow, err := st.EpicFlow(ctx, gathererTestEpic)
	if err != nil {
		t.Fatalf("EpicFlow: %v", err)
	}
	want := []store.UnservedRun{{
		ID: "brief-1", Item: "R1", Phase: "red", Revision: base, Waiting: true, StartFailed: failedAt,
		StartFailure: "start gatherer of epic " + gathererTestEpic + ": agent evidence-agent is not installed",
	}}
	if !reflect.DeepEqual(flow.Underway.Unserved, want) {
		t.Fatalf("unserved after the failed start = %+v, want %+v", flow.Underway.Unserved, want)
	}

	timers.fire <- failedAt
	second := <-steps.starts
	if second.ID != first.ID {
		t.Fatalf("retried start = %s, want the same gatherer step %s", second.ID, first.ID)
	}
	if ids := <-steps.subs; !slices.Equal(ids, []string{second.ID}) {
		t.Fatalf("watched %v, want the started gatherer %s", ids, second.ID)
	}
	run, err := st.EvidenceRun(ctx, "brief-1")
	if err != nil || run.State != store.RunGathering || run.Gatherer != second.ID {
		t.Fatalf("brief = %s held by %q, %v; want it gathering for %s", run.State, run.Gatherer, err, second.ID)
	}
	flow, err = st.EpicFlow(ctx, gathererTestEpic)
	if err != nil || len(flow.Underway.Unserved) != 0 {
		t.Fatalf("unserved after the retried start = %+v, %v; want none", flow.Underway.Unserved, err)
	}
}
