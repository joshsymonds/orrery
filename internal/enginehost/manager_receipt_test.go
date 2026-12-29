package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestManagerReceiptSeparatesOwnerAndEvent(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, path := newTestManager(t, fakeClaudePath(t))
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: "HANG"})
	if err != nil {
		t.Fatal(err)
	}
	waitHistory(t, engineOf(m), path, id, "held turn", func(h store.EngineHistory) bool {
		return hasBlock(t, h, "fake hanging 1")
	})
	owner := func(key string) {
		t.Helper()
		if err := m.Say(ctx, SayRequest{ID: id, Text: "owner", PromptID: key}); err != nil {
			t.Fatal(err)
		}
	}
	event := func(key string) {
		t.Helper()
		if err := m.Deliver(ctx, DeliverRequest{ID: id, Text: "event", PromptID: key}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		owner("wake:first")
		event("wake:first")
		event("digest:second")
		owner("digest:second")
	}
	want := []deliveredPrompt{
		{Text: "HANG"},
		{Text: "owner", Sender: store.PromptSenderOwner, PromptID: "wake:first"},
		{Text: "event", Sender: store.PromptSenderEvent, PromptID: "wake:first"},
		{Text: "event", Sender: store.PromptSenderEvent, PromptID: "digest:second"},
		{Text: "owner", Sender: store.PromptSenderOwner, PromptID: "digest:second"},
	}
	if got := enginePromptsOf(t, historyOf(t, path, id)); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	texts, err := m.Withdraw(ctx, id, "digest:second")
	if err != nil || !slices.Equal(texts, []string{"owner"}) {
		t.Fatalf("withdraw owner after event: %q, %v", texts, err)
	}
}

// A failed read while checking whether a refused delivery wrote anything
// must not turn the refusal into a permanent answer for this prompt.
type interruptedReceiptStore struct {
	*store.Store
	reads  int
	moving bool
}

func (s *interruptedReceiptStore) WakeReceipt(ctx context.Context, id, prompt string, after int64) (bool, bool, error) {
	s.reads++
	if s.moving && s.reads == 2 {
		return false, false, errors.New("temporary receipt read failure")
	}
	return s.Store.WakeReceipt(ctx, id, prompt, after)
}

func TestManagerReceiptRetriesBusyAfterMove(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: db})
	startRun(t, writer)
	receipts := &interruptedReceiptStore{Store: db, moving: true}
	m := newReconcileManager(t, receipts, writer, &fakeSink{})
	id, err := m.Start(ctx, StartRequest{Dir: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	req := DeliverRequest{ID: id, PromptID: "digest:move", Text: "steps ended"}
	m.moving.Store(id, true)
	if err = m.Deliver(ctx, req); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("during move: %v", err)
	}
	m.moving.Delete(id)
	receipts.moving = false
	for range 2 {
		if err = m.Deliver(ctx, req); err != nil {
			t.Fatalf("after move: %v", err)
		}
	}
	if got := promptIDsOf(t, historyOf(t, path, id)); !slices.Equal(got, []string{"", req.PromptID}) {
		t.Fatalf("prompt IDs after move: %q", got)
	}
}

func TestManagerReceiptUsesDecisionCursor(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	m, _ := newTestManager(t, fakeClaudePath(t))
	db := storeOf(t, m)
	req := DeliverRequest{ID: "caller", PromptID: "wake:later", Text: "wake"}
	if err := db.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: req.ID, Dir: t.TempDir(), State: "stopped"},
		store.EnginePrompt{
			ID: req.ID, Text: "prior", PromptID: req.PromptID, WriteID: "first", Sender: store.PromptSenderEvent,
		},
		store.EnginePromptState{ID: req.ID, WriteID: "first", State: store.PromptStarted},
	}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	if err := m.Deliver(ctx, req); err != nil {
		t.Fatalf("unbounded retry should find the prior event: %v", err)
	}
	after, err := db.GoalCursor(ctx, req.ID)
	if err != nil {
		t.Fatal(err)
	}
	req.After = after
	if err = m.Deliver(ctx, req); !errors.Is(err, ErrCallerStopped) {
		t.Fatalf("prior event suppressed the new wake: %v", err)
	}
	req.After = 0
	if err = m.DeliverCron(ctx, req); !errors.Is(err, ErrCallerStopped) {
		t.Fatalf("prior event suppressed a cron fire: %v", err)
	}
}

// A failed owner attempt with an uncertain write keeps its result. The event
// must make its own attempt, including a fresh receipt read on each retry.
func TestManagerReceiptIsolatesRetainedOwnerError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ownerErr := errors.New("owner lookup")
	db := &failingStore{err: ownerErr}
	m := newReconcileManager(t, db, NewWriter(WriterConfig{}), &fakeSink{})
	owner := SayRequest{ID: "caller", PromptID: "wake:shared", Text: "owner"}
	event := DeliverRequest{ID: owner.ID, PromptID: owner.PromptID, Text: "event"}
	if err := m.Say(ctx, owner); !errors.Is(err, ownerErr) {
		t.Fatalf("owner attempt: %v", err)
	}
	for _, failure := range []error{errors.New("event lookup"), errors.New("event retry")} {
		db.err = failure
		if err := m.Deliver(ctx, event); !errors.Is(err, failure) {
			t.Fatalf("event attempt: got %v, want %v", err, failure)
		}
	}
	if err := m.Say(ctx, owner); !errors.Is(err, ownerErr) {
		t.Fatalf("lost retained owner result: %v", err)
	}
}
