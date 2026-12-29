package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/wake"
)

func TestWakeBusyCoverage(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "director"
	addSessions(t, db, actor)
	busy, mandatory, stamp := true, false, "base"
	var sent []string
	c := Goals{
		DB:      db,
		Wake:    func() {},
		Command: func(context.Context, string, string) (string, time.Time, error) { return "passed", now, nil },
		Design:  func(context.Context, string, string) (string, bool, bool, error) { return stamp, true, mandatory, nil },
		DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			if busy {
				return ErrSessionBusy
			}
			sent = append(sent, r.PromptID)
			return startWakePrompt(ctx, db, r, now)
		},
	}
	if err := c.CommandPending(ctx, actor, "hit"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.registerWake(ctx, actor, wake.Request{ID: "optional", DesignID: "D"}, now); err != nil {
		t.Fatal(err)
	}
	pass := func() {
		t.Helper()
		if _, err := c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	stamp = "progress"
	pass()
	if _, err := c.registerWake(ctx, actor, wake.Request{ID: "batch", Commands: []string{"hit"}}, now); err != nil {
		t.Fatal(err)
	}
	busy, mandatory, stamp = false, true, "notice"
	pass()
	pass()
	if !slices.Equal(sent, []string{"wake:batch"}) {
		t.Fatalf("delivered %v", sent)
	}
}

func TestWakeLegacyAndDigest(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "legacy"
	addSessions(t, db, actor)
	ids := []string{"a", "b"}
	for _, id := range ids {
		if err := db.ApplyEngine(
			ctx,
			[]store.EngineOp{
				store.StepAdd{ID: id, Agent: "research", Prompt: "check", Caller: store.Caller{Session: actor}},
			},
			now,
		); err != nil {
			t.Fatal(err)
		}
	}
	c := Goals{DB: db, Wake: func() {}}
	if _, err := c.wakeAction(ctx, actor, "wake_when", wake.Request{ID: "group", Steps: ids, Mode: "all"}); err != nil {
		t.Error(err)
	}
	if _, err := c.wakeAction(ctx, actor, "wake_cancel", wake.Request{ID: "group"}); err != nil {
		t.Error(err)
	}
	for _, id := range ids {
		if err := db.ApplyEngine(
			ctx,
			[]store.EngineOp{store.StepEnd{ID: id, End: "done", Status: "passed"}},
			now,
		); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := c.digest(ctx, actor, ids)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.saveWake(ctx, digest, now, false); err != nil {
		t.Fatal(err)
	}
	if _, err = c.registerWake(
		ctx,
		actor,
		wake.Request{ID: digest.ID, At: now.Add(time.Hour).Format(time.RFC3339)},
		now,
	); err == nil {
		t.Error("explicit wait shadowed digest")
	}
	view, err := c.inspectWake(ctx, actor, digest.ID)
	got, ok := view.(wakeView)
	if err != nil || !ok || !slices.Equal(got.Steps, ids) {
		t.Fatalf("lookup %+v, %v", view, err)
	}
}

func TestWakeGoalReceiptAccess(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "director"
	addSessions(t, db, actor)
	var access error
	c := Goals{
		DB:           db,
		Wake:         func() {},
		CommandScope: func(context.Context, string, string) (bool, error) { return true, nil },
		Command:      func(context.Context, string, string) (string, time.Time, error) { return "passed", now, access },
	}
	var g goal.State
	if err := g.Set(actor, goalOwner, goal.Spec{Objective: "observe"}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	due := now.Add(time.Hour)
	req := wake.Request{ID: "watch", Commands: []string{"private"}, ReconsiderAt: due.Format(time.RFC3339)}
	if _, err := c.registerWake(ctx, actor, req, now); err != nil {
		t.Fatal(err)
	}
	if _, err := c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, code := range []connect.Code{connect.CodeFailedPrecondition, connect.CodePermissionDenied, connect.CodeUnknown} {
		g, err := c.load(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		access = connect.NewError(code, errors.New("unavailable"))
		if code == connect.CodeUnknown {
			access = nil
		}
		if err = c.receive(ctx, &g, now); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(g.Reason, "private") || strings.Contains(g.Reason, "passed") || g.Ready != (access == nil) {
			t.Errorf("%v receipt %+v", code, g)
		}
		if err = c.receive(ctx, &g, due); err != nil || !g.Ready {
			t.Fatalf("finite reconsideration %+v %v", g, err)
		}
	}
}

func TestGoalDiscardReceipt(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	writer := NewWriter(WriterConfig{Applier: db})
	startRun(t, writer)
	m := NewManager(Config{Store: db, Writer: writer, Now: fixedClock})
	for _, id := range []string{"before", "after"} {
		addSessions(t, db, id)
		c := Goals{DB: db}
		var g goal.State
		if err := g.Set(id, goalOwner, goal.Spec{Objective: "finish"}, now); err != nil {
			t.Fatal(err)
		}
		g.Ready = true
		if err := c.save(ctx, &g, 0); err != nil {
			t.Fatal(err)
		}
		key := nextGoalPrompt(&g)
		apply := func(ops ...store.EngineOp) {
			t.Helper()
			if err := db.ApplyEngine(ctx, ops, now); err != nil {
				t.Fatal(err)
			}
		}
		observe := func() {
			t.Helper()
			prior := g.Revision
			if err := c.observe(ctx, &g, now); err != nil {
				t.Fatal(err)
			}
			if err := c.save(ctx, &g, prior); err != nil {
				t.Fatal(err)
			}
		}
		apply(
			store.EnginePrompt{ID: id, Sender: store.PromptSenderCron, PromptID: key, WriteID: "lost"},
			store.EnginePromptState{ID: id, WriteID: "lost", State: store.PromptQueued},
		)
		if id == "after" {
			observe()
		}
		apply(store.EnginePromptState{ID: id, WriteID: "lost", State: store.PromptDiscarded})
		c = Goals{DB: db}
		var err error
		g, err = c.load(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		observe()
		if !g.Ready || g.Continuations != 0 {
			t.Errorf("%s lost continuation %+v", id, g)
		}
		ado := &adoption{id: id, left: make(chan struct{})}
		m.mu.Lock()
		m.attachWaits[id] = ado
		m.mu.Unlock()
		for range 2 {
			if err = m.deliverGoal(
				ctx,
				DeliverRequest{ID: id, PromptID: nextGoalPrompt(&g), Text: g.Prompt(now)},
			); err != nil {
				t.Fatal(err)
			}
		}
		m.leaveAttachWait(ado)
		prompts, e := db.HolderPrompts(ctx, id)
		if e != nil || len(prompts) != 1 || prompts[0].EventID != key {
			t.Fatalf("retry %+v %v", prompts, e)
		}
		apply(store.EnginePromptState{ID: id, WriteID: prompts[0].WriteID, State: store.PromptStarted})
		observe()
		if g.Ready || g.Continuations != 1 {
			t.Errorf("%s started %+v", id, g)
		}
	}
}

type wakeQueueDriver struct {
	session.Driver
	sent []string
}

func (*wakeQueueDriver) UnansweredPrompts() int      { return 0 }
func (*wakeQueueDriver) Applied(string) bool         { return false }
func (*wakeQueueDriver) ExpectPrompt(string)         {}
func (d *wakeQueueDriver) Prompt(id, _ string) error { d.sent = append(d.sent, id); return nil }

func TestWakeQueuedAccess(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	ctx, now := t.Context(), fixedClock()
	const actor = "queued"
	addSessions(t, db, actor)
	writer := NewWriter(WriterConfig{Applier: db})
	startRun(t, writer)
	m := NewManager(Config{Store: db, Writer: writer, Now: fixedClock})
	var paused bool
	c := Goals{
		DB:           db,
		Manager:      m,
		Wake:         func() {},
		CommandScope: func(context.Context, string, string) (bool, error) { return true, nil },
		Command: func(context.Context, string, string) (string, time.Time, error) {
			if paused {
				return "", time.Time{}, connect.NewError(connect.CodeFailedPrecondition, errors.New("paused"))
			}
			return "passed", now, nil
		},
		DeliverEvent: func(ctx context.Context, r DeliverRequest) error {
			return db.ApplyEngine(
				ctx,
				[]store.EngineOp{
					store.EnginePrompt{
						ID:       actor,
						Sender:   store.PromptSenderEvent,
						Text:     r.Text,
						PromptID: r.PromptID,
						WriteID:  "sensitive",
					},
					store.EnginePromptState{ID: actor, WriteID: "sensitive", State: store.PromptQueued},
				},
				now,
			)
		},
	}
	if err := c.PrepareWakes(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CommandPending(ctx, actor, "private"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.passWakes(ctx, now); err != nil {
		t.Fatal(err)
	}
	paused = true
	prompts, err := db.HolderPrompts(ctx, actor)
	if err != nil || len(prompts) != 1 {
		t.Fatal(prompts, err)
	}
	d := &wakeQueueDriver{}
	live := primeConversation(t, m, actor, d)
	if len(d.sent) != 0 {
		t.Fatalf("started %v during pause", d.sent)
	}
	if live.turning {
		t.Error("discarded command still holds a turn")
	}
	paused = false
	c.DeliverEvent = func(ctx context.Context, r DeliverRequest) error {
		d.sent = append(d.sent, r.PromptID)
		return startWakePrompt(ctx, db, r, now)
	}
	for range 2 {
		if _, err = c.passWakes(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(d.sent, []string{"command:private"}) {
		t.Fatal(d.sent)
	}
	if err = m.DeliverCron(ctx, DeliverRequest{ID: actor, PromptID: "cron:due", Text: "independent"}); err != nil {
		t.Fatalf("cron after discard: %v", err)
	}
}
