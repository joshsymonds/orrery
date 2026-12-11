package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// newPendingRig is a parent rig wired as orreryd wires a step's pending work: a CallerSender over the rig's store whose
// DeliverStep is the rig's Steps.DeliverChildEnd, and a PendingWorkEvents over the store that covers the step and capture
// kinds and sends through it. The store's caller-event hook and the Steps' Stored hook both wake the CallerEvents that
// runs that pass, so an end written to the store is sent once the pass runs. pass counts the rounds of that pass. The pass
// also covers the kinds extra, after the step and capture kinds.
func newPendingRig(t *testing.T, extra ...WorkKind) deliverRig {
	t.Helper()
	rig := newParentRig(t)
	db, ok := rig.spy.StepStore.(*store.Store)
	if !ok {
		t.Fatalf("step store is %T, want *store.Store", rig.spy.StepStore)
	}
	sender := NewCallerSender(CallerSenderConfig{
		Deliver:     rig.manager.Deliver,
		DeliverStep: rig.steps.DeliverChildEnd,
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			t.Error("a pane caller was woken in a step test")
			return false, nil
		},
		Store: db,
		Now:   fixedClock,
	})
	kinds := append([]WorkKind{StepWorkKind(db), CaptureWorkKind(db, t.TempDir())}, extra...)
	pass := &passRounds{pass: NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: db, Sender: sender, Kinds: kinds,
	})}
	events := NewCallerEvents(CallerEventsConfig{Passes: []CallerPass{pass}, NewTimer: neverTimer})
	rig.steps.stored = events.Wake
	db.OnCallerEvent(events.Wake)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		events.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waittest.Until(t, nil, "the caller-event start round", func() bool { return pass.rounds.Load() > 0 })
	return deliverRig{parentRig: rig, db: db, pass: pass}
}

// addPendingCapture records a running capture of step, as store.AddCapture records one a step asks for. Its logs are
// empty, so its end block reads no blob.
func addPendingCapture(t *testing.T, db *store.Store, step, id string) {
	t.Helper()
	if err := db.AddCapture(t.Context(), store.Capture{
		ID: id, Step: step, Argv: []string{"/bin/sh", "-c", "true"}, Limit: 60, Created: fixedClock(),
	}); err != nil {
		t.Fatalf("AddCapture %s of step %s: %v", id, step, err)
	}
}

// endPendingCapture records the end of the running capture id, as Captures does once it settles one: the capture is
// recorded ended, and its pending work is ended, which the store's caller-event hook sees.
func endPendingCapture(t *testing.T, db *store.Store, id string) {
	t.Helper()
	at := fixedClock()
	if err := db.RecordCaptureEnd(t.Context(), id, store.EvidenceCapture{At: at}); err != nil {
		t.Fatalf("RecordCaptureEnd %s: %v", id, err)
	}
	if err := db.RecordWorkEnd(t.Context(), captureKindName, id, at); err != nil {
		t.Fatalf("RecordWorkEnd of capture %s: %v", id, err)
	}
}

// promptsOf returns how many prompts the step id has been sent.
func promptsOf(t *testing.T, db *store.Store, id string) int {
	t.Helper()
	prompts, err := db.HolderPrompts(t.Context(), id)
	if err != nil {
		t.Fatalf("read prompts of step %s: %v", id, err)
	}
	return len(prompts)
}

// captureMarked reports whether the end of capture is marked delivered to step.
func (r deliverRig) captureMarked(t *testing.T, capture, step string) bool {
	t.Helper()
	ok, err := r.db.CallerEventMarked(t.Context(), captureEventPrefix+capture, step)
	if err != nil {
		t.Fatalf("CallerEventMarked of %s for %s: %v", captureEventPrefix+capture, step, err)
	}
	return ok
}

// waitCaptureMarked waits until the end of capture is marked delivered to step.
func (r deliverRig) waitCaptureMarked(t *testing.T, capture, step string) {
	t.Helper()
	waittest.Until(t, nil, "the end of capture "+capture+" to be marked delivered to "+step, func() bool {
		return r.captureMarked(t, capture, step)
	})
}

// captureBlocksOf returns how many prompts of step carry the capture_end block of capture, under its event id.
func (r deliverRig) captureBlocksOf(t *testing.T, step, capture string) int {
	t.Helper()
	prompts, err := r.db.HolderPrompts(t.Context(), step)
	if err != nil {
		t.Fatalf("read prompts of step %s: %v", step, err)
	}
	tag := `<orrery-event kind="capture_end" id="` + captureEventPrefix + capture + `">`
	n := 0
	for _, prompt := range prompts {
		if strings.Contains(prompt.Text, tag) {
			n++
		}
	}
	return n
}

// requireCaptureBlockOnce fails the test unless the end of capture is one prompt of step, with its event as the PromptID.
func (r deliverRig) requireCaptureBlockOnce(t *testing.T, step, capture string) {
	t.Helper()
	if n := r.captureBlocksOf(t, step, capture); n != 1 {
		t.Fatalf("prompts of step %s carry the end of capture %s %d times, want once", step, capture, n)
	}
	sent, err := r.db.EnginePromptSent(t.Context(), step, captureEventPrefix+capture)
	if err != nil {
		t.Fatalf("read prompt %s of step %s: %v", captureEventPrefix+capture, step, err)
	}
	if !sent {
		t.Fatalf("no prompt of step %s has %s as its PromptID", step, captureEventPrefix+capture)
	}
}

