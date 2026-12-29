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
	reads int
}

func (s *interruptedReceiptStore) EnginePromptSent(ctx context.Context, id, prompt string) (bool, error) {
	s.reads++
	if s.reads == 2 {
		return false, errors.New("temporary receipt read failure")
	}
	return s.Store.EnginePromptSent(ctx, id, prompt)
}

func TestManagerReceiptRetriesBusyAfterMove(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, path := openStore(t)
	writer := NewWriter(WriterConfig{Applier: db})
	startRun(t, writer)
	m := newReconcileManager(t, &interruptedReceiptStore{Store: db}, writer, &fakeSink{})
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
	for range 2 {
		if err = m.Deliver(ctx, req); err != nil {
			t.Fatalf("after move: %v", err)
		}
	}
	if got := promptIDsOf(t, historyOf(t, path, id)); !slices.Equal(got, []string{"", req.PromptID}) {
		t.Fatalf("prompt IDs after move: %q", got)
	}
}
