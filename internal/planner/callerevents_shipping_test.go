package planner

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestSteererShippingEvents(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openRunnerStore(t)
	addCallerEngine(t, s, "A", store.KindEngine)
	if err := s.CreateEpic(ctx, store.ChangeRow{
		ID: runnerEpicID, Repository: runnerRepo, Title: "Plan the runner", Steerer: "A",
		Phase: "accepted", Created: claimedAt(), Changed: claimedAt(),
		ReleaseSteps: []store.EpicReleaseStep{{Step: "push main", Target: "the repository", Undo: "revert"}},
	}); err != nil {
		t.Fatal(err)
	}
	owner := store.Maker{By: store.MakerOwner}
	now := claimedAt()
	set := func(maker store.Maker, text string, until time.Time) {
		t.Helper()
		if err := s.SetShippingInstruction(ctx, runnerEpicID, text, until, maker, now); err != nil {
			t.Fatal(err)
		}
	}
	deliver := &fakeCallerDeliver{}
	pass := NewEpicCallerEvents(EpicCallerEventsConfig{
		Store: s, Sender: callerSenderOver(s, deliver.deliver, noWake(t)), Now: func() time.Time { return now },
	})
	want := func(seq int64, body string) enginehost.DeliverRequest {
		id := store.EpicDecisionEvent(runnerEpicID, seq)
		return enginehost.DeliverRequest{ID: "A", PromptID: id, Text: ownerActionBlock(id, ownerActionEpicLine+body)}
	}
	check := func(events ...enginehost.DeliverRequest) {
		t.Helper()
		passEpics(ctx, t, pass)
		passEpics(ctx, t, pass)
		if !reflect.DeepEqual(deliver.delivered, events) {
			t.Errorf("delivered = %+v, want %+v", deliver.delivered, events)
		}
		deliver.delivered = nil
	}

	const superseded = "the owner's shipping update was superseded."
	set(owner, "ship alone", time.Time{})
	until := claimedAt().Add(time.Hour)
	set(owner, "group A & B", until)
	check(want(1, superseded), want(2, "the owner set a shipping instruction until "+
		until.UTC().Format(time.RFC3339)+". It replaces any earlier shipping instruction.\ngroup A &amp; B"))

	set(owner, "expedite", time.Time{})
	set(owner, "", time.Time{})
	check(want(3, superseded), want(4, "the owner cleared the shipping instruction."))

	// A steering conversation's replacement has no recipient of its own.
	set(owner, "ship on Friday", time.Time{})
	set(store.Maker{By: store.MakerConversation, Session: "A"}, "wait until Monday", time.Time{})
	check(want(5, superseded))

	set(owner, "ship today", until)
	deliver.err = enginehost.ErrSessionBusy
	check()
	now = until
	deliver.err = nil
	check(want(7, "the owner's shipping instruction expired at "+until.UTC().Format(time.RFC3339)+"."))

	set(owner, "ship together", time.Time{})
	check(want(8, "the owner set a shipping instruction. It replaces any earlier shipping instruction.\nship together"))

	// The Change can finish between listing a pending event and rendering it.
	set(owner, "ship separately", time.Time{})
	event := ownerActionEventOf(t, s)
	if event.Text != "" {
		t.Fatalf("pending shipping event leaked its stored text: %q", event.Text)
	}
	if _, err := s.CloseEpic(ctx, runnerEpicID, "shipped", "", store.CloserOwner, owner, now); err != nil {
		t.Fatal(err)
	}
	body, err := pass.actionBody(ctx, event)
	if err != nil || body != ownerActionEpicLine+"the owner's shipping instruction no longer applies." {
		t.Fatalf("shipping event after close = %q, %v", body, err)
	}
}
