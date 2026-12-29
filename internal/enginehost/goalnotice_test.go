package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

type noticeReadFailure struct {
	Store
	failures int
	prompts  []store.NoticePrompt
}

func (s *noticeReadFailure) NoticePrompts(context.Context, string) ([]store.NoticePrompt, error) {
	if s.failures > 0 {
		s.failures--
		return nil, errors.New("unavailable")
	}
	return s.prompts, nil
}

func TestWakeNoticeReadFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, sender string
		failures     int
		want         int
	}{
		{"event", store.PromptSenderEvent, 1, 0},
		{"owner", store.PromptSenderOwner, 1, 1},
		{"unavailable", store.PromptSenderEvent, 10, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := &fakeSink{}
			db := &noticeReadFailure{
				failures: tc.failures,
				prompts:  []store.NoticePrompt{{Sender: tc.sender, PromptID: "wake:one"}},
			}
			m := &Manager{store: db, notifier: sink, logger: slog.New(slog.DiscardHandler)}
			m.notifyDone(t.Context(), &liveSession{id: "s"}, "reply")
			if got := sink.got(); len(got) != tc.want || tc.want == 1 && got[0].Body != "reply" {
				t.Fatalf("notices after read failure %v", got)
			}
		})
	}
}

func TestWakeNoticeMixedRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const id = "mixed"
	db, path := openStore(t)
	addSessions(t, db, id)
	desk := &sessionDesk{}
	inbox := newNotifyInbox(t, db, fixedClock)
	router := route.New(route.Config{
		Now: fixedClock, After: storeBoundNeverFires, StoreAfter: storeBoundNeverFires,
		Desk: desk, Inbox: inbox.inbox, Log: &fakeRouteLog{},
		Viewing: func(key notice.Key) bool { return key.Session == id },
	})
	router.Attach(ctx, db)
	m := &Manager{store: db, notifier: NewNotifier(NotifierConfig{Route: router})}
	c := Goals{DB: db, Manager: m, Wake: func() {}}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "build"}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	cmd := goal.Command{Session: id, Operation: "report", Status: "complete", Evidence: "passed"}
	if _, err := c.apply(ctx, id, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	router.Wait()
	m.changed(ctx, id) // The next turn starts before the viewed notice can route.
	done := "done"
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "internal", Sender: store.PromptSenderEvent, PromptID: "wake:one"},
		store.EnginePrompt{
			ID:       id,
			WriteID:  "owner",
			Sender:   store.PromptSenderOwner,
			PromptID: "delivery-user-notice-1",
		},
		store.EngineTurnEnded{ID: id, Answered: []string{"internal", "owner"}},
		store.EngineSet{ID: id, Changes: store.EngineChanges{State: &done}},
	}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	m.notifyDone(ctx, &liveSession{id: id}, "owner reply")
	router.Wait()
	router.Close()
	if got := desk.got(); len(got) != 0 {
		t.Fatalf("posted while viewed %v", got)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restored := openRestartStore(t, path)
	rig := newRestartRig(t, restored)
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	pushes, posts := make([]string, 0, 2), make([]string, 0, 2)
	for _, n := range rig.inbox.pushes() {
		pushes = append(pushes, n.Summary)
	}
	for _, n := range rig.desk.got() {
		posts = append(posts, n.Body)
	}
	for _, got := range [][]string{posts, pushes} {
		if len(got) != 2 || !slices.Contains(got, "owner reply") ||
			!strings.Contains(strings.Join(got, " "), "passed") {
			t.Fatalf("restored desk %v, pushes %v", posts, pushes)
		}
	}
	rig.router.Seen(ctx, notice.Key{Session: id}, fixedClock().Unix())
	if open, err := restored.OpenAlerts(ctx); err != nil || len(open) != 0 {
		t.Fatalf("alerts after viewing session %v, err %v", open, err)
	}
}

// No standalone router write survives. Only a notice stored in the Goal
// transaction can be restored after this crash.
type dropRouterWrites struct{ *store.Store }

func (dropRouterWrites) PutNotice(context.Context, store.NoticeRow) error {
	return errors.New("router unavailable")
}

func TestWakeNoticeCommitRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const id = "crash"
	db, path := openStore(t)
	addSessions(t, db, id)
	desk := &sessionDesk{}
	inbox := newNotifyInbox(t, db, fixedClock)
	router := route.New(route.Config{
		Now: fixedClock, After: storeBoundNeverFires, StoreAfter: storeBoundNeverFires,
		Desk: desk, Log: &fakeRouteLog{}, Inbox: inbox.inbox,
	})
	router.Attach(ctx, dropRouterWrites{db})
	m := &Manager{store: db, notifier: NewNotifier(NotifierConfig{Route: router})}
	c := Goals{DB: db, Manager: m, Wake: func() {}}
	var g goal.State
	if err := g.Set(id, goalOwner, goal.Spec{Objective: "build"}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	cmd := goal.Command{Session: id, Operation: "report", Status: "blocked", Reason: "owner decision"}
	if _, err := c.apply(ctx, id, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	router.Wait()
	inbox.inbox.Wait()
	if got := desk.got(); len(got) != 0 || len(inbox.pushes()) != 0 {
		t.Errorf("sent before durable raise %v, pushes %v", got, inbox.pushes())
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restored := openRestartStore(t, path)
	rig := newRestartRig(t, restored)
	c.DB = restored
	m.store = restored
	m.notifier = NewNotifier(NotifierConfig{Route: rig.router})
	if _, err := c.apply(ctx, id, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	posts, pushes := rig.desk.got(), rig.inbox.pushes()
	if len(posts) != 1 || len(pushes) != 1 || !strings.Contains(posts[0].Body, cmd.Reason) ||
		posts[0].Body != pushes[0].Summary {
		t.Fatalf("restored desk %v, pushes %v", posts, pushes)
	}
}
