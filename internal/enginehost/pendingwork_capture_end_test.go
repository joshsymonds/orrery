package enginehost

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// captureEndSettler is the CaptureBriefs of the capture end tests. It records each capture it settles, and whether that
// capture's end was already recorded in its pending work when it settled it.
type captureEndSettler struct {
	st       captureTestStore
	mu       sync.Mutex
	settled  []string
	recorded []bool
}

// Settle records capture, and whether its end is recorded at this moment.
func (s *captureEndSettler) Settle(ctx context.Context, capture store.Capture) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settled = append(s.settled, capture.ID)
	s.recorded = append(s.recorded, captureEndRecorded(ctx, s.st, capture.ID))
	return nil
}

// settledIDs returns the captures settled so far, and whether each was recorded when it was settled.
func (s *captureEndSettler) settledIDs() ([]string, []bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.settled), slices.Clone(s.recorded)
}

// captureEndCaptures returns the Captures of the capture end tests: over rig's store, steps, pools and state directory, with
// briefs settled by settler and a fixed clock.
func captureEndCaptures(t *testing.T, rig captureTestRig, settler CaptureBriefs) *Captures {
	t.Helper()
	c := NewCaptures(CapturesConfig{
		Store:        rig.st,
		Steps:        rig.steps,
		Briefs:       settler,
		Pools:        rig.pools,
		Environ:      rig.environ,
		StateDir:     rig.stateDir,
		GateStateDir: rig.gateRoot,
		GateScope:    rig.scope,
		Now:          fixedClock,
	})
	t.Cleanup(c.Close)
	return c
}

// TestPendingWorkHoldsCaptureEndRecordedOnceAfterBriefsSettle runs a capture to its end. Its briefs are settled with the end not
// yet recorded in its pending work, and the end is recorded once they are: a later Resume settles nothing again, since the end
// is recorded.
func TestPendingWorkHoldsCaptureEndRecordedOnceAfterBriefsSettle(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	rig := captureTestNewRig(t, st, "")
	settler := &captureEndSettler{st: st}
	c := captureEndCaptures(t, rig, settler)

	capture, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: head, Argv: []string{"/bin/sh", "-c", "true"}, Briefs: briefs,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	captureTestIdle(t, c)
	settled, recorded := settler.settledIDs()
	if !slices.Equal(settled, []string{capture.ID}) || !slices.Equal(recorded, []bool{false}) {
		t.Fatalf("settled %v with recorded %v, want the capture settled once while its end was not yet recorded",
			settled, recorded)
	}
	work, listed := captureTestOpenEnd(t, st, captureTestStep, capture.ID)
	if !listed || work.Ended.IsZero() {
		t.Fatalf("pending work of %s after its end = listed %t, ended %v, want its end recorded", capture.ID, listed, work.Ended)
	}

	if err = c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	captureTestIdle(t, c)
	if settled, _ = settler.settledIDs(); len(settled) != 1 {
		t.Fatalf("captures settled after a Resume = %v, want the one settled by its end", settled)
	}
}

// TestPendingWorkHoldsCaptureEndPassSendsCaptureEndOnce runs a capture to its end, then runs the pass over the ends. The pass
// sends the step one capture_end block under the capture's event, and marks the event once it is sent. A later pass sends
// nothing more.
func TestPendingWorkHoldsCaptureEndPassSendsCaptureEndOnce(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	rig := captureTestNewRig(t, st, "")
	c := captureEndCaptures(t, rig, &captureEndSettler{st: st})

	capture, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: head, Argv: []string{"/bin/sh", "-c", "true"}, Briefs: briefs,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	got := captureTestDelivered(t, c, rig.ends, 1)
	if len(got) != 1 {
		t.Fatalf("requests sent = %+v, want the one capture end", got)
	}
	want := "<orrery-event kind=\"capture_end\" id=\"capture:" + capture.ID + "\">\n" +
		"Evidence capture " + capture.ID + " ended.\n" +
		"exit: 0\n" +
		"timed out: false\n" +
		"not captured: none\n" +
		"stdout, last 200 lines:\n" +
		"\n" +
		"stderr, last 200 lines:\n" +
		"\n" +
		"files:\n" +
		"</orrery-event>"
	if got[0].ID != captureTestStep || got[0].PromptID != "capture:"+capture.ID || got[0].Text != want {
		t.Fatalf("request = %+v, want the capture_end block %q sent to step %s under capture:%s",
			got[0], want, captureTestStep, capture.ID)
	}
	if !captureTestMarked(t, st, captureTestStep, capture.ID) {
		t.Fatal("capture end not marked delivered after the pass sent it")
	}

	if err = rig.ends.pass.Pass(t.Context()); err != nil {
		t.Fatalf("second pass over the capture ends: %v", err)
	}
	if n := len(rig.ends.requests()); n != 1 {
		t.Fatalf("requests sent after a second pass = %d, want the one send", n)
	}
}

