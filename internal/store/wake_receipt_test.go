package store

import "testing"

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
