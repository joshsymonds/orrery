package ledger

import (
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ratecard"
)

func TestCodexUsageSurvivesReopenAndReplay(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	start := inventedStart()
	start.ReasoningEffort = "high"
	first := session.Usage{
		ThreadID: "thread-a", TurnID: "turn-a", Model: ratecard.Astra,
		InputTokens: 272001, CachedTokens: 270000, OutputTokens: 23, ReasoningTokens: 21,
	}
	if err = l.RecordCodex(ctx, start, first); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	l, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	second := first
	second.InputTokens += 500
	second.CachedTokens += 400
	second.OutputTokens += 7
	second.ReasoningTokens += 6
	third := second
	third.TurnID, third.Model = "turn-b", "example-other-model"
	third.InputTokens += 15
	third.OutputTokens++
	start.StartedAt++
	for _, usage := range []session.Usage{first, second, first, second, third, first, third} {
		if err = l.RecordCodex(ctx, start, usage); err != nil {
			t.Fatal(err)
		}
	}
	if got := countRows(t, l.db, `SELECT COUNT(*) FROM requests`); got != 3 {
		t.Fatalf("got %d requests, want 3 advances across replay, resume and model change", got)
	}
	var turn, effort string
	var reasoning int64
	err = l.db.QueryRowContext(ctx, `SELECT turn_id, reasoning_tokens, reasoning_effort
		FROM codex_usage JOIN requests ON requests.id = codex_usage.request_id WHERE requests.id = 2`).
		Scan(&turn, &reasoning, &effort)
	if err != nil || turn != second.TurnID || reasoning != second.ReasoningTokens || effort != start.ReasoningEffort {
		t.Fatalf("native reading: turn %q, reasoning %d, effort %q, %v", turn, reasoning, effort, err)
	}
	if got := readRequest(t, l.db, 2); got.InputTokens != 100 || got.CacheReadTokens != 400 ||
		got.OutputTokens != 7 || got.CacheWriteTokens != 0 || got.ResolvedModel != ratecard.Astra ||
		got.ClaudeSession != first.ThreadID || got.AgentID != start.AgentID || got.AgentType != start.AgentType ||
		got.RequestedModel != start.RequestedModel || got.StartedAt != nullInt(start.StartedAt) ||
		got.CompletedAt != got.StartedAt || got.ListCostNanoUSD != nullInt(100*8000+400*400+7*40000) {
		t.Fatalf("second advance = %+v", got)
	}
	totals, err := NewReader(path).ModelSessionTotals(ctx, start.StartedAt-1, start.StartedAt+1)
	if err != nil || len(totals) != 2 {
		t.Fatalf("model totals = %+v, %v", totals, err)
	}
	other, astra := totals[0], totals[1]
	if other.Model != third.Model || other.UnpricedRequests != 1 || other.InputTokens != 15 || other.OutputTokens != 1 {
		t.Errorf("unknown model = %+v", other)
	}
	if astra.Requests != 2 || astra.ClaudeSession != first.ThreadID || astra.InputTokens != 2101 ||
		astra.OutputTokens != 30 || astra.CacheReadTokens != 270400 || astra.UnpricedRequests != 0 ||
		astra.ListInputNanoUSD != 2001*16000+100*8000 || astra.ListCacheReadNanoUSD != 270000*800+400*400 ||
		astra.ListOutputNanoUSD != 23*60000+7*40000 || astra.ListCacheWriteNanoUSD != 0 {
		t.Fatalf("priced totals = %+v", astra)
	}
}

func TestCodexUsageRejectsInvalidWithoutLosingNextAdvance(t *testing.T) {
	l, db := openWriteLedger(t)
	ctx := t.Context()
	start := inventedStart()
	for _, invalid := range []session.Usage{
		{InputTokens: 1},
		{ThreadID: "thread-a", InputTokens: 10, CachedTokens: 11},
		{ThreadID: "thread-a", InputTokens: -1},
		{ThreadID: "thread-a", OutputTokens: 2, ReasoningTokens: 5},
	} {
		if err := l.RecordCodex(ctx, start, invalid); err == nil {
			t.Errorf("accepted invalid reading %+v", invalid)
		}
	}
	for _, thread := range []string{"thread-a", "thread-b"} {
		usage := session.Usage{ThreadID: thread, Model: ratecard.Astra}
		if err := l.RecordCodex(ctx, start, usage); err != nil {
			t.Fatal(err)
		}
		usage.InputTokens = 10
		if err := l.RecordCodex(ctx, start, usage); err != nil {
			t.Fatal(err)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM requests WHERE input_tokens = 10`); got != 2 {
		t.Fatalf("got %d independent charges, want 2", got)
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM requests`); got != 2 {
		t.Fatalf("got %d requests, want no charges for zero or bad readings", got)
	}
}
