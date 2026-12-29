package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/goal"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
)

type noticeReadFailure struct {
	Store
	failures  int
	recovered bool
	prompts   []store.NoticePrompt
}

func (s *noticeReadFailure) NoticePrompts(context.Context, string) ([]store.NoticePrompt, error) {
	if s.failures > 0 {
		s.failures--
		return nil, errors.New("unavailable")
	}
	s.recovered = true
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
			clock := newSessionClock(fixedClock())
			m := NewManager(Config{Store: db, Notifier: sink, AfterFunc: clock.AfterFunc})
			defer m.Close()
			m.notifyDone(t.Context(), &liveSession{id: "s"}, "reply")
			if got := sink.got(); len(got) != tc.want || tc.want == 1 && got[0].Body != "reply" {
				t.Fatalf("notices after read failure %v", got)
			}
			for range tc.failures {
				clock.advance(time.Second)
			}
			if !db.recovered {
				t.Fatal("notice retries never reached a successful read")
			}
			if got := sink.got(); len(got) != tc.want {
				t.Fatalf("unexpected notices during retry or recovery %v", got)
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

type failNoticeRead struct {
	*store.Store
	fail string
}

func (s *failNoticeRead) NoticeIDFloor(ctx context.Context) (int64, error) {
	if s.fail == "floor" {
		s.fail = ""
		return 0, errors.New("floor unavailable")
	}
	return s.Store.NoticeIDFloor(ctx)
}

func (s *failNoticeRead) Notices(ctx context.Context) ([]store.NoticeRow, error) {
	if s.fail == "rows" {
		s.fail = ""
		return nil, errors.New("rows unavailable")
	}
	return s.Store.Notices(ctx)
}

func TestWakeNoticeCommitRestart(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"none", "floor", "rows"} {
		t.Run(failure, func(t *testing.T) {
			t.Parallel()
			checkWakeNoticeRestart(t, failure)
		})
	}
}

func checkWakeNoticeRestart(t *testing.T, failure string) {
	t.Helper()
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
	router.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	restored := openRestartStore(t, path)
	rows, err := restored.Notices(ctx)
	if err != nil || len(rows) != 1 || rows[0].AlertID == "" {
		t.Fatalf("committed notices %v, err %v", rows, err)
	}
	clock := newSessionClock(fixedClock())
	rig := restartRig{desk: &sessionDesk{}, inbox: newNotifyInbox(t, restored, clock.Now)}
	rig.router = route.New(route.Config{
		Now: clock.Now, After: clock.AfterFunc, StoreAfter: storeBoundNeverFires,
		Desk: rig.desk, Log: &fakeRouteLog{}, Inbox: rig.inbox.inbox,
		Rebuild: map[string]route.Rebuild{SessionSource: RestoreNotice},
	})
	rig.router.Attach(ctx, &failNoticeRead{Store: restored, fail: failure})
	c.DB = restored
	m.store = restored
	m.notifier = NewNotifier(NotifierConfig{Route: rig.router})
	if _, err := c.apply(ctx, id, "goal_update", cmd); err != nil {
		t.Fatal(err)
	}
	clock.advance(route.RowRetry)
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	posts, pushes := rig.desk.got(), rig.inbox.pushes()
	if len(posts) != 1 || len(pushes) != 1 || !strings.Contains(posts[0].Body, cmd.Reason) ||
		posts[0].Body != pushes[0].Summary {
		t.Fatalf("restored desk %v, pushes %v", posts, pushes)
	}
	if pushes[0].ID != rows[0].AlertID || pushes[0].Session != id {
		t.Errorf("push lost event or session: %+v", pushes[0])
	}
	m.notifyNotice(ctx, Notice{Session: id, State: "done", Body: "owner reply"})
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	if pending, readErr := restored.Notices(ctx); readErr != nil || len(pending) != 0 {
		t.Fatalf("pending after settlement %v, err %v", pending, readErr)
	}
	rig.router.Close()
	if err = restored.Close(); err != nil {
		t.Fatal(err)
	}
	checkSettledSession(t, path, id, rows[0].AlertID, clock.Now().Unix())
}

// Reopen after both alerts have settled, when the router has no pending rows
// to tell it which session owns the blocker.
func checkSettledSession(t *testing.T, path, id, eventID string, seen int64) {
	t.Helper()
	ctx := t.Context()
	restarted := openRestartStore(t, path)
	again := newRestartRig(t, restarted)
	defer again.router.Close()
	again.router.Wait()
	again.inbox.inbox.Wait()
	if len(again.desk.got()) != 0 || len(again.inbox.pushes()) != 0 {
		t.Fatal("settled notices repeated")
	}
	list, err := again.inbox.inbox.List(ctx, clientinbox.Caller{}, nil)
	if err != nil || len(list.GetAlerts()) != 2 {
		t.Fatalf("inbox after restart %v, err %v", list, err)
	}
	for _, alert := range list.GetAlerts() {
		if alert.GetKey() != "session:"+id {
			t.Errorf("web Open needs the session key, got %q", alert.GetKey())
		}
	}
	item, err := again.inbox.inbox.Item(ctx, clientinbox.ItemAlert, eventID)
	if err != nil || item.GetAlert().GetKey() != "session:"+id {
		t.Errorf("streamed blocker %v, err %v", item, err)
	}
	again.router.Seen(ctx, notice.Key{Session: id}, seen)
	if open, readErr := restarted.OpenAlerts(ctx); readErr != nil || len(open) != 0 {
		t.Fatalf("alerts after viewing session %v, err %v", open, readErr)
	}
	if clears := again.inbox.clears(); len(clears) != 2 || clears[0].Session != id || clears[1].Session != id {
		t.Fatalf("session push clears %v", clears)
	}
}

func TestWakeNoticeExpiryAfterFloorFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const id = "expires"
	db, _ := openStore(t)
	addSessions(t, db, id)
	clock := newSessionClock(fixedClock())
	desk := &sessionDesk{}
	inbox := newNotifyInbox(t, db, clock.Now)
	router := route.New(route.Config{
		Now: clock.Now, After: clock.AfterFunc, StoreAfter: storeBoundNeverFires,
		Desk: desk, Log: &fakeRouteLog{}, Inbox: inbox.inbox,
	})
	defer router.Close()
	router.Attach(ctx, &failNoticeRead{Store: db, fail: "floor"})
	m := NewManager(Config{Store: db, Notifier: NewNotifier(NotifierConfig{Route: router})})
	driver := &goalInterruptDriver{}
	m.sessions[id] = &liveSession{id: id, turning: true, sess: &session.Attached{Driver: driver}}
	c := Goals{DB: db, Manager: m, Now: clock.Now, Logger: slog.New(slog.DiscardHandler)}
	var g goal.State
	spec := goal.Spec{Objective: "build", Duration: "1h"}
	if err := g.Set(id, goalOwner, spec, clock.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := c.save(ctx, &g, 0); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "goal", Sender: store.PromptSenderCron, PromptID: nextGoalPrompt(&g)},
		store.EnginePromptState{ID: id, WriteID: "goal", State: store.PromptStarted},
	}, clock.Now()); err != nil {
		t.Fatal(err)
	}
	// Expiry cannot wait for the router's next timer after the store recovers.
	c.Pass(ctx, clock.Now())
	got, err := c.load(ctx, id)
	if err != nil || got.Status != goalLimited || got.Settling || driver.sent != 1 {
		t.Errorf("expiry status %q, settling %v, interrupts %d, err %v", got.Status, got.Settling, driver.sent, err)
	}
	clock.advance(route.RowRetry)
	c.Pass(ctx, clock.Now())
	router.Wait()
	inbox.inbox.Wait()
	posts, pushes := desk.got(), inbox.pushes()
	if len(posts) != 1 || len(pushes) != 1 || !strings.Contains(posts[0].Body, "deadline reached") || driver.sent != 1 {
		t.Fatalf("limit posts %v, pushes %v, interrupts %d", posts, pushes, driver.sent)
	}
}
