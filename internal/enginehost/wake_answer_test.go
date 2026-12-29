package enginehost

import (
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeAnsweredStep(t *testing.T) {
	t.Parallel()
	f := newStepLoopFixture(t, nil)
	ctx, now := t.Context(), fixedClock()
	c := &Goals{DB: f.store, Wake: func() {}}
	f.run.goals = c
	due := now.Add(time.Minute)
	req := wake.Request{ID: "timer", At: due.Format(time.RFC3339)}
	if _, err := c.registerWake(ctx, stepLoopID, req, now); err != nil {
		t.Fatal(err)
	}
	if !f.run.resolveTurn(ctx, session.TurnEnded{Subtype: "success"}) || len(f.row(t).Checks) != 0 {
		t.Fatal("a step waiting on a timer should yield without a return")
	}
	w, err := c.readWake(ctx, stepLoopID, wakeExplicit, req.ID)
	if err != nil || w == nil {
		t.Fatal(err)
	}
	w.Status, w.Reason = wake.Evaluate(w.Request, due, w.Results, false)
	if w.Status != wakeFired {
		t.Fatalf("timer status %s", w.Status)
	}
	if err = c.saveWake(ctx, w, due, false); err != nil {
		t.Fatal(err)
	}
	// The step write has no queued state. The provider names the write in
	// its result before any started or completed report reaches the store.
	r := w.prompt()
	f.commit(t, store.EnginePrompt{
		ID: r.ID, Sender: store.PromptSenderEvent, PromptID: r.PromptID, Text: r.Text, WriteID: "timer-write",
	})
	ended := session.TurnEnded{Subtype: "success", Answered: []string{"timer-write"}}
	f.commit(t, store.EngineTurnEnded{ID: stepLoopID, Subtype: ended.Subtype, Answered: ended.Answered})
	if !f.run.resolveTurn(ctx, ended) {
		t.Fatal("step stopped without a retry")
	}
	if got := f.sessions.continuedTexts(); len(got) != 1 || !strings.Contains(got[0], "missing return value") {
		t.Fatalf("expected missing-return feedback after answering the only wake, got %v", got)
	}
}
