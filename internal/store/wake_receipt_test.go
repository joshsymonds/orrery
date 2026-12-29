package store

import (
	"slices"
	"testing"
)

func TestWakeReceipt(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := openSyncStore(t)
	const id, key = "session", "wake:check"
	prompt := func(write, sender string) EnginePrompt {
		return EnginePrompt{ID: id, Text: "payload", PromptID: key, WriteID: write, Sender: sender}
	}
	state := func(write, status string) EnginePromptState {
		return EnginePromptState{ID: id, WriteID: write, State: status}
	}
	check := func(after int64, wantSent, wantStarted bool) {
		t.Helper()
		sent, started, err := db.WakeReceipt(ctx, id, key, after)
		if err != nil || sent != wantSent || started != wantStarted {
			t.Fatalf(
				"after %d: sent %t, started %t, err %v, want %t, %t",
				after,
				sent,
				started,
				err,
				wantSent,
				wantStarted,
			)
		}
	}
	applyPromptOps(t, db,
		EngineAdd{ID: id, Dir: "/work", State: "working"},
		prompt("before", PromptSenderEvent), state("before", PromptStarted))
	after, err := db.GoalCursor(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	check(0, true, true)
	applyPromptOps(t, db,
		prompt("owner", PromptSenderOwner), state("owner", PromptCompleted),
		prompt("cron", PromptSenderCron), state("cron", PromptStarted),
		EnginePrompt{ID: id, Text: "other", PromptID: "other", WriteID: "other", Sender: PromptSenderEvent},
		state("other", PromptStarted),
		EngineAdd{ID: "other", Dir: "/work", State: "working"},
		EnginePrompt{ID: "other", Text: "other", PromptID: key, WriteID: "same", Sender: PromptSenderEvent},
		EnginePromptState{ID: "other", WriteID: "same", State: PromptStarted})
	check(after, false, false)
	// Step writes have no queued state. Even a write ID shared with another
	// session must only use states recorded for this session.
	applyPromptOps(t, db, prompt("same", PromptSenderEvent))
	check(after, true, false)
	applyPromptOps(t, db, state("same", PromptDiscarded))
	check(after, false, false)
	applyPromptOps(t, db, prompt("retry", PromptSenderEvent), state("retry", PromptQueued))
	check(after, true, false)
	applyPromptOps(t, db, state("retry", PromptCancelled))
	check(after, false, false)
	applyPromptOps(t, db, prompt("accepted", PromptSenderEvent), state("accepted", PromptCompleted))
	check(after, true, true)
}

func TestRestoreStepReceipts(t *testing.T) {
	t.Parallel()
	db := openSyncStore(t)
	ctx := t.Context()
	const actor = cancelTestSession
	prompt := func(key, write, sender string) EnginePrompt {
		return EnginePrompt{ID: actor, PromptID: key, WriteID: write, Sender: sender, Text: "prior"}
	}
	state := func(write, value string) EnginePromptState {
		return EnginePromptState{ID: actor, WriteID: write, State: value}
	}
	applyPromptOps(t, db, EngineAdd{ID: actor}, EngineAdd{ID: "other"},
		prompt("step:owner", "owner", PromptSenderOwner), state("owner", PromptStarted),
		prompt("step:cron", "cron", PromptSenderCron), state("cron", PromptCompleted),
		prompt("step:lost", "lost", PromptSenderEvent), state("lost", PromptDiscarded),
		prompt("step:retry", "first", PromptSenderEvent), state("first", PromptCancelled),
		prompt("step:retry", "second", PromptSenderEvent), state("second", PromptQueued),
		prompt("step:done", "done", PromptSenderEvent), state("done", PromptCompleted),
		prompt("step:none", "shared", PromptSenderEvent),
		prompt("step:unrequested", "unrequested", PromptSenderEvent),
		EnginePrompt{ID: "other", PromptID: "step:other", WriteID: "shared", Sender: PromptSenderEvent},
		EnginePromptState{ID: "other", WriteID: "shared", State: PromptDiscarded},
		EnginePrompt{ID: "other", PromptID: "step:other", WriteID: "retry", Sender: PromptSenderEvent})
	keys := []string{"step:owner", "step:cron", "step:lost", "step:retry", "step:done", "step:none", "step:other"}
	for range 2 {
		sent, err := db.RestoreStepReceipts(ctx, actor, keys, engineNowAt())
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range append(keys, "step:unrequested") {
			want := key == "step:done" || key == "step:retry" || key == "step:none"
			if marked := markedOf(t, db, key); sent[key] != want || marked != want {
				t.Errorf("%s sent %t marked %t, want %t", key, sent[key], marked, want)
			}
		}
	}
	applyPromptOps(t, db, state("second", PromptDiscarded))
	if markedOf(t, db, "step:retry") {
		t.Fatal("discard of an ordinary retry must still remove its mark")
	}
}

func TestWakeAggregateBulkDiscard(t *testing.T) {
	t.Parallel()
	db := openSyncStore(t)
	const actor = cancelTestSession
	applyPromptOps(t, db, EngineAdd{ID: actor}, EngineAdd{ID: "other"}, EngineLaunch{ID: actor})
	for _, key := range []string{"step:covered", "step:elsewhere", "step:single"} {
		applyPromptOps(t, db, EnginePrompt{ID: actor, PromptID: key, WriteID: key, Sender: PromptSenderEvent},
			EnginePromptState{ID: actor, WriteID: key, State: PromptQueued})
		markEventFor(t, db, key)
	}
	applyPromptOps(t, db,
		CallerReceipts{Session: actor, Events: []string{"step:covered", "command:build"}},
		CallerReceipts{Session: "other", Events: []string{"step:elsewhere"}},
		EnginePromptsDiscard{ID: actor})
	if !markedOf(t, db, "step:covered") || markedOf(t, db, "step:elsewhere") || markedOf(t, db, "step:single") {
		t.Fatal("bulk discard should retain only this caller's covered step")
	}
	if !markedOf(t, db, "command:build") || markedOf(t, db, "aggregate/command:build") {
		t.Fatal("command marks changed")
	}
}

func TestWakeReceiptRefs(t *testing.T) {
	t.Parallel()
	// A partial receipt may share its backing array with results outside the decision.
	events := []string{"step:a", "command:build", "step:b", "step:pending"}
	got := wakeReceiptRefs(events[:3])
	slices.Sort(got)
	want := []string{"aggregate/step:a", "aggregate/step:b", "command:build", "step:a", "step:b"}
	if !slices.Equal(got, want) || events[3] != "step:pending" {
		t.Fatalf("refs %v, original events %v", got, events)
	}
}
