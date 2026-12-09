package store

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

// owedMessage is an owner message sent to engine session e1 under write id write.
func owedMessage(write string) EnginePrompt {
	return EnginePrompt{
		ID: "e1", Text: "message " + write, PromptID: "p-" + write, Sender: PromptSenderOwner, WriteID: write,
	}
}

// owedStateOf records state as the newest state of the prompt under write id write in engine session e1.
func owedStateOf(write, state string) EnginePromptState {
	return EnginePromptState{ID: "e1", WriteID: write, State: state}
}

// owedSetup adds engine session e1 to s and launches it, then applies ops, so each prompt they send sits above the
// session's prompts_from.
func owedSetup(ctx context.Context, t *testing.T, s *Store, ops ...EngineOp) {
	t.Helper()
	all := append([]EngineOp{EngineAdd{ID: "e1", Dir: "/a", State: "idle"}, EngineLaunch{ID: "e1"}}, ops...)
	if err := s.ApplyEngine(ctx, all, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
}

// owedWriteIDs returns the write ids of the owed messages of session id, oldest first.
func owedWriteIDs(ctx context.Context, t *testing.T, s *Store, id string) []string {
	t.Helper()
	owed, err := s.OwedPrompts(ctx, id)
	if err != nil {
		t.Fatalf("OwedPrompts %s: %v", id, err)
	}
	ids := make([]string, 0, len(owed))
	for _, prompt := range owed {
		ids = append(ids, prompt.WriteID)
	}
	return ids
}

// holderPrompts returns the holder prompts of engine session e1, as HolderPrompts lists them.
func holderPrompts(ctx context.Context, t *testing.T, s *Store) []HolderPrompt {
	t.Helper()
	prompts, err := s.HolderPrompts(ctx, "e1")
	if err != nil {
		t.Fatalf("HolderPrompts e1: %v", err)
	}
	return prompts
}

// newestStateOf returns the newest state of the prompt with prompt id promptID in session id, "" when it has none.
func newestStateOf(ctx context.Context, t *testing.T, s *Store, id, promptID string) string {
	t.Helper()
	states, err := s.PromptStates(ctx, id)
	if err != nil {
		t.Fatalf("PromptStates %s: %v", id, err)
	}
	for _, state := range states {
		if state.PromptID == promptID {
			return state.State
		}
	}
	return ""
}

// TestOwedFromStateQueuedMessageStaysOwedAcrossLaunches checks that a message queued before a launch is still owed after
// it: prompts_from plays no part in what a session is owed.
func TestOwedFromStateQueuedMessageStaysOwedAcrossLaunches(t *testing.T) {
	t.Parallel()
	t.Run("a message queued before two EngineLaunch writes is still owed", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
			owedMessage("w1"),
			owedStateOf("w1", PromptQueued),
			EngineLaunch{ID: "e1"},
			EngineLaunch{ID: "e1"},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := owedWriteIDs(ctx, t, s, "e1"); !slices.Equal(got, []string{"w1"}) {
			t.Fatalf("OwedPrompts after two launches = %v, want [w1]", got)
		}
	})
}

// TestOwedFromStateStartedAnsweredCanceledAndDiscardedAreNotOwed gives each outcome that ends a message's claim on the
// session its own case. Each case also queues a message beside it, which stays owed, so the case cannot pass by listing
// nothing.
func TestOwedFromStateStartedAnsweredCanceledAndDiscardedAreNotOwed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ops  []EngineOp
	}{
		{"a message whose newest state is started is not owed", []EngineOp{
			owedMessage("w2"), owedStateOf("w2", PromptQueued), owedStateOf("w2", PromptStarted),
		}},
		{"a message a turn end answers is not owed", []EngineOp{
			owedMessage("w2"), owedStateOf("w2", PromptQueued),
			EngineTurnEnded{ID: "e1", Subtype: "success", Answered: []string{"w2"}},
		}},
		{"a message whose newest state is canceled is not owed", []EngineOp{
			owedMessage("w2"), owedStateOf("w2", PromptQueued), owedStateOf("w2", PromptCancelled),
		}},
		{"a message whose newest state is discarded is not owed", []EngineOp{
			owedMessage("w2"), owedStateOf("w2", PromptQueued), owedStateOf("w2", PromptDiscarded),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openSyncStore(t)
			ops := append([]EngineOp{
				EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
				owedMessage("w1"),
				owedStateOf("w1", PromptQueued),
			}, tc.ops...)
			if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
				t.Fatalf("ApplyEngine: %v", err)
			}
			if got := owedWriteIDs(ctx, t, s, "e1"); !slices.Equal(got, []string{"w1"}) {
				t.Fatalf("OwedPrompts = %v, want [w1] (the queued message beside the case)", got)
			}
		})
	}
}

