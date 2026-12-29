package enginehost

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/store"
)

// Wait past tellRecorded, so an empty inbox proves silence even for a quick turn.
func TestWakeNoticeRouting(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	rig := newRestartRig(t, db)
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), NewNotifier(NotifierConfig{Route: rig.router}))
	var wakes atomic.Int32
	m.cronWake = func(string) { wakes.Add(1) }
	ctx := t.Context()
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(count int32, notices int, last string) {
		t.Helper()
		waitUntil(t, engineOf(m), "turn routed", func() bool { return wakes.Load() >= count })
		rig.router.Wait()
		rig.inbox.inbox.Wait()
		pushes, desk := rig.inbox.pushes(), rig.desk.got()
		if len(pushes) != notices || len(desk) != notices || pushes[notices-1].Summary != last ||
			desk[notices-1].Body != last {
			t.Errorf(
				"after wake %d, want %d notices ending with %q, desk %v, pushes %v",
				count,
				notices,
				last,
				desk,
				pushes,
			)
		}
	}
	check(1, 1, "fake reply 1")
	for i, key := range []string{"step:child", "command:pass", "command:handled-failure", "wake:batch", "goal:event", "goal:cron"} {
		deliver := m.Deliver
		if key == "goal:cron" {
			deliver = m.DeliverCron
		}
		if err = deliver(ctx, DeliverRequest{ID: id, PromptID: key, Text: "routine result"}); err != nil {
			t.Fatal(err)
		}
		check(int32(i+2), 1, "fake reply 1")
	}
	if err = m.Deliver(ctx, DeliverRequest{ID: id, PromptID: "wake:next", Text: "MIDTURN event"}); err != nil {
		t.Fatal(err)
	}
	// Even a client-chosen prompt ID that resembles an event belongs to the owner.
	if err = m.Say(ctx, SayRequest{ID: id, PromptID: "step:owner", Text: "owner words"}); err != nil {
		t.Fatal(err)
	}
	check(9, 2, "fake midturn 8") // Say and the turn's end both wake cron.
	if err = m.DeliverCron(ctx, DeliverRequest{ID: id, PromptID: "cron:daily", Text: "daily briefing"}); err != nil {
		t.Fatal(err)
	}
	check(10, 3, "fake reply 9")
	if err = m.Deliver(ctx, DeliverRequest{ID: id, PromptID: "delivery-build-notice-1", Text: "investigation returned"}); err != nil {
		t.Fatal(err)
	}
	check(11, 3, "fake reply 9")
}

func TestWakeNoticeGoalReplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ status, detail string }{
		{"complete", "all checks passed"},
		{"blocked", "choose a target"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			const id = "owner-session"
			db, path := openStore(t)
			addSessions(t, db, id)
			ctx := t.Context()
			rig := newRestartRig(t, db)
			goals := func(db *store.Store, rig restartRig) *Goals {
				return &Goals{
					DB:      db,
					Manager: &Manager{store: db, notifier: NewNotifier(NotifierConfig{Route: rig.router})},
					Wake:    func() {},
				}
			}
			c := goals(db, rig)
			var g goal.State
			if err := g.Set(id, goalOwner, goal.Spec{Objective: "build"}, fixedClock()); err != nil {
				t.Fatal(err)
			}
			if err := c.save(ctx, &g, 0); err != nil {
				t.Fatal(err)
			}
			cmd := goal.Command{Session: id, Operation: "report", Status: tc.status}
			if tc.status == "complete" {
				cmd.Evidence = tc.detail
			} else {
				cmd.Reason = tc.detail
			}
			report := func(c *Goals) {
				t.Helper()
				if _, err := c.apply(ctx, id, "goal_update", cmd); err != nil {
					t.Fatal(err)
				}
			}
			report(c)
			report(c)
			rig.router.Wait()
			rig.inbox.inbox.Wait()
			pushes, desk := rig.inbox.pushes(), rig.desk.got()
			if len(pushes) != 1 || len(desk) != 1 || !strings.Contains(pushes[0].Summary, tc.detail) ||
				!strings.Contains(desk[0].Body, tc.detail) {
				t.Fatalf("want one actionable %s notice, desk %v, pushes %v", tc.status, desk, pushes)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			restored := openRestartStore(t, path)
			again := newRestartRig(t, restored)
			report(goals(restored, again))
			again.router.Wait()
			again.inbox.inbox.Wait()
			if len(again.inbox.pushes()) != 0 || len(again.desk.got()) != 0 {
				t.Fatal("replayed notification")
			}
		})
	}
}

func TestWakeNoticeDecision(t *testing.T) {
	t.Parallel()
	db, _ := openStore(t)
	rig := newRestartRig(t, db)
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), NewNotifier(NotifierConfig{Route: rig.router}))
	ctx := t.Context()
	var wakes atomic.Int32
	m.cronWake = func(string) { wakes.Add(1) }
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, engineOf(m), "opening reply", func() bool { return wakes.Load() == 1 })
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	request := DeliverRequest{ID: id, PromptID: "wake:question", Text: "ASK"}
	if err = m.Deliver(ctx, request); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, engineOf(m), "question", func() bool { return len(rig.inbox.pushes()) >= 2 })
	if err = m.Deliver(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err = m.Answer(ctx, id, "ask-2", "red"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, engineOf(m), "answered", func() bool { return wakes.Load() >= 2 })
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	pushes, desk := rig.inbox.pushes(), rig.desk.got()
	if len(pushes) != 2 || len(desk) != 2 || pushes[1].Question != "Which color?" || pushes[1].Request != "ask-2" ||
		desk[1].Body != "Which color?" {
		t.Fatalf("want the opening reply and one decision, desk %v, pushes %v", desk, pushes)
	}
}

