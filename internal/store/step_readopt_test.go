package store

import (
	"context"
	"reflect"
	"testing"
)

// addStepSession adds step s1 and the step session its events belong to, the way the engine adds a step.
func addStepSession(t *testing.T, s *Store) {
	t.Helper()
	if err := s.ApplyEngine(context.Background(), []EngineOp{
		stepAddOf("s1"),
		EngineAdd{ID: "s1", Dir: "/ws/s1", State: "idle", Kind: KindStep},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add step s1: %v", err)
	}
}

// newestSeqOf returns the largest seq of an event of kind in session id, or 0 when the session has none.
func newestSeqOf(t *testing.T, s *Store, id, kind string) int64 {
	t.Helper()
	var seq int64
	if err := s.db.QueryRowContext(context.Background(),
		`SELECT COALESCE(MAX(seq), 0) FROM events WHERE session_id = $1 AND kind = $2`, id, kind,
	).Scan(&seq); err != nil {
		t.Fatalf("newest %s seq of session %s: %v", kind, id, err)
	}
	return seq
}

// loopStateOf returns the loop columns of row as the StepLoop that sets them.
func loopStateOf(row StepRow) StepLoop {
	return StepLoop{
		ID: row.ID, Round: row.LoopRound, Failures: row.LoopFailures,
		OwnerNudge: row.LoopOwnerNudge, Held: row.LoopHeld,
	}
}

func TestStepLoopRoundTripsEveryLoopColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)

	set := StepLoop{
		ID: "s1", Round: 4, OwnerNudge: "owner says hi",
		Failures: []StepLoopFailure{{Round: 2, Key: "example-repeat-key-2"}, {Round: 3, Key: "example-repeat-key-3"}},
		Held:     true,
	}
	if err := s.ApplyEngine(ctx, []EngineOp{set}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine loop: %v", err)
	}
	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if want := set; !reflect.DeepEqual(loopStateOf(got), want) {
		t.Fatalf("loop state: got %+v, want %+v", loopStateOf(got), want)
	}

	// StepLoop sets every loop column, so an op with zero values clears the ones it set before.
	if err := s.ApplyEngine(ctx, []EngineOp{StepLoop{ID: "s1"}}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine cleared loop: %v", err)
	}
	got, err = s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step after clear: %v", err)
	}
	if want := (StepLoop{ID: "s1"}); !reflect.DeepEqual(loopStateOf(got), want) {
		t.Fatalf("cleared loop state: got %+v, want %+v", loopStateOf(got), want)
	}
}

func TestStepReturnSetsLoopSeqToItsSessionNewestEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
		EngineAdd{ID: "other", Dir: "/other", State: "idle"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine session events: %v", err)
	}

	if err := s.ApplyEngine(ctx, []EngineOp{StepReturn{ID: "s1", Result: "done"}}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine return: %v", err)
	}
	got, err := s.Step(ctx, "s1")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}

	// The other session's event is newer than s1's turn end, so a store that took the newest event of every
	// session would not match the turn end.
	turnEnd := newestSeqOf(t, s, "s1", EventEngineTurnEnded)
	if other := newestSeqOf(t, s, "other", EventEngineAdded); other <= turnEnd {
		t.Fatalf("other session event seq %d, want newer than the turn end %d", other, turnEnd)
	}
	if got.LoopSeq != turnEnd {
		t.Fatalf("LoopSeq: got %d, want the step session's newest seq %d", got.LoopSeq, turnEnd)
	}
}

func TestStepTurnReportsLastTurnEndAfterLastPrompt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	output := "the turn said this"
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
		EngineConsumed{ID: "s1", Consumed: 3, Output: &output},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	turn, ok, err := s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn: %v", err)
	}
	want := StepTurnEnd{Seq: newestSeqOf(t, s, "s1", EventEngineTurnEnded), Output: output}
	if !ok || !reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn: got %+v ok %v, want %+v ok true", turn, ok, want)
	}
}

func TestStepTurnReportsErrorTurnEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "error_during_execution", IsError: true},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	turn, ok, err := s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn: %v", err)
	}
	if !ok || !turn.IsError {
		t.Fatalf("StepTurn: got %+v ok %v, want an error turn end", turn, ok)
	}
}

func TestStepTurnReturnedOnlyForTurnEndsAtOrBeforeTheLatestReturn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	first := "first output"
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
		EngineConsumed{ID: "s1", Consumed: 2, Output: &first},
		StepReturn{ID: "s1", Result: "returned"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine first turn and return: %v", err)
	}
	turn, ok, err := s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn after return: %v", err)
	}
	if want := (StepTurnEnd{Seq: newestSeqOf(t, s, "s1", EventEngineTurnEnded), Output: first, Returned: true}); !ok ||
		!reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn after return: got %+v ok %v, want %+v ok true", turn, ok, want)
	}

	second := "second output"
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "again"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
		EngineConsumed{ID: "s1", Consumed: 4, Output: &second},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine second turn: %v", err)
	}
	turn, ok, err = s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn after second turn: %v", err)
	}
	if want := (StepTurnEnd{Seq: newestSeqOf(t, s, "s1", EventEngineTurnEnded), Output: second}); !ok ||
		!reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn after second turn: got %+v ok %v, want %+v ok true", turn, ok, want)
	}
}

func TestStepTurnNoneAfterLaterPrompt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
		EnginePrompt{ID: "s1", Text: "one more"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	if turn, ok, err := s.StepTurn(ctx, "s1"); err != nil || ok {
		t.Fatalf("StepTurn after a later prompt: got %+v ok %v err %v, want none", turn, ok, err)
	}
}

func TestStepTurnNoneWithoutTurnEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	if err := s.ApplyEngine(ctx, []EngineOp{EnginePrompt{ID: "s1", Text: "go"}}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	if turn, ok, err := s.StepTurn(ctx, "s1"); err != nil || ok {
		t.Fatalf("StepTurn with no turn end: got %+v ok %v err %v, want none", turn, ok, err)
	}
}

func TestStepTurnReportsBackgroundFlag(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openSyncStore(t)
	addStepSession(t, s)
	output := `{"status":"blocked"}`
	if err := s.ApplyEngine(ctx, []EngineOp{
		EnginePrompt{ID: "s1", Text: "go"},
		EngineTurnEnded{ID: "s1", Subtype: "success"},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}

	// A turn that ended while a task that runs a model is listed has ended: it is found, and flagged awaited, so a
	// re-adopt does not take it for a running turn and does not read its not-done return.
	background, awaited := true, true
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineConsumed{ID: "s1", Consumed: 2, Output: &output, Background: &background, Awaited: &awaited},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine awaited on: %v", err)
	}
	turn, ok, err := s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn while awaited: %v", err)
	}
	seq := newestSeqOf(t, s, "s1", EventEngineTurnEnded)
	want := StepTurnEnd{Seq: seq, Output: output, Awaited: true}
	if !ok || !reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn while awaited: got %+v ok %v, want %+v ok true", turn, ok, want)
	}

	// A shell task alone, a Monitor's watch among them, leaves the session's background flag on and its awaited flag
	// off, so the turn end is not flagged.
	awaited = false
	if err := s.ApplyEngine(ctx, []EngineOp{
		EngineConsumed{ID: "s1", Consumed: 2, Background: &background, Awaited: &awaited},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine awaited off: %v", err)
	}
	turn, ok, err = s.StepTurn(ctx, "s1")
	if err != nil {
		t.Fatalf("StepTurn with a shell task listed: %v", err)
	}
	want = StepTurnEnd{Seq: seq, Output: output}
	if !ok || !reflect.DeepEqual(turn, want) {
		t.Fatalf("StepTurn with a shell task listed: got %+v ok %v, want %+v ok true", turn, ok, want)
	}
}
