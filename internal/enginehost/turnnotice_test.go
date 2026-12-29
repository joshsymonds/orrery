package enginehost

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The next turn can commit while the previous notice is still unreadable.
// Neither its text nor a later Goal continuation may replace the owner's reply.
func TestOwnerReplyReadAcrossTurns(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := openStore(t)
	rig := newRestartRig(t, db)
	t.Cleanup(rig.router.Close)
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), NewNotifier(NotifierConfig{Route: rig.router}))
	clock := newSessionClock(fixedClock())
	m.afterFunc = clock.AfterFunc
	fault := &transientNoticeStore{Store: db, failures: 100}
	m.store = fault
	waitEnd := noticeTurnEnds(t, m)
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
	fault.failures = 0
	clock.advance(time.Second)
	rig.router.Wait()
	rig.inbox.inbox.Wait()
	posts, pushes := rig.desk.got(), rig.inbox.pushes()
	if len(posts) != 1 || posts[0].Body != "fake reply 1" || len(pushes) != 1 || pushes[0].Summary != "fake reply 1" {
		t.Fatalf("want only the owner reply, got desk %v, pushes %v", posts, pushes)
	}
}

// The manager signals cron after the turn's notification decision, even
// when the turn was held and there was no notice.
func noticeTurnEnds(t *testing.T, m *Manager) func() {
	t.Helper()
	ended := make(chan struct{}, 1)
	m.cronWake = func(id string) {
		if id != "" {
			ended <- struct{}{}
		}
	}
	guard, stop := waittest.Guard(t)
	t.Cleanup(stop)
	return func() {
		t.Helper()
		select {
		case <-ended:
		case <-guard:
			t.Fatal("turn did not finish notification")
		}
	}
}

// The owner's notice can still be pending in the router when an event
// launches a background agent whose completion starts another turn.
func TestOwnerReplyHeldEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	sink := &fakeSink{}
	m, _ := newNoticeManager(t, fakeClaudePath(t), sink)
	waitEnd := noticeTurnEnds(t, m)
	dir := t.TempDir()
	id, err := m.Start(ctx, StartRequest{Dir: dir, Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitEnd()
	if err = m.Deliver(ctx, DeliverRequest{ID: id, PromptID: "step:child", Text: "BGAGENTSELF"}); err != nil {
		t.Fatal(err)
	}
	waitEnd()
	if !heldRow(t, m, id) {
		t.Fatal("internal turn was not held")
	}
	releaseAgent(t, dir)
	waitEnd()
	if got, changes := sink.got(), sink.changedCalls(); len(got) != 1 || got[0].Body != "fake reply 1" ||
		len(changes) != 0 {
		t.Fatalf("want the owner reply with no cancellation, got %v, changes %v", got, changes)
	}
}

type unavailableDeferredBody struct{ *store.Store }

func (s unavailableDeferredBody) DeferredReply(context.Context, string, int64) (string, error) {
	return "", errors.New("body unavailable")
}

func TestOwnerReplyDeferredAtNextEnd(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const id = "example-session"
	db, _ := openStore(t)
	addSessions(t, db, id)
	sink := &fakeSink{}
	m := newNoticeManagerOn(t, db, fakeClaudePath(t), sink)
	m.store = unavailableDeferredBody{db}
	m.afterFunc = storeBoundNeverFires
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EnginePrompt{ID: id, WriteID: "owner", Sender: store.PromptSenderOwner},
		store.EnginePrompt{ID: id, WriteID: "event", Sender: store.PromptSenderEvent},
		store.EngineBlock{ID: id, Role: "assistant", Kind: "text", Text: "answer"},
		store.EngineTurnEnded{ID: id, Answered: []string{"owner"}},
		store.EngineBlock{ID: id, Role: "assistant", Kind: "text", Text: "private"},
		store.EngineTurnEnded{ID: id, Answered: []string{"event"}},
		store.EngineSet{ID: id, Changes: store.EngineChanges{State: new("done")}},
	}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	m.notifyDone(ctx, &liveSession{id: id}, "private")
	m.finishReply(ctx, id, true)
	if got := sink.got(); len(got) != 1 || got[0].Body != "answer" {
		t.Fatalf("want only the earlier answer, got %v", got)
	}
}

func TestOwnerReplyReopenedTurnReadFailure(t *testing.T) {
	t.Parallel()
	sink := &fakeSink{}
	db := &noticeReadFailure{failures: 1, prompts: []store.NoticePrompt{{Sender: store.PromptSenderOwner}}}
	m := NewManager(Config{Store: db, Notifier: sink})
	t.Cleanup(m.Close)
	m.openedTurnChanged(t.Context(), "example-session")
	if changes := sink.changedCalls(); len(changes) != 0 {
		t.Fatalf("unreadable audience cancelled a pending reply: %v", changes)
	}
	m.openedTurnChanged(t.Context(), "example-session")
	if changes := sink.changedCalls(); len(changes) != 1 || changes[0] != "example-session" {
		t.Fatalf("owner turn did not report the change: %v", changes)
	}
}