func TestWakeNoticeHeld(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{"BGAGENTSELF", "BGAGENTGONE"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			sink := &fakeSink{}
			m, path := newNoticeManager(t, fakeClaudePath(t), sink)
			clock := newIdleClock()
			m.now = clock.now
			ctx, dir := t.Context(), t.TempDir()
			id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "hello"})
			if err != nil {
				t.Fatal(err)
			}
			waitNotices(t, engineOf(m), sink)
			if err = m.Deliver(ctx, DeliverRequest{ID: id, PromptID: "step:child", Text: prompt}); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, engineOf(m), "held event", func() bool { return heldRow(t, m, id) })
			releaseAgent(t, dir)
			if prompt == "BGAGENTSELF" {
				waitHistory(
					t,
					engineOf(m),
					path,
					id,
					"self turn",
					func(h store.EngineHistory) bool { return turnEndCount(h) == 3 && h.State == "done" },
				)
				if err = m.Stop(ctx, id); err != nil {
					t.Fatal(err)
				}
			} else {
				waitUntil(
					t,
					engineOf(m),
					"agent ended",
					func() bool { row, e := m.store.EngineSession(ctx, id); return e == nil && !row.Background },
				)
				clock.advance(defaultIdleAfter)
				m.checkIdle(ctx)
				if historyOf(t, path, id).State != "done" {
					t.Fatal("held session not settled")
				}
			}
			if got := sink.got(); len(got) != 1 || got[0].Body != "fake reply 1" {
				t.Fatalf("unexpected held event notices %v", got)
			}
		})
	}
}

// A prompt sent before the owner's turn ends can be answered separately.
// The owner's notice is deferred to that second end and must keep its own body.
func TestWakeNoticeDeferredOwnerReply(t *testing.T) {
	t.Parallel()
	const id = "followed"
	ctx := t.Context()
	db, _ := openStore(t)
	addSessions(t, db, id)
	sink := &fakeSink{}
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), sink)
	working, done := "working", "done"
	err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "owner", Sender: store.PromptSenderOwner, Text: "question"},
		store.EnginePrompt{
			ID:       id,
			WriteID:  "wake",
			PromptID: "wake:batch",
			Sender:   store.PromptSenderEvent,
			Text:     "result",
		},
		store.EngineBlock{ID: id, Role: "assistant", Kind: "text", Text: "answer"},
		store.EngineTurnEnded{ID: id, Answered: []string{"owner"}},
		store.EngineSet{ID: id, Changes: store.EngineChanges{State: &working}},
		store.EngineBlock{ID: id, Role: "assistant", Kind: "text", Text: "routine"},
		store.EngineTurnEnded{ID: id, Answered: []string{"wake"}},
		store.EngineSet{ID: id, Changes: store.EngineChanges{State: &done}},
	}, fixedClock())
	if err != nil {
		t.Fatal(err)
	}
	m.notifyDone(ctx, &liveSession{id: id}, "routine")
	if got := sink.got(); len(got) != 1 || got[0].Body != "answer" {
		t.Fatalf("deferred notices %v", got)
	}
}

func TestWakeNoticeGoalLimit(t *testing.T) {
	t.Parallel()
	const id = "limited"
	db, _ := openStore(t)
	addSessions(t, db, id)
	sink := &fakeSink{}
	c := Goals{DB: db, Manager: &Manager{notifier: sink}}
	var g goal.State
	now := fixedClock()
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "verify", TokenBudget: 10}, now); err != nil {
		t.Fatal(err)
	}
	if err := c.save(t.Context(), &g, 0); err != nil {
		t.Fatal(err)
	}
	version := g.Revision
	g.Charge(10, 0, 0, now)
	if err := c.save(t.Context(), &g, version); err != nil {
		t.Fatal(err)
	}
	if err := c.save(t.Context(), &g, g.Revision); err != nil {
		t.Fatal(err)
	}
	if got := sink.got(); len(got) != 1 || !strings.Contains(got[0].Body, "token budget exhausted") {
		t.Fatalf("limit notices %v", got)
	}
}

func TestWakeNoticeRestartHeld(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()
	rig := newCrashRig(t, nil, false)
	id, err := rig.manager.Start(ctx, StartRequest{Dir: dir, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitHistory(
		t,
		engineOf(rig.manager),
		rig.path,
		id,
		"opening reply",
		func(h store.EngineHistory) bool { return h.State == "done" },
	)
	if err = rig.manager.Deliver(ctx, DeliverRequest{ID: id, PromptID: "wake:child", Text: "BGAGENTSELF"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, engineOf(rig.manager), "held event", func() bool { return heldRow(t, rig.manager, id) })
	rig.crash.refuse()
	m, sink := restartAfterCrash(t, rig)
	releaseAgent(t, dir)
	waitHistory(t, engineOf(m), rig.path, id, "restored turn", func(h store.EngineHistory) bool {
		return turnEndCount(h) == 3 && h.State == "done"
	})
	if err = m.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("re-adopted event raised %v", got)
	}
}
