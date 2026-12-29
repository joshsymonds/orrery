package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeDirectorPause(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "director"
	addSessions(t, db, actor)
	var paused, busy, ended bool
	var sent []string
	create := func() *Goals {
		return &Goals{
			DB: db, Wake: func() {},
			CommandScope: func(context.Context, string, string) (bool, error) { return true, nil },
			Command: func(_ context.Context, _, id string) (string, time.Time, error) {
				if paused {
					return "", time.Time{}, connect.NewError(connect.CodeFailedPrecondition, errors.New("paused"))
				}
				if !ended && id == "direct" {
					return "running", time.Time{}, nil
				}
				return "passed", now, nil
			},
			DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
				if busy {
					return ErrSessionBusy
				}
				sent = append(sent, r.PromptID)
				return db.ApplyEngine(ctx, []store.EngineOp{
					store.EnginePrompt{
						ID:       actor,
						WriteID:  r.PromptID,
						PromptID: r.PromptID,
						Sender:   store.PromptSenderEvent,
					},
					store.EnginePromptState{ID: actor, WriteID: r.PromptID, State: store.PromptStarted},
				}, now)
			},
		}
	}
	c := create()
	for _, id := range []string{"direct", "selected"} {
		if err := c.CommandPending(ctx, actor, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.registerWake(
		ctx,
		actor,
		wake.Request{ID: "aggregate", Commands: []string{"selected"}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	pass := func() {
		t.Helper()
		c = create()
		if due, err := c.passWakes(ctx, now); err != nil || !due.IsZero() {
			t.Fatalf("unexpected retry %v, %v", due, err)
		}
	}
	// The aggregate already has a cached success. The ordinary command is still open.
	paused = true
	pass()
	if len(sent) != 0 {
		t.Fatalf("sent during pause %v", sent)
	}
	paused, busy, ended = false, true, true
	pass()
	// Both decisions have committed, but neither prompt could be enqueued.
	paused, busy = true, false
	pass()
	if len(sent) != 0 {
		t.Fatalf("sent unsent decisions during pause %v", sent)
	}
	paused = false
	pass()
	pass()
	pass()
	if len(sent) != 2 || sent[0] != "wake:aggregate" || sent[1] != "command:direct" {
		t.Fatalf("after resume %v", sent)
	}
}

func TestPausedDesignGoalDeadline(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "director"
	addSessions(t, db, actor)
	paused := false
	c := Goals{DB: db, Wake: func() {}, Design: func(context.Context, string, string) (string, bool, bool, error) {
		if paused {
			return "", false, false, connect.NewError(connect.CodeFailedPrecondition, errors.New("paused"))
		}
		return "current", true, false, nil
	}}
	var g goal.State
	if err := g.Set(actor, goalOwner, goal.Spec{Objective: "observe"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	due := now.Add(time.Hour)
	req := wake.Request{ID: "wait", DesignID: "D", ReconsiderAt: due.Format(time.RFC3339)}
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	paused = true
	if next, err := c.passWakes(ctx, now); err != nil || !next.Equal(due) {
		t.Fatalf("deadline %v, %v", next, err)
	}
	if _, err := c.passWakes(ctx, due); err != nil {
		t.Fatal(err)
	}
	w, err := c.readWake(ctx, actor, wakeExplicit, req.ID)
	if err != nil || w == nil || w.Status != wakeFired || w.Reason != "reconsider: Design paused" {
		t.Fatalf("deadline %+v %v", w, err)
	}
}
