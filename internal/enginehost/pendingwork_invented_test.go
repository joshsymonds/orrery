package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// invented names of the work of TestPendingWorkRecordInventedKindBegunEndedDeliveredAndHeld: its kind, the work, and the
// caller event that tells the waiting step the work ended.
const (
	inventedKindName = "invented_kind"
	inventedWork     = "invented-work"
	inventedEvent    = "invented:invented-work"
)

// inventedKindWork returns a WorkKind named inventedKindName whose end block is an invented_end event under the work's
// event, with a body that names the work.
func inventedKindWork() WorkKind {
	return WorkKind{
		Name: inventedKindName,
		EndBlock: func(_ context.Context, work store.PendingWork) (string, error) {
			return store.CallerEventBlock("invented_end", work.Event, nil, "invented work "+work.Work+" ended"), nil
		},
	}
}

// inventedBlocksOf returns how many prompts of step carry the invented_end block of the invented work, under its event.
func inventedBlocksOf(t *testing.T, db *store.Store, step string) int {
	t.Helper()
	prompts, err := db.HolderPrompts(t.Context(), step)
	if err != nil {
		t.Fatalf("read prompts of step %s: %v", step, err)
	}
	tag := `<orrery-event kind="invented_end" id="` + inventedEvent + `">`
	n := 0
	for _, prompt := range prompts {
		if strings.Contains(prompt.Text, tag) {
			n++
		}
	}
	return n
}

// TestPendingWorkRecordInventedKindBegunEndedDeliveredAndHeld runs a registered invented work kind through the same
// PendingWorkEvents pass and step hold as the step and capture kinds. The work is begun under a step that ends its turn
// with no return, so the step is held open past the idle limit with no new prompt. The work is then ended, and the pass
// delivers its end once as an invented_end prompt and marks it, after which the step's next return is judged.
func TestPendingWorkRecordInventedKindBegunEndedDeliveredAndHeld(t *testing.T) {
	t.Parallel()
	rig := newPendingRig(t, inventedKindWork())
	parent := rig.startParent(t, stepGitTestRepo(t), "TRICKLEHELD one", passingReturn)
	ctx := t.Context()
	if err := rig.db.RecordWorkBegin(ctx, store.PendingWork{
		Session: parent, Kind: inventedKindName, Work: inventedWork, Event: inventedEvent, Started: fixedClock(),
	}); err != nil {
		t.Fatalf("RecordWorkBegin of %s %s: %v", inventedKindName, inventedWork, err)
	}
	open, err := rig.db.OpenWork(ctx, parent)
	if err != nil {
		t.Fatalf("OpenWork of step %s: %v", parent, err)
	}
	if len(open) != 1 || open[0].Kind != inventedKindName || open[0].Work != inventedWork {
		t.Fatalf("open work of step %s = %+v, want the invented work running", parent, open)
	}

	run := stepsRunOf(t, rig.steps, parent)
	rig.releaseStep(t, parent)
	settleAwaited(t, engineOf(rig.manager, rig.steps), rig.spy, run, parent)
	requireUnreturned(t, rig.steps, parent)
	sent := promptsOf(t, rig.db, parent)

	rig.clock.advance(defaultIdleAfter)
	rig.clock.advance(time.Minute)
	rig.manager.checkIdle(ctx)
	if !rig.manager.StepLive(parent) {
		t.Fatalf("session of step %s stopped by an idle check past the idle limit, want it kept", parent)
	}
	requireUnreturned(t, rig.steps, parent)
	if n := promptsOf(t, rig.db, parent); n != sent {
		t.Fatalf("step %s has %d prompts while its invented work runs, want the %d it had", parent, n, sent)
	}

	rig.setNext(t, parent, "READDONE")
	if err := rig.db.RecordWorkEnd(ctx, inventedKindName, inventedWork, fixedClock()); err != nil {
		t.Fatalf("RecordWorkEnd of %s %s: %v", inventedKindName, inventedWork, err)
	}
	waittest.Until(t, nil, "the end of invented work "+inventedWork+" to be marked delivered to "+parent, func() bool {
		ok, err := rig.db.CallerEventMarked(ctx, inventedEvent, parent)
		if err != nil {
			t.Fatalf("CallerEventMarked of %s for %s: %v", inventedEvent, parent, err)
		}
		return ok
	})
	if n := inventedBlocksOf(t, rig.db, parent); n != 1 {
		t.Fatalf("prompts of step %s carry the end of invented work %s %d times, want once", parent, inventedWork, n)
	}
	delivered, err := rig.db.EnginePromptSent(ctx, parent, inventedEvent)
	if err != nil {
		t.Fatalf("read prompt %s of step %s: %v", inventedEvent, parent, err)
	}
	if !delivered {
		t.Fatalf("no prompt of step %s has %s as its PromptID", parent, inventedEvent)
	}

	row := rig.waitEnded(t, parent)
	if row.End != stepLoopEndDone || row.Status != stepDefaultDone {
		t.Fatalf("end = %q status %q, want done %q", row.End, row.Status, stepDefaultDone)
	}
	open, err = rig.db.OpenWork(ctx, parent)
	if err != nil {
		t.Fatalf("OpenWork of ended step %s: %v", parent, err)
	}
	if len(open) != 0 {
		t.Fatalf("open work of step %s = %+v after its end was marked, want none", parent, open)
	}
}