// TestOwedFromStateStepQueuedOwnerPromptIsNotOwed checks that a step's queued owner prompt is owed nothing, while an
// engine session's queued owner prompt is owed.
func TestOwedFromStateStepQueuedOwnerPromptIsNotOwed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "st", Dir: "/a", State: "idle", Kind: KindStep},
		EngineAdd{ID: "e1", Dir: "/b", State: "idle"},
		EnginePrompt{ID: "st", Text: "step message", PromptID: "p-s1", Sender: PromptSenderOwner, WriteID: "s1"},
		EnginePromptState{ID: "st", WriteID: "s1", State: PromptQueued},
		EngineLaunch{ID: "st"},
		EnginePrompt{ID: "e1", Text: "engine message", PromptID: "p-w1", Sender: PromptSenderOwner, WriteID: "w1"},
		EnginePromptState{ID: "e1", WriteID: "w1", State: PromptQueued},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	t.Run("a step's queued owner prompt is not owed", func(t *testing.T) {
		t.Parallel()
		if got := owedWriteIDs(context.Background(), t, s, "st"); len(got) != 0 {
			t.Fatalf("OwedPrompts of the step = %v, want none", got)
		}
	})
	t.Run("an engine session's queued owner prompt is owed", func(t *testing.T) {
		t.Parallel()
		if got := owedWriteIDs(context.Background(), t, s, "e1"); !slices.Equal(got, []string{"w1"}) {
			t.Fatalf("OwedPrompts of the engine session = %v, want [w1]", got)
		}
	})
}

