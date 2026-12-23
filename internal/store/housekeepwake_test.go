package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// wakes records the ids a housekeeping hook is called with, in call order.
type wakes struct {
	ids []string
}

func (w *wakes) record(id string) {
	w.ids = append(w.ids, id)
}

// wantWakes fails t unless the calls recorded since the last check are want, in order.
func wantWakes(t *testing.T, seen *wakes, want ...string) {
	t.Helper()
	got := seen.ids
	seen.ids = nil
	if !slices.Equal(got, want) {
		t.Errorf("hook calls = %v, want %v", got, want)
	}
}

// TestHousekeepWakeAccountAdded adds an LLM account, which calls the hook once with its id. An add that fails because
// the id is stored calls nothing, a rename and a removal call nothing, and a nil hook is cleared.
func TestHousekeepWakeAccountAdded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	seen := &wakes{}
	s.OnAccountAdded(seen.record)
	add := func(id string) error {
		_, err := s.AddAccount(ctx, NewAccount{
			ID:       id,
			Name:     "Synthetic " + id,
			Provider: "anthropic",
			Token:    "synthetic-token-" + id,
			Created:  1_700_000_100,
		})
		return err
	}

	if err := add("acct-a"); err != nil {
		t.Fatalf("AddAccount acct-a: %v", err)
	}
	wantWakes(t, seen, "acct-a")

	if err := add("acct-a"); err == nil {
		t.Fatal("AddAccount of a stored id succeeded, want an error")
	}
	wantWakes(t, seen)

	if _, err := s.RenameAccount(ctx, "acct-a", "Renamed"); err != nil {
		t.Fatalf("RenameAccount acct-a: %v", err)
	}
	if err := s.RemoveAccount(ctx, "acct-a"); err != nil {
		t.Fatalf("RemoveAccount acct-a: %v", err)
	}
	wantWakes(t, seen)

	s.OnAccountAdded(nil)
	if err := add("acct-b"); err != nil {
		t.Fatalf("AddAccount acct-b: %v", err)
	}
	wantWakes(t, seen)
}

// Title work waits for the turn's result and can still read the original prompt.
func TestHousekeepWakeTitleAfterTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
		EngineAdd{ID: "s1", Dir: "/b", State: "idle", Kind: KindStep},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add sessions: %v", err)
	}
	seen := &wakes{}
	s.OnTurnEnded(seen.record)
	prompt := func(id, writeID string) {
		t.Helper()
		if err := s.ApplyEngine(ctx, []EngineOp{
			EnginePrompt{ID: id, Text: "prompt " + writeID, WriteID: writeID},
		}, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine prompt of %s: %v", id, err)
		}
	}

	prompt("e1", "w1")
	wantWakes(t, seen)
	prompt("e1", "w2")
	wantWakes(t, seen)
	prompt("s1", "w3")
	wantWakes(t, seen)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineTurnEnded{ID: "e1", Subtype: "success"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
	}, engineNowAt()); err != nil {
		t.Fatal(err)
	}
	wantWakes(t, seen, "e1")
	if title, ok, err := s.UntitledSession(ctx, "e1"); err != nil || !ok || title.FirstPrompt != "prompt w1" {
		t.Fatalf("title inputs after turn = %+v, %t, %v", title, ok, err)
	}
}

// TestHousekeepWakeTurnEnded ends turns of an engine session and of a step session. Each turn end of the engine session
// calls the hook with its id, a batch that ends two engine sessions' turns calls it once per session, and the step
// session's turn end calls nothing.
func TestHousekeepWakeTurnEnded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
		EngineAdd{ID: "e2", Dir: "/b", State: "idle"},
		EngineAdd{ID: "s1", Dir: "/c", State: "idle", Kind: KindStep},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add sessions: %v", err)
	}
	seen := &wakes{}
	s.OnTurnEnded(seen.record)
	turnEnd := func(id string) EngineTurnEnded {
		return EngineTurnEnded{ID: id, Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user"}
	}
	apply := func(ops ...EngineOp) {
		t.Helper()
		if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
			t.Fatalf("ApplyEngine: %v", err)
		}
	}

	apply(turnEnd("e1"))
	wantWakes(t, seen, "e1")
	apply(turnEnd("e1"))
	wantWakes(t, seen, "e1")
	apply(turnEnd("e1"), turnEnd("e2"), turnEnd("e1"))
	wantWakes(t, seen, "e1", "e2")
	apply(turnEnd("s1"))
	wantWakes(t, seen)
}

// TestHousekeepWakeRolledBackWrite runs marked statements in writes that then fail, and no hook is called: a store
// write whose account insert ran and then was refused, and an engine batch whose prompt and turn end ran before
// an op that failed.
func TestHousekeepWakeRolledBackWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineAdd{ID: "e1", Dir: "/a", State: "idle"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add session: %v", err)
	}
	seen := &wakes{}
	s.OnAccountAdded(seen.record)
	s.OnTurnEnded(seen.record)

	refused := errors.New("synthetic refusal")
	if err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertLLMAccount(
			withHousekeepMark(ctx, hookAccountAdded, "acct-a"),
			sqlcgen.InsertLLMAccountParams{
				ID: "acct-a", Name: "Synthetic", Provider: "anthropic", Created: 1_700_000_100, Kind: KindSubscription,
			},
		); err != nil {
			return err
		}
		return refused
	}); !errors.Is(err, refused) {
		t.Fatalf("refused write = %v, want the refusal", err)
	}
	wantWakes(t, seen)

	err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "e1", Text: "first", WriteID: "w1"},
		EngineTurnEnded{ID: "e1", Subtype: "success", TerminalReason: "done", Result: "ok", Origin: "user"},
		EngineSet{ID: "missing"},
	}, engineNowAt())
	if !errors.Is(err, ErrNoEngineSession) {
		t.Fatalf("ApplyEngine with a failing op = %v, want ErrNoEngineSession", err)
	}
	wantWakes(t, seen)
}
