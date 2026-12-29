package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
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
				return startWakePrompt(ctx, db, r, now)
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

func startWakePrompt(ctx context.Context, db *store.Store, r DeliverRequest, now time.Time) error {
	return db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: r.ID, WriteID: r.PromptID, PromptID: r.PromptID, Sender: store.PromptSenderEvent},
		store.EnginePromptState{ID: r.ID, WriteID: r.PromptID, State: store.PromptStarted},
	}, now)
}

func TestWakeMixedPause(t *testing.T) {
	db, _ := openStore(t)
	now := fixedClock()
	due := now.Add(time.Hour)
	for _, tc := range []struct {
		name, mode, design string
		busy, transfer     bool
	}{
		{name: "ordinary", mode: "any"},
		{name: "deadline", mode: "all"},
		{name: "transfer", mode: "all", transfer: true},
		{name: "design", mode: "any", design: "D"},
		{name: "unsent", mode: "any", busy: true},
		{name: "unsent-all", mode: "all", busy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, actor := t.Context(), tc.name
			addSessions(t, db, actor)
			var paused, busy, revoked bool
			var sent []string
			ordinary, director := "running", "running"
			pause := connect.NewError(connect.CodeFailedPrecondition, errors.New("paused"))
			c := Goals{
				DB: db, Wake: func() {},
				CommandScope: func(_ context.Context, _, id string) (bool, error) { return id == "director", nil },
				Command: func(_ context.Context, _, id string) (string, time.Time, error) {
					if id == "ordinary" {
						return ordinary, now, nil
					}
					if revoked {
						return "", time.Time{}, connect.NewError(
							connect.CodePermissionDenied,
							errors.New("transferred"),
						)
					}
					if paused {
						return "", time.Time{}, pause
					}
					return director, now, nil
				},
				Design: func(context.Context, string, string) (string, bool, bool, error) {
					if paused {
						return "", false, false, pause
					}
					return "same", true, false, nil
				},
				DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
					if busy {
						return ErrSessionBusy
					}
					if paused && strings.Contains(r.Text, "command:director") {
						t.Errorf("paused command in prompt %s", r.Text)
					}
					sent = append(sent, r.PromptID)
					return startWakePrompt(ctx, db, r, now)
				},
			}
			req := wake.Request{ID: "mixed", Mode: tc.mode, Commands: []string{"ordinary", "director"},
				DesignID: tc.design, At: due.Format(time.RFC3339)}
			for _, id := range req.Commands {
				if err := c.CommandPending(ctx, actor, id); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := c.registerWake(ctx, actor, req, now); err != nil {
				t.Fatal(err)
			}
			pass := func(at time.Time) time.Time {
				t.Helper()
				next, err := c.passWakes(ctx, at)
				if err != nil {
					t.Fatal(err)
				}
				return next
			}
			ordinary = "passed"
			if tc.busy {
				director = "passed"
				busy = true
				pass(now)
				busy = false
			}
			paused = true
			next := pass(now)
			reason := "command:ordinary"
			if tc.mode == "all" {
				if !next.Equal(due) || len(sent) != 0 {
					t.Fatalf("while waiting for all, deadline %v, sent %v", next, sent)
				}
				view, err := c.inspectWake(ctx, actor, req.ID)
				v, ok := view.(wakeView)
				if err != nil || !ok || len(v.Results) != 1 || v.Results[0].Ref != "command:ordinary" ||
					strings.Contains(v.Reason, "command:director") {
					t.Fatalf("inspection before deadline %+v, err %v", view, err)
				}
				repeated, err := c.registerWake(ctx, actor, req, now)
				if err != nil || repeated.Reason != v.Reason || !slices.Equal(repeated.Results, v.Results) {
					t.Fatalf("retry during pause %+v, err %v", repeated, err)
				}
			}
			if tc.transfer {
				paused, revoked = false, true
				pass(now)
				pass(due)
				if !slices.Equal(sent, []string{"command:ordinary"}) {
					t.Fatalf("after transfer %v", sent)
				}
				return
			}
			if tc.mode == "all" {
				pass(due)
				reason = "at " + req.At
			}
			pass(due)
			w, err := c.readWake(ctx, actor, wakeExplicit, req.ID)
			if err != nil || w == nil || !strings.Contains(w.Reason, reason) || len(w.Results) != 1 ||
				w.Results[0].Ref != "command:ordinary" || !slices.Equal(sent, []string{"wake:mixed"}) {
				t.Fatalf("during pause sent %v, wake %+v, err %v", sent, w, err)
			}
			paused, director = false, "passed"
			pass(due)
			pass(due)
			if !slices.Equal(sent, []string{"wake:mixed", "command:director"}) {
				t.Fatalf("after resume %v", sent)
			}
		})
	}
}