// TestOwedFromStateCarriedPromptIsListedAndCountedUntilAnswered checks the prompts a launch carries: HolderPrompts lists
// them and HolderPromptsUnanswered counts them until a turn end answers them, and a later launch that carries nothing
// stops listing them.
func TestOwedFromStateCarriedPromptIsListedAndCountedUntilAnswered(t *testing.T) {
	t.Parallel()
	t.Run(
		"a launch's carried prompt is listed by HolderPrompts and counted unanswered until a turn end answers it",
		func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openSyncStore(t)
			if err := s.ApplyEngine(ctx, []EngineOp{
				EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
				owedMessage("w1"),
				owedStateOf("w1", PromptQueued),
				EngineLaunch{ID: "e1", Carried: []string{"w1"}},
			}, engineNowAt()); err != nil {
				t.Fatalf("ApplyEngine: %v", err)
			}
			want := []HolderPrompt{{WriteID: "w1", Text: "message w1"}}
			if got := holderPrompts(ctx, t, s); !reflect.DeepEqual(got, want) {
				t.Fatalf("HolderPrompts after the launch = %+v, want %+v", got, want)
			}
			if got := holderPromptsUnanswered(t, s, "e1"); got != 1 {
				t.Fatalf("HolderPromptsUnanswered before a turn end = %d, want 1", got)
			}
			if err := s.ApplyEngine(ctx, []EngineOp{
				EngineTurnEnded{ID: "e1", Subtype: "success", Answered: []string{"w1"}},
			}, engineNowAt()); err != nil {
				t.Fatalf("ApplyEngine turn end: %v", err)
			}
			if got := holderPromptsUnanswered(t, s, "e1"); got != 0 {
				t.Fatalf("HolderPromptsUnanswered after a turn end answers it = %d, want 0", got)
			}
		},
	)

	t.Run("a prompt sent after the launch is listed beside the carried one, in seq order", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
			owedMessage("w1"),
			owedStateOf("w1", PromptQueued),
			EngineLaunch{ID: "e1", Carried: []string{"w1"}},
			owedMessage("w2"),
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		want := []HolderPrompt{{WriteID: "w1", Text: "message w1"}, {WriteID: "w2", Text: "message w2"}}
		if got := holderPrompts(ctx, t, s); !reflect.DeepEqual(got, want) {
			t.Fatalf("HolderPrompts = %+v, want %+v", got, want)
		}
		if got := holderPromptsUnanswered(t, s, "e1"); got != 2 {
			t.Fatalf("HolderPromptsUnanswered = %d, want 2", got)
		}
	})

	t.Run("carried prompts are listed once each, in seq order", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
			owedMessage("w1"),
			owedMessage("w2"),
			EngineLaunch{ID: "e1", Carried: []string{"w2", "w1", "w2"}},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		want := []HolderPrompt{{WriteID: "w1", Text: "message w1"}, {WriteID: "w2", Text: "message w2"}}
		if got := holderPrompts(ctx, t, s); !reflect.DeepEqual(got, want) {
			t.Fatalf("HolderPrompts = %+v, want %+v", got, want)
		}
		if got := holderPromptsUnanswered(t, s, "e1"); got != 2 {
			t.Fatalf("HolderPromptsUnanswered = %d, want 2", got)
		}
	})

	t.Run("a later launch that carries nothing stops listing the prompt an earlier launch carried", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
			owedMessage("w1"),
			owedStateOf("w1", PromptQueued),
			EngineLaunch{ID: "e1", Carried: []string{"w1"}},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine first launch: %v", err)
		}
		if got := holderPrompts(ctx, t, s); len(got) != 1 {
			t.Fatalf("HolderPrompts after the first launch = %+v, want the carried prompt", got)
		}
		if err := s.ApplyEngine(ctx, []EngineOp{EngineLaunch{ID: "e1"}}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine second launch: %v", err)
		}
		if got := holderPrompts(ctx, t, s); len(got) != 0 {
			t.Fatalf("HolderPrompts after a launch that carries nothing = %+v, want none", got)
		}
		if got := holderPromptsUnanswered(t, s, "e1"); got != 0 {
			t.Fatalf("HolderPromptsUnanswered after a launch that carries nothing = %d, want 0", got)
		}
	})
}

