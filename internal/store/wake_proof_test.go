package store

import "testing"

func TestWakeAnswerProof(t *testing.T) {
	t.Parallel()
	db := openSyncStore(t)
	ctx := t.Context()
	const actor, prompt = cancelTestSession, "step:child"
	applyPromptOps(t, db, EngineAdd{ID: actor}, EngineAdd{ID: "other"},
		EngineTurnEnded{ID: actor, Answered: []string{"w", "lost"}},
		EnginePrompt{ID: actor, PromptID: prompt, WriteID: "w", Sender: PromptSenderEvent},
		EnginePrompt{ID: actor, PromptID: "step:lost", WriteID: "lost", Sender: PromptSenderEvent},
		EnginePromptState{ID: actor, WriteID: "lost", State: PromptDiscarded},
		EnginePrompt{ID: actor, PromptID: prompt, WriteID: "owner", Sender: PromptSenderOwner},
		EngineTurnEnded{ID: actor, Answered: []string{"owner", "another"}},
		EngineTurnEnded{ID: "other", Answered: []string{"w", "lost"}})
	cursor, err := db.GoalCursor(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	check := func(after int64, wantSent, wantStarted bool) {
		t.Helper()
		sent, started, err := db.WakeReceipt(ctx, actor, prompt, after)
		if err != nil || sent != wantSent || started != wantStarted {
			t.Fatalf(
				"after %d: sent %t started %t err %v, want %t %t",
				after,
				sent,
				started,
				err,
				wantSent,
				wantStarted,
			)
		}
	}
	check(0, true, false)
	applyPromptOps(t, db, EngineTurnEnded{ID: actor, Answered: []string{"another", "w"}})
	check(0, true, true)
	check(cursor, false, false)
	// An out-of-order discard must not revive an answered step in either
	// the single receipt check or recovery before digest formation.
	applyPromptOps(t, db, EnginePromptState{ID: actor, WriteID: "w", State: PromptDiscarded})
	check(0, true, true)
	sent, err := db.RestoreStepReceipts(ctx, actor, []string{prompt, "step:lost"}, engineNowAt())
	if err != nil || !sent[prompt] || !markedOf(t, db, prompt) {
		t.Fatalf("answered step was not restored: %v %v", sent, err)
	}
	if sent["step:lost"] || markedOf(t, db, "step:lost") {
		t.Fatal("an earlier or foreign answer covered a lost step")
	}
}
