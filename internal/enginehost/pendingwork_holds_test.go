package enginehost

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// newPendingRig is a parent rig wired as orreryd wires a step's pending work: a CallerSender over the rig's store whose
// DeliverStep is the rig's Steps.DeliverChildEnd, and a PendingWorkEvents over the store that covers the step kind
// and sends through it. The store's caller-event hook and the Steps' Stored hook both wake the CallerEvents that
// runs that pass, so an end written to the store is sent once the pass runs. pass counts the rounds of that pass. The pass
// also covers the kinds extra, after the step kind.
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
	kinds := append([]WorkKind{StepWorkKind(db)}, extra...)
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

// promptsOf returns how many prompts the step id has been sent.
func promptsOf(t *testing.T, db *store.Store, id string) int {
	t.Helper()
	prompts, err := db.HolderPrompts(t.Context(), id)
	if err != nil {
		t.Fatalf("read prompts of step %s: %v", id, err)
	}
	return len(prompts)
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

// TestPendingWorkHoldsOpenChildNotDoneReturnWaitsForEnd covers a step whose turn ends with a not-done return while a child
// step it started runs, and then with no return. The step waits open, and the child's end arrives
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
