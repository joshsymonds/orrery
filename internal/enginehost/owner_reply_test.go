package enginehost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Stop the first routing decision before the desk post or inbox raise, then
// let a routine turn run all the way through its own notification decision.
func TestOwnerReplySurvivesInternalTurn(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"routing", "reading"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			checkPendingReply(t, mode == "reading")
		})
	}
}

type transientNoticeStore struct {
	*store.Store
	failures int
}

func (s *transientNoticeStore) NoticePrompts(ctx context.Context, id string) ([]store.NoticePrompt, error) {
	if s.failures > 0 {
		s.failures--
		return nil, errors.New("unavailable")
	}
	return s.Store.NoticePrompts(ctx, id)
}

func checkPendingReply(t *testing.T, readFailure bool) {
	t.Helper()
	ctx := t.Context()
	db, _ := openStore(t)
	desk := &sessionDesk{}
	inbox := newNotifyInbox(t, db, fixedClock)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	router := route.New(route.Config{
		Now: fixedClock, StoreAfter: storeBoundNeverFires,
		Desk: desk, Inbox: inbox.inbox, Log: &fakeRouteLog{},
		Viewing: func(notice.Key) bool {
			<-release
			return false
		},
	})
	defer router.Close()
	defer resume()
	router.Attach(ctx, db)
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), NewNotifier(NotifierConfig{Route: router}))
	if readFailure {
		// No timer can rescue this notice before the next turn ends.
		m.afterFunc = storeBoundNeverFires
		m.store = &transientNoticeStore{Store: db, failures: 2}
	}
	ended := make(chan struct{}, 1)
	m.cronWake = func(id string) {
		if id != "" {
			ended <- struct{}{}
		}
	}
	guard, stop := waittest.Guard(t)
	defer stop()
	waitEnd := func() {
		t.Helper()
		select {
		case <-ended:
		case <-guard:
			t.Fatal("turn did not finish notification")
		}
	}
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitEnd()
	if err = m.Deliver(ctx, DeliverRequest{ID: id, PromptID: "step:child", Text: "routine"}); err != nil {
		t.Fatal(err)
	}
	waitEnd()
	if err = m.DeliverCron(ctx, DeliverRequest{ID: id, PromptID: "goal:next", Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	waitEnd()
	resume()
	router.Wait()
	inbox.inbox.Wait()
	posts, pushes := desk.got(), inbox.pushes()
	if len(posts) != 1 || posts[0].Body != "fake reply 1" || len(pushes) != 1 || pushes[0].Summary != "fake reply 1" {
		t.Fatalf("want only the owner reply, got desk %v, pushes %v", posts, pushes)
	}
}

type deferredReadFailure struct {
	*noticeReadFailure
	failBody int
}

func (s *deferredReadFailure) DeferredReply(_ context.Context, _ string, seq int64) (string, error) {
	if s.failBody > 0 {
		s.failBody--
		return "", errors.New("unavailable")
	}
	if seq != 1 {
		return "", errors.New("wrong turn")
	}
	return "earlier answer", nil
}

func TestOwnerReplyReadRecovery(t *testing.T) {
	t.Parallel()
	owner := store.NoticePrompt{Sender: store.PromptSenderOwner, TurnSeq: 1}
	event := store.NoticePrompt{Sender: store.PromptSenderEvent, TurnSeq: 2}
	for _, tc := range []struct {
		name                  string
		prompts               []store.NoticePrompt
		failPrompts, failBody int
		want                  string
	}{
		{"owner", []store.NoticePrompt{owner}, 2, 0, "latest"},
		{"internal", []store.NoticePrompt{event}, 3, 0, ""},
		{"followed", []store.NoticePrompt{event, owner}, 3, 2, "earlier answer"},
		{"deferred", []store.NoticePrompt{event, owner}, 0, 2, "earlier answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := newSessionClock(fixedClock())
			db := &deferredReadFailure{
				noticeReadFailure: &noticeReadFailure{failures: tc.failPrompts, prompts: tc.prompts},
				failBody:          tc.failBody,
			}
			sink := &fakeSink{}
			m := NewManager(Config{Store: db, Notifier: sink, AfterFunc: clock.AfterFunc})
			defer m.Close()
			m.notifyDone(t.Context(), &liveSession{id: "example-session"}, "latest")
			for range 6 {
				clock.advance(time.Second)
			}
			got := sink.got()
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("internal reply exposed %v", got)
				}
			} else if len(got) != 1 || got[0].Body != tc.want {
				t.Fatalf("want only %q after recovery, got %v", tc.want, got)
			}
		})
	}
}

// A store that refuses notice reads must not hold up the session pump or
// force Seen to wait for the store to recover.
func TestOwnerReplyRetryYieldsToSeen(t *testing.T) {
	t.Parallel()
	const id = "example-session"
	ctx := t.Context()
	db, _ := openStore(t)
	addSessions(t, db, id)
	clock := newSessionClock(fixedClock())
	sink := &fakeSink{}
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), sink)
	fault := &noticeReadFailure{
		Store:    db,
		failures: 4,
		prompts:  []store.NoticePrompt{{Sender: store.PromptSenderOwner}},
	}
	m.store = fault
	m.afterFunc = clock.AfterFunc
	m.notifyDone(ctx, &liveSession{id: id}, "answer")
	if got := sink.got(); len(got) != 0 || fault.failures == 0 {
		t.Fatalf("session waited through the outage, got notices %v", got)
	}
	if err := m.Seen(ctx, id); err != nil {
		t.Fatal(err)
	}
	fault.failures = 0
	clock.advance(time.Second)
	if got := sink.got(); len(got) != 0 {
		t.Fatalf("retry delivered after Seen: %v", got)
	}
}

func TestOwnerReplyReadOnClose(t *testing.T) {
	t.Parallel()
	clock := newSessionClock(fixedClock())
	db := &noticeReadFailure{failures: 2, prompts: []store.NoticePrompt{{Sender: store.PromptSenderOwner}}}
	sink := &fakeSink{}
	m := NewManager(Config{Store: db, Notifier: sink, AfterFunc: clock.AfterFunc})
	m.notifyDone(t.Context(), &liveSession{id: "example-session"}, "answer")
	m.Close()
	clock.advance(time.Second)
	if got := sink.got(); len(got) != 1 || got[0].Body != "answer" {
		t.Fatalf("want one recovered reply through shutdown, got %v", got)
	}
}