// requireNoCaptureEnd fails the test if any prompt of step carries the end of capture, or has its event as its PromptID.
func (r deliverRig) requireNoCaptureEnd(t *testing.T, step, capture string) {
	t.Helper()
	sent, err := r.db.EnginePromptSent(t.Context(), step, captureEventPrefix+capture)
	if err != nil {
		t.Fatalf("read prompt %s of step %s: %v", captureEventPrefix+capture, step, err)
	}
	if n := r.captureBlocksOf(t, step, capture); n != 0 || sent {
		t.Fatalf("prompts of step %s carry the end of capture %s %d times, PromptID sent %t, want none",
			step, capture, n, sent)
	}
}

// settleOpenWorkReads waits until run has read the open work of step n times, then returns once run has finished handling
// the last of those turn ends, as settleAwaited does for the first.
func settleOpenWorkReads(t *testing.T, rig deliverRig, run *stepRun, step string, n int) {
	t.Helper()
	waitUntil(t, engineOf(rig.manager, rig.steps), fmt.Sprintf("the open work of %s to be read %d times", step, n),
		func() bool { return rig.spy.readsOf(step) >= n })
	if err := run.do(t.Context(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("settle the loop of step %s: %v", step, err)
	}
}

// TestPendingWorkHoldsOpenCaptureMissingReturnWaitsForEnd covers a step whose turn ends with no return while its capture
// runs. The step stays open with no round and no prompt sent, and it is kept past the idle limit. The capture's end then
// arrives as a capture_end prompt, and the step's next return is judged.
func TestPendingWorkHoldsOpenCaptureMissingReturnWaitsForEnd(t *testing.T) {
	t.Parallel()
	rig := newPendingRig(t)
	parent := rig.startParent(t, stepGitTestRepo(t), "TRICKLEHELD one", passingReturn)
	const capture = "pending-capture-missing"
	addPendingCapture(t, rig.db, parent, capture)
	run := stepsRunOf(t, rig.steps, parent)
	rig.releaseStep(t, parent)
	settleAwaited(t, engineOf(rig.manager, rig.steps), rig.spy, run, parent)
	requireUnreturned(t, rig.steps, parent)
	sent := promptsOf(t, rig.db, parent)

	rig.clock.advance(defaultIdleAfter + time.Minute)
	rig.manager.checkIdle(t.Context())
	if !rig.manager.StepLive(parent) {
		t.Fatalf("session of step %s stopped by an idle check past the idle limit, want it kept", parent)
	}
	requireUnreturned(t, rig.steps, parent)
	if n := promptsOf(t, rig.db, parent); n != sent {
		t.Fatalf("step %s has %d prompts while its capture runs, want the %d it had", parent, n, sent)
	}

	rig.setNext(t, parent, "READDONE")
	endPendingCapture(t, rig.db, capture)
	rig.waitCaptureMarked(t, capture, parent)
	row := rig.waitEnded(t, parent)
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepDefaultDone)
	}
	rig.requireCaptureBlockOnce(t, parent, capture)
}

// TestPendingWorkHoldsOpenCaptureNotDoneReturnWaitsForEnd covers a step whose turn ends with a not-done return while its
// capture runs. The return is no return: nothing is stored for it and no round is made. The turn that then ends with no
// return waits the same way, and the capture's end arrives as a capture_end prompt whose next return is judged.
func TestPendingWorkHoldsOpenCaptureNotDoneReturnWaitsForEnd(t *testing.T) {
	t.Parallel()
	rig := newPendingRig(t)
	parent := rig.startParent(t, stepGitTestRepo(t), "TRICKLEHELD one", passingReturn)
	const capture = "pending-capture-not-done"
	addPendingCapture(t, rig.db, parent, capture)
	run := stepsRunOf(t, rig.steps, parent)
	run.Return(session.TurnEnded{
		StructuredOutput: json.RawMessage(`{"status":"needs_context","summary":"waiting on a capture"}`),
	})
	settleAwaited(t, engineOf(rig.manager, rig.steps), rig.spy, run, parent)
	requireUnreturned(t, rig.steps, parent)
	sent := promptsOf(t, rig.db, parent)

	rig.releaseStep(t, parent)
	settleOpenWorkReads(t, rig, run, parent, 2)
	requireUnreturned(t, rig.steps, parent)
	if n := promptsOf(t, rig.db, parent); n != sent {
		t.Fatalf("step %s has %d prompts while its capture runs, want the %d it had", parent, n, sent)
	}

	rig.setNext(t, parent, "READDONE")
	endPendingCapture(t, rig.db, capture)
	rig.waitCaptureMarked(t, capture, parent)
	row := rig.waitEnded(t, parent)
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepDefaultDone)
	}
	rig.requireCaptureBlockOnce(t, parent, capture)
}