// TestOwedFromStateEngineUnstartedDiscardLeavesOwnerAndDiscardsEvent runs EngineUnstartedDiscard over an engine session
// with an owner message and an event prompt, each queued, and a started owner message. The owner message stays queued,
// the event prompt is discarded and its caller event mark removed, and the started message keeps its state. A step's
// unstarted owner prompt is discarded.
func TestOwedFromStateEngineUnstartedDiscardLeavesOwnerAndDiscardsEvent(t *testing.T) {
	t.Parallel()
	discardOf := func(t *testing.T) *Store {
		t.Helper()
		ctx := context.Background()
		s := openSyncStore(t)
		owedSetup(ctx, t, s,
			owedMessage("w1"), owedStateOf("w1", PromptQueued),
			EnginePrompt{ID: "e1", Text: "event", PromptID: "step:s1", Sender: PromptSenderEvent, WriteID: "w2"},
			EnginePromptState{ID: "e1", WriteID: "w2", State: PromptQueued},
			owedMessage("w3"), owedStateOf("w3", PromptQueued), owedStateOf("w3", PromptStarted),
		)
		if err := s.MarkCallerEvent(ctx, "step:s1", "e1", engineNowAt()); err != nil {
			t.Fatalf("MarkCallerEvent: %v", err)
		}
		if err := s.ApplyEngine(ctx, []EngineOp{EngineUnstartedDiscard{ID: "e1"}}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine EngineUnstartedDiscard: %v", err)
		}
		return s
	}

	t.Run("EngineUnstartedDiscard leaves an owner prompt queued", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := discardOf(t)
		if got := newestStateOf(ctx, t, s, "e1", "p-w1"); got != PromptQueued {
			t.Fatalf("newest state of the owner prompt = %q, want %q", got, PromptQueued)
		}
		if got := owedWriteIDs(ctx, t, s, "e1"); !slices.Equal(got, []string{"w1"}) {
			t.Fatalf("OwedPrompts = %v, want [w1]", got)
		}
	})

	t.Run("EngineUnstartedDiscard discards an event prompt and removes its mark", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		owedSetup(ctx, t, s,
			EnginePrompt{ID: "e1", Text: "event", PromptID: "step:s1", Sender: PromptSenderEvent, WriteID: "w2"},
			EnginePromptState{ID: "e1", WriteID: "w2", State: PromptQueued},
		)
		if err := s.MarkCallerEvent(ctx, "step:s1", "e1", engineNowAt()); err != nil {
			t.Fatalf("MarkCallerEvent: %v", err)
		}
		if marked, err := s.CallerEventMarked(ctx, "step:s1", "e1"); err != nil || !marked {
			t.Fatalf("CallerEventMarked before the discard = %v, %v, want true", marked, err)
		}
		if err := s.ApplyEngine(ctx, []EngineOp{EngineUnstartedDiscard{ID: "e1"}}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := newestStateOf(ctx, t, s, "e1", "step:s1"); got != PromptDiscarded {
			t.Fatalf("newest state of the event prompt = %q, want %q", got, PromptDiscarded)
		}
		if marked, err := s.CallerEventMarked(ctx, "step:s1", "e1"); err != nil || marked {
			t.Fatalf("CallerEventMarked after the discard = %v, %v, want false", marked, err)
		}
	})

	t.Run("EngineUnstartedDiscard leaves a started prompt in its started state", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := discardOf(t)
		if got := newestStateOf(ctx, t, s, "e1", "p-w3"); got != PromptStarted {
			t.Fatalf("newest state of the started prompt = %q, want %q", got, PromptStarted)
		}
	})

	t.Run("EngineUnstartedDiscard discards a step's unstarted owner prompt", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "st", Dir: "/a", State: "idle", Kind: KindStep},
			EngineLaunch{ID: "st"},
			EnginePrompt{ID: "st", Text: "step message", PromptID: "p-s1", Sender: PromptSenderOwner, WriteID: "s1"},
			EnginePromptState{ID: "st", WriteID: "s1", State: PromptQueued},
			EngineUnstartedDiscard{ID: "st"},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := newestStateOf(ctx, t, s, "st", "p-s1"); got != PromptDiscarded {
			t.Fatalf("newest state of the step's owner prompt = %q, want %q", got, PromptDiscarded)
		}
	})
}

// TestOwedFromStateEngineOwedDiscardDiscardsOwedMessages runs EngineOwedDiscard over an engine session with one owed
// message and one started message. The owed message becomes discarded and is no longer owed, and the started message
// keeps its state.
func TestOwedFromStateEngineOwedDiscardDiscardsOwedMessages(t *testing.T) {
	t.Parallel()
	owedDiscardOf := func(t *testing.T) *Store {
		t.Helper()
		ctx := context.Background()
		s := openSyncStore(t)
		owedSetup(ctx, t, s,
			owedMessage("w1"), owedStateOf("w1", PromptQueued),
			owedMessage("w2"), owedStateOf("w2", PromptQueued), owedStateOf("w2", PromptStarted),
		)
		if err := s.ApplyEngine(ctx, []EngineOp{EngineOwedDiscard{ID: "e1"}}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine EngineOwedDiscard: %v", err)
		}
		return s
	}

	t.Run("EngineOwedDiscard makes an owed prompt discarded", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := owedDiscardOf(t)
		if got := newestStateOf(ctx, t, s, "e1", "p-w1"); got != PromptDiscarded {
			t.Fatalf("newest state of the owed prompt = %q, want %q", got, PromptDiscarded)
		}
		if got := owedWriteIDs(ctx, t, s, "e1"); len(got) != 0 {
			t.Fatalf("OwedPrompts after the discard = %v, want none", got)
		}
	})

	t.Run("EngineOwedDiscard leaves a started prompt in its started state", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := owedDiscardOf(t)
		if got := newestStateOf(ctx, t, s, "e1", "p-w2"); got != PromptStarted {
			t.Fatalf("newest state of the started prompt = %q, want %q", got, PromptStarted)
		}
	})
}