// endedStepCaller is the step caller of the ended step test. Its step has ended, so the step takes no prompt: each request
// to it is refused with store.ErrStepNotRunning. The headless and pane deliveries of the sender are counted, to show none is
// made.
type endedStepCaller struct {
	refused  []DeliverRequest
	headless int
	panes    int
}

// deliverStep refuses req, as a step that has ended does.
func (e *endedStepCaller) deliverStep(_ context.Context, req DeliverRequest) error {
	e.refused = append(e.refused, req)
	return ErrStepNotRunning
}

// TestPendingWorkHoldsCaptureEndOfEndedStepMarkedUnsent runs a capture whose step has ended by the time its end is owed. The
// pass tries the step once, which refuses the end, and marks the event with nothing sent: no headless prompt and no pane keys.
// A later pass finds the event marked, and tries nothing more.
func TestPendingWorkHoldsCaptureEndOfEndedStepMarkedUnsent(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	rig := captureTestNewRig(t, st, "")
	c := captureEndCaptures(t, rig, &captureEndSettler{st: st})
	caller := &endedStepCaller{}
	pass := NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: st.Store,
		Sender: NewCallerSender(CallerSenderConfig{
			Deliver: func(context.Context, DeliverRequest) error {
				caller.headless++
				return errors.New("a capture end was sent to a headless session")
			},
			DeliverStep: caller.deliverStep,
			WakePane: func(context.Context, string, string, string, string) (bool, error) {
				caller.panes++
				return false, errors.New("a capture end was sent to a pane")
			},
			Store: st.Store,
			Now:   fixedClock,
		}),
		Kinds: []WorkKind{CaptureWorkKind(st, rig.stateDir)},
	})

	capture, err := c.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: head, Argv: []string{"/bin/sh", "-c", "true"}, Briefs: briefs,
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	captureTestIdle(t, c)
	if err = pass.Pass(t.Context()); err != nil {
		t.Fatalf("pass over the capture ends: %v", err)
	}
	if len(caller.refused) != 1 || caller.refused[0].PromptID != "capture:"+capture.ID {
		t.Fatalf("the ended step was tried %+v, want the capture end tried once", caller.refused)
	}
	if caller.headless != 0 || caller.panes != 0 {
		t.Fatalf("an ended step's capture end sent %d headless prompts and %d pane wakes, want none", caller.headless, caller.panes)
	}
	if !captureTestMarked(t, st, captureTestStep, capture.ID) {
		t.Fatal("capture end of an ended step not marked, want it marked with nothing sent")
	}

	if err = pass.Pass(t.Context()); err != nil {
		t.Fatalf("second pass over the capture ends: %v", err)
	}
	if len(caller.refused) != 1 {
		t.Fatalf("the ended step was tried %d times after a second pass, want once", len(caller.refused))
	}
}

// TestPendingWorkHoldsCaptureEndResumeRecordsUnrecordedOnce stores a capture that ended with its end not recorded in its pending
// work, as a restart finds one. Resume settles its briefs and records its end, then the pass sends the end once. A second Resume
// settles nothing, since the end is recorded.
func TestPendingWorkHoldsCaptureEndResumeRecordsUnrecordedOnce(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	briefs := captureTestSeed(t, st, repo, head, 60)
	rig := captureTestNewRig(t, st, "")
	const id = "capture-unrecorded-end"
	if err := st.AddCapture(t.Context(), store.Capture{
		ID: id, Epic: captureTestEpic, Repository: repo, Step: captureTestStep, Role: captureRoleStep,
		Runner: localRunnerName, Commit: head, Argv: []string{"/bin/sh", "-c", "true"}, Briefs: briefs, Limit: 60,
		Created: fixedClock(),
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", id, err)
	}
	if err := st.RecordCaptureEnd(t.Context(), id, store.EvidenceCapture{At: fixedClock()}); err != nil {
		t.Fatalf("RecordCaptureEnd %s: %v", id, err)
	}
	if captureEndRecorded(t.Context(), st, id) {
		t.Fatalf("capture %s has its end recorded before Resume, want it unrecorded", id)
	}
	settler := &captureEndSettler{st: st}
	c := captureEndCaptures(t, rig, settler)

	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	captureTestIdle(t, c)
	if settled, recorded := settler.settledIDs(); !slices.Equal(settled, []string{id}) || !slices.Equal(recorded, []bool{false}) {
		t.Fatalf("settled %v with recorded %v, want the capture settled once before its end was recorded", settled, recorded)
	}
	got := captureTestDelivered(t, c, rig.ends, 1)
	if len(got) != 1 || got[0].ID != captureTestStep || got[0].PromptID != "capture:"+id {
		t.Fatalf("requests sent = %+v, want the recorded end of %s sent once to %s", got, id, captureTestStep)
	}

	if err := c.Resume(t.Context()); err != nil {
		t.Fatalf("second Resume: %v", err)
	}
	captureTestIdle(t, c)
	if settled, _ := settler.settledIDs(); len(settled) != 1 {
		t.Fatalf("captures settled after a second Resume = %v, want the one settled by the first", settled)
	}
}