// TestPendingWorkHoldsOpenChildNotDoneReturnWaitsForEnd covers a step whose turn ends with a not-done return while a child
// step it started runs, and then with no return. The step waits open as it does for a capture, and the child's end arrives
// as a step_end prompt whose next return is judged.
func TestPendingWorkHoldsOpenChildNotDoneReturnWaitsForEnd(t *testing.T) {
	t.Parallel()
	rig := newPendingRig(t)
	repo := stepGitTestRepo(t)
	parent := rig.startParent(t, repo, "TRICKLEHELD one", passingReturn)
	child := rig.startChild(t, repo, parent)
	run := stepsRunOf(t, rig.steps, parent)
	run.Return(session.TurnEnded{
		StructuredOutput: json.RawMessage(`{"status":"needs_context","summary":"waiting on a child"}`),
	})
	settleAwaited(t, engineOf(rig.manager, rig.steps), rig.spy, run, parent)
	requireUnreturned(t, rig.steps, parent)
	sent := promptsOf(t, rig.db, parent)

	rig.releaseStep(t, parent)
	settleOpenWorkReads(t, rig, run, parent, 2)
	requireUnreturned(t, rig.steps, parent)
	if n := promptsOf(t, rig.db, parent); n != sent {
		t.Fatalf("step %s has %d prompts while its child runs, want the %d it had", parent, n, sent)
	}
	if row := stepRowOf(t, rig.steps, child); row.End != "" {
		t.Fatalf("child %s ended %q while its parent waits, want it running", child, row.End)
	}

	rig.setNext(t, parent, "READDONE")
	rig.stopChild(t, child)
	rig.waitMarked(t, child, parent)
	row := rig.waitEnded(t, parent)
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepDefaultDone)
	}
	rig.requireBlockOnce(t, parent, child)
}

// TestPendingWorkHoldsDoneReturnEndsWithCapturesRunning covers a gatherer-shaped step that returns done while two of its
// captures run. It ends at once, with the captures still running. Each capture's later end is marked with nothing sent to
// the ended step.
func TestPendingWorkHoldsDoneReturnEndsWithCapturesRunning(t *testing.T) {
	t.Parallel()
	rig := newPendingRig(t)
	parent := rig.startParent(t, stepGitTestRepo(t), "READDONE one", passingReturn)
	const first, second = "pending-capture-gather-a", "pending-capture-gather-b"
	addPendingCapture(t, rig.db, parent, first)
	addPendingCapture(t, rig.db, parent, second)
	rig.releaseStep(t, parent)
	row := rig.waitEnded(t, parent)
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepDefaultDone)
	}
	open, err := rig.db.OpenWork(t.Context(), parent)
	if err != nil {
		t.Fatalf("OpenWork of ended step %s: %v", parent, err)
	}
	if len(open) != 2 {
		t.Fatalf("open work of ended step %s = %d items, want its two captures still running", parent, len(open))
	}

	endPendingCapture(t, rig.db, first)
	endPendingCapture(t, rig.db, second)
	rig.waitCaptureMarked(t, first, parent)
	rig.waitCaptureMarked(t, second, parent)
	rig.requireNoCaptureEnd(t, parent, first)
	rig.requireNoCaptureEnd(t, parent, second)
}

// TestPendingWorkHoldsReadoptedStepWaitsForOpenCapture covers a step re-adopted after a restart whose stored turn end is
// no return while its capture runs. It waits open, with no round and nothing continued. Once the capture's end is
// delivered, its next return is judged.
func TestPendingWorkHoldsReadoptedStepWaitsForOpenCapture(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	spy := &callerSpy{StepStore: f.store}
	f.run.store = spy
	const capture = "pending-capture-readopt"
	addPendingCapture(t, f.store, stepLoopID, capture)
	f.resumeFrom(stepRestore{Row: f.row(t), Turn: store.StepTurnEnd{Seq: 3}, Found: true})
	f.start(t)
	settleAwaited(t, engineOf(f.run), spy, f.run, stepLoopID)
	got := f.row(t)
	if got.End != "" || got.LoopRound != 0 || len(got.Checks) != 0 || got.Result != "" {
		t.Fatalf("end %q round %d checks %d result %q, want open at round 0 with nothing stored",
			got.End, got.LoopRound, len(got.Checks), got.Result)
	}
	if texts := f.sessions.continuedTexts(); texts != nil {
		t.Fatalf("Continue texts = %q, want none while the capture runs", texts)
	}

	endPendingCapture(t, f.store, capture)
	if err := f.store.MarkCallerEvent(t.Context(), captureEventPrefix+capture, stepLoopID, fixedClock()); err != nil {
		t.Fatalf("MarkCallerEvent of the end of capture %s: %v", capture, err)
	}
	f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
	var row store.StepRow
	waitUntil(t, engineOf(f.run), "the re-adopted step to end", func() bool {
		row = f.row(t)
		return row.End != ""
	})
	if row.End != stepLoopEndDone || row.Status != stepLoopDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepLoopDone)
	}
}