// TestOwedFromStateEngineReportedDiscardLeavesOwnerAndDiscardsEvent runs EngineReportedDiscard, Claude's own report that
// it discarded a prompt: over an owner prompt of an engine session it records nothing, so the prompt stays queued and
// owed; over an event prompt it discards the prompt and removes its caller event mark; over a step's owner prompt it
// discards the prompt.
func TestOwedFromStateEngineReportedDiscardLeavesOwnerAndDiscardsEvent(t *testing.T) {
	t.Parallel()
	reportedSetup := func(t *testing.T) *Store {
		t.Helper()
		ctx := context.Background()
		s := openSyncStore(t)
		owedSetup(ctx, t, s,
			owedMessage("w1"), owedStateOf("w1", PromptQueued),
			EnginePrompt{ID: "e1", Text: "event", PromptID: "step:s1", Sender: PromptSenderEvent, WriteID: "w2"},
			EnginePromptState{ID: "e1", WriteID: "w2", State: PromptQueued},
		)
		if err := s.MarkCallerEvent(ctx, "step:s1", "e1", engineNowAt()); err != nil {
			t.Fatalf("MarkCallerEvent: %v", err)
		}
		return s
	}

	t.Run("EngineReportedDiscard leaves an owner prompt queued", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := reportedSetup(t)
		report := []EngineOp{EngineReportedDiscard{ID: "e1", WriteID: "w1"}}
		if err := s.ApplyEngine(ctx, report, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := newestStateOf(ctx, t, s, "e1", "p-w1"); got != PromptQueued {
			t.Fatalf("newest state of the owner prompt = %q, want %q", got, PromptQueued)
		}
		if got := owedWriteIDs(ctx, t, s, "e1"); !slices.Equal(got, []string{"w1"}) {
			t.Fatalf("OwedPrompts = %v, want [w1]", got)
		}
	})

	t.Run("EngineReportedDiscard discards an event prompt and removes its mark", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := reportedSetup(t)
		if marked, err := s.CallerEventMarked(ctx, "step:s1", "e1"); err != nil || !marked {
			t.Fatalf("CallerEventMarked before the report = %v, %v, want true", marked, err)
		}
		report := []EngineOp{EngineReportedDiscard{ID: "e1", WriteID: "w2"}}
		if err := s.ApplyEngine(ctx, report, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := newestStateOf(ctx, t, s, "e1", "step:s1"); got != PromptDiscarded {
			t.Fatalf("newest state of the event prompt = %q, want %q", got, PromptDiscarded)
		}
		if marked, err := s.CallerEventMarked(ctx, "step:s1", "e1"); err != nil || marked {
			t.Fatalf("CallerEventMarked after the report = %v, %v, want false", marked, err)
		}
	})

	t.Run("EngineReportedDiscard discards a step's owner prompt", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		s := openSyncStore(t)
		if err := s.ApplyEngine(ctx, []EngineOp{
			EngineAdd{ID: "st", Dir: "/a", State: "idle", Kind: KindStep},
			EnginePrompt{ID: "st", Text: "step message", PromptID: "p-s1", Sender: PromptSenderOwner, WriteID: "s1"},
			EnginePromptState{ID: "st", WriteID: "s1", State: PromptQueued},
			EngineReportedDiscard{ID: "st", WriteID: "s1"},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
		if got := newestStateOf(ctx, t, s, "st", "p-s1"); got != PromptDiscarded {
			t.Fatalf("newest state of the step's owner prompt = %q, want %q", got, PromptDiscarded)
		}
	})
}
