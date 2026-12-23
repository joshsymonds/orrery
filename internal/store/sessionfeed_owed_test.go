package store

import (
	"context"
	"slices"
	"testing"
)

// sessionFeedOwedEngine adds the engine session id, so a step's caller and an engine prompt name a sessions
// row.
func sessionFeedOwedEngine(t *testing.T, s *Store, id string) {
	t.Helper()
	add := EngineAdd{ID: id, Dir: "/work/engine", State: "idle"}
	if err := s.ApplyEngine(context.Background(), []EngineOp{add}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add engine %s: %v", id, err)
	}
}

// sessionFeedOwedWant fails the test unless the hook was called once since the last take, with seq 0 and sessions.
func sessionFeedOwedWant(t *testing.T, feed *sessionFeedRecorder, sessions ...string) {
	t.Helper()
	calls := feed.take()
	if len(calls) != 1 || calls[0].seq != 0 || !slices.Equal(calls[0].sessions, sessions) {
		t.Errorf("hook calls = %v, want one call with seq 0 and sessions %v", calls, sessions)
	}
}

// sessionFeedOwedQuiet fails the test when the hook was called since the last take.
func sessionFeedOwedQuiet(t *testing.T, feed *sessionFeedRecorder, what string) {
	t.Helper()
	if calls := feed.take(); len(calls) != 0 {
		t.Errorf("hook calls after %s = %v, want none", what, calls)
	}
}

// TestSessionFeedOwedStreamFeedNamesOwedSessions checks that each write of owed state names the session it changed,
// with no event appended, so each call has seq 0 and the one session.
func TestSessionFeedOwedStreamFeedNamesOwedSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	sessionFeedOwedEngine(t, s, "S")
	add := StepAdd{ID: "owed-step", Agent: "implementer", Prompt: "do it", Caller: Caller{Session: "S"}}
	if err := s.ApplyEngine(ctx, []EngineOp{add}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add step owed-step: %v", err)
	}
	feed := &sessionFeedRecorder{}
	s.OnSessionEvents(feed.record)

	if err := s.MarkCallerEvent(ctx, "step:owed-step", "S", engineNowAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}
	sessionFeedOwedWant(t, feed, "S")

	if err := s.PutOffQuestion(ctx, "pane", "box", "T", "question-1", engineNowAt()); err != nil {
		t.Fatalf("PutOffQuestion: %v", err)
	}
	sessionFeedOwedWant(t, feed, "T")
	if err := s.BringBackQuestion(ctx, "pane", "box", "T", "question-1"); err != nil {
		t.Fatalf("BringBackQuestion: %v", err)
	}
	sessionFeedOwedWant(t, feed, "T")

	prompt := EnginePromptState{ID: "S", WriteID: "write-1", State: PromptQueued}
	if err := s.ApplyEngine(ctx, []EngineOp{prompt}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine prompt state: %v", err)
	}
	sessionFeedOwedWant(t, feed, "S")

	end := StepEnd{ID: "owed-step", End: "done", Status: "passed", Reason: "looks good"}
	if err := s.ApplyEngine(ctx, []EngineOp{end}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine end step owed-step: %v", err)
	}
	sessionFeedOwedWant(t, feed, "S")
}

// TestSessionFeedOwedStreamFeedSilentWithoutOwedChange checks that the end of a step with no caller names no session,
// since it changes no session's owed state. A caller event after it shows the hook is live, so the silence is the
// store's and not a hook that never fires.
func TestSessionFeedOwedStreamFeedSilentWithoutOwedChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	add := StepAdd{ID: "bare-step", Agent: "implementer", Prompt: "do it"}
	if err := s.ApplyEngine(ctx, []EngineOp{add}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add step bare-step: %v", err)
	}
	feed := &sessionFeedRecorder{}
	s.OnSessionEvents(feed.record)

	end := StepEnd{ID: "bare-step", End: "done", Status: "passed", Reason: "looks good"}
	if err := s.ApplyEngine(ctx, []EngineOp{end}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine end step bare-step: %v", err)
	}
	sessionFeedOwedQuiet(t, feed, "the end of a step with no caller")

	if err := s.MarkCallerEvent(ctx, "event-1", "S", engineNowAt()); err != nil {
		t.Fatalf("MarkCallerEvent: %v", err)
	}
	sessionFeedOwedWant(t, feed, "S")
}
