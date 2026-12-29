package store

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

// readText returns the one text value query reads.
func readText(t *testing.T, s *Store, query string) string {
	t.Helper()
	var text string
	if err := s.db.QueryRowContext(t.Context(), query).Scan(&text); err != nil {
		t.Fatalf("read %q: %v", query, err)
	}
	return text
}

func TestEngineReconcilePromptPersistsOnlyTheAcceptedCarry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	s := openWriterAt(t, path)
	owedSetup(ctx, t, s,
		owedMessage("a"), owedStateOf("a", PromptQueued),
		owedMessage("b"), owedStateOf("b", PromptQueued),
		owedMessage("c"), owedStateOf("c", PromptQueued),
		EngineLaunch{ID: "e1", Carried: []string{"c", "b", "a", "b"}},
		owedMessage("live"), owedStateOf("live", PromptQueued),
	)
	accepted := EngineReconcilePrompt{ID: "e1", WriteID: "b"}
	if err := s.ApplyEngine(ctx, []EngineOp{accepted, EngineAdd{ID: "e1"}}, engineNowAt()); err == nil {
		t.Fatal("duplicate session should roll back reconciliation")
	}
	if row := engineRowOf(
		t,
		s,
		"e1",
	); row.Carried != `["c","b","a","b"]` ||
		newestStateOf(ctx, t, s, "e1", "p-b") != PromptQueued {
		t.Fatalf("failed batch changed carry or prompt state: %s", row.Carried)
	}
	if err := s.ApplyEngine(
		ctx,
		[]EngineOp{accepted, accepted, EngineReconcilePrompt{ID: "e1", WriteID: "live"}},
		engineNowAt(),
	); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := engineRowOf(t, s, "e1").Carried
	var carried []string
	if err := json.Unmarshal([]byte(got), &carried); err != nil || !slices.Equal(carried, []string{"c", "a"}) {
		t.Errorf("carried = %s, want c then a", got)
	}
	if got := newestStateOf(ctx, t, s, "e1", "p-b"); got != PromptStarted {
		t.Errorf("accepted write state = %q, want started", got)
	}
	if got := owedWriteIDs(ctx, t, s, "e1"); !slices.Equal(got, []string{"a", "c", "live"}) {
		t.Errorf("owed = %v, want a, c and live", got)
	}
	want := []HolderPrompt{
		{WriteID: "a", Text: "message a"},
		{WriteID: "c", Text: "message c"},
		{WriteID: "live", Text: "message live"},
	}
	if got := holderPrompts(ctx, t, s); !slices.Equal(got, want) {
		t.Errorf("holder prompts = %v, want %v", got, want)
	}
	if got := holderPromptsUnanswered(t, s, "e1"); got != len(want) {
		t.Errorf("unanswered = %d, want %d", got, len(want))
	}
	if got := readText(
		t,
		s,
		`SELECT COUNT(*) FROM prompt_states WHERE session_id = 'e1' AND state = 'started'`,
	); got != "1" {
		t.Errorf("started records = %s, want one after duplicate and non-carried writes", got)
	}
}

func TestEngineReconcilePromptPreservesCompletedState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	owedSetup(ctx, t, s,
		owedMessage("done"), owedStateOf("done", PromptQueued),
		EngineLaunch{ID: "e1", Carried: []string{"done"}},
		owedStateOf("done", PromptCompleted),
		EngineReconcilePrompt{ID: "e1", WriteID: "done"},
	)
	if got := newestStateOf(ctx, t, s, "e1", "p-done"); got != PromptCompleted {
		t.Errorf("reconciled state = %q, want completed", got)
	}
	if got := engineRowOf(t, s, "e1").Carried; got != "[]" {
		t.Errorf("last accepted carry left %s, want []", got)
	}
}
