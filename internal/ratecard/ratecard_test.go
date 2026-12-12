package ratecard

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// cardUsage is a request's tokens with every kind present, the 5-minute and 1-hour cache writes at different counts.
// Input is 1,001,234 tokens, so its cost includes a part that is not a whole million.
func cardUsage() Usage {
	return Usage{Input: 1_001_234, Output: 500_000, CacheRead: 2_000_000, CacheWrite5m: 300_000, CacheWrite1h: 200_000}
}

// openLedgerPair opens a ledger at a new path in a temp dir. It returns the Ledger, which writes, and a second handle
// on the same ledger.db, which reads the stored columns back.
func openLedgerPair(t *testing.T) (*ledger.Ledger, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open ledger.db for reading: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close ledger.db reader: %v", err)
		}
	})
	return l, db
}

// startRequest starts an invented request for model in l and returns its id.
func startRequest(t *testing.T, l *ledger.Ledger, model string) int64 {
	t.Helper()
	id, err := l.Start(t.Context(), ledger.Start{
		Account:        "acct-invented",
		Seat:           "seat-invented",
		Context:        "ctx-invented",
		RequestedModel: model,
		ClaudeSession:  "sess-invented",
		StartedAt:      1_700_000_000,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return id
}

// listColumns is the four per-kind list-cost columns and the list cost of one requests row, as they read back.
type listColumns struct {
	Input, Output, CacheRead, CacheWrite, Total sql.NullInt64
}

// readListColumns reads the list-cost columns of request id from db.
func readListColumns(t *testing.T, db *sql.DB, id int64) listColumns {
	t.Helper()
	var got listColumns
	err := db.QueryRowContext(t.Context(), `SELECT list_input_nano_usd, list_output_nano_usd,
		list_cache_read_nano_usd, list_cache_write_nano_usd, list_cost_nano_usd FROM requests WHERE id = ?`, id).
		Scan(&got.Input, &got.Output, &got.CacheRead, &got.CacheWrite, &got.Total)
	if err != nil {
		t.Fatalf("read list-cost columns of request %d: %v", id, err)
	}
	return got
}

// TestGatewayListPriceCardModel prices a card model's five token kinds into its four list costs. Each rate is the
// published one for claude-opus-5-5: $4 input, $20 output, $0.20 cache read, $5 5-minute and $8 1-hour cache write.
// The expected costs are worked by hand from those rates.
func TestGatewayListPriceCardModel(t *testing.T) {
	cost, ok := Price("claude-opus-5-5", cardUsage())
	if !ok {
		t.Fatal("Price(claude-opus-5-5): unknown, but the card names it")
	}
	// Input: 1,001,234 at $4/MTok is $4.004936. Output: 500,000 at $20/MTok is $10.
	// Cache read: 2,000,000 at $0.20/MTok is $0.40. Cache write: 300,000 at $5/MTok is $1.50 and 200,000 at $8/MTok is
	// $1.60, so $3.10.
	want := Cost{Input: 4_004_936_000, Output: 10_000_000_000, CacheRead: 400_000_000, CacheWrite: 3_100_000_000}
	if cost != want {
		t.Errorf("Price(claude-opus-5-5) = %+v, want %+v", cost, want)
	}
	if got := cost.Total(); got != 17_504_936_000 {
		t.Errorf("Total() = %d, want 17504936000", got)
	}
}

// TestGatewayListPriceStoredKinds finishes a card model's request in a temp ledger with its four kinds and reads the
// four columns back. The four stored kinds sum to the stored list_cost_nano_usd.
func TestGatewayListPriceStoredKinds(t *testing.T) {
	cost, ok := Price("claude-opus-5-5", cardUsage())
	if !ok {
		t.Fatal("Price(claude-opus-5-5): unknown, but the card names it")
	}
	total := cost.Total()
	l, db := openLedgerPair(t)
	id := startRequest(t, l, "claude-opus-5-5")
	usage := cardUsage()
	err := l.Finish(t.Context(), id, ledger.Finish{
		CompletedAt:               1_700_000_060,
		ResolvedModel:             "claude-opus-5-5",
		InputTokens:               usage.Input,
		OutputTokens:              usage.Output,
		CacheReadTokens:           usage.CacheRead,
		CacheWriteTokens:          usage.CacheWrite5m + usage.CacheWrite1h,
		ListCostNanoUSD:           &total,
		ListInputCostNanoUSD:      &cost.Input,
		ListOutputCostNanoUSD:     &cost.Output,
		ListCacheReadCostNanoUSD:  &cost.CacheRead,
		ListCacheWriteCostNanoUSD: &cost.CacheWrite,
	})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	got := readListColumns(t, db, id)
	wants := []struct {
		name string
		got  sql.NullInt64
		want int64
	}{
		{"list_input_nano_usd", got.Input, 4_004_936_000},
		{"list_output_nano_usd", got.Output, 10_000_000_000},
		{"list_cache_read_nano_usd", got.CacheRead, 400_000_000},
		{"list_cache_write_nano_usd", got.CacheWrite, 3_100_000_000},
		{"list_cost_nano_usd", got.Total, 17_504_936_000},
	}
	for _, w := range wants {
		if !w.got.Valid || w.got.Int64 != w.want {
			t.Errorf("%s = %+v, want %d", w.name, w.got, w.want)
		}
	}
	sum := got.Input.Int64 + got.Output.Int64 + got.CacheRead.Int64 + got.CacheWrite.Int64
	if sum != got.Total.Int64 {
		t.Errorf("the four kinds sum to %d, list_cost_nano_usd is %d; want equal", sum, got.Total.Int64)
	}
}

// TestGatewayListPriceUnknownModel prices a model the card does not name and finishes its request in a temp ledger.
// Both leave the request's list cost unknown.
func TestGatewayListPriceUnknownModel(t *testing.T) {
	const model = "claude-invented-9-9"
	cost, ok := Price(model, cardUsage())
	if ok {
		t.Errorf("Price(%s) reports a price, but the card does not name it", model)
	}
	if cost != (Cost{}) {
		t.Errorf("Price(%s) = %+v, want a zero Cost", model, cost)
	}
	l, db := openLedgerPair(t)
	id := startRequest(t, l, model)
	usage := cardUsage()
	err := l.Finish(t.Context(), id, ledger.Finish{
		CompletedAt:      1_700_000_060,
		ResolvedModel:    model,
		InputTokens:      usage.Input,
		OutputTokens:     usage.Output,
		CacheReadTokens:  usage.CacheRead,
		CacheWriteTokens: usage.CacheWrite5m + usage.CacheWrite1h,
	})
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	got := readListColumns(t, db, id)
	for _, c := range []struct {
		name string
		got  sql.NullInt64
	}{
		{"list_input_nano_usd", got.Input},
		{"list_output_nano_usd", got.Output},
		{"list_cache_read_nano_usd", got.CacheRead},
		{"list_cache_write_nano_usd", got.CacheWrite},
		{"list_cost_nano_usd", got.Total},
	} {
		if c.got.Valid {
			t.Errorf("%s = %d, want NULL for a model the card does not name", c.name, c.got.Int64)
		}
	}
}

// The translated input count excludes hits and writes. Both count towards Astra's whole-request tier.
func TestGatewayListPriceAstra(t *testing.T) {
	for _, tc := range []struct {
		input int64
		want  Cost
	}{
		{1_000, Cost{Input: 8_000_000, Output: 40_000_000, CacheRead: 108_000_000, CacheWrite: 10_000_000}},
		{1_001, Cost{Input: 16_016_000, Output: 60_000_000, CacheRead: 216_000_000, CacheWrite: 20_000_000}},
	} {
		usage := Usage{Input: tc.input, Output: 1_000, CacheRead: 270_000, CacheWrite30m: 1_000}
		got, ok := Price("gpt-6.3-astra", usage)
		if !ok || got != tc.want {
			t.Errorf("Astra at %d prompt tokens = %+v, known %t; want %+v", usage.Prompt(), got, ok, tc.want)
		}
	}
}

func TestGatewayListPriceUnknownCacheLifetime(t *testing.T) {
	if _, ok := Price("gpt-6.3-astra", Usage{Input: 42, CacheWrite1h: 50}); ok {
		t.Error("a write with no rate at its reported lifetime must leave the request unpriced")
	}
}

// TestGatewayListPriceCardLoads checks the embedded card loads and names each card model once. It also checks that
// loadCard refuses a card that does not parse and a card that names a model twice, with invented models.
func TestGatewayListPriceCardLoads(t *testing.T) {
	rates, err := loadCard(embeddedCard)
	if err != nil {
		t.Fatalf("loadCard(prices.json): %v", err)
	}
	for _, model := range []string{
		"claude-opus-5-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-fable-5-2", "claude-haiku-5-5",
		"gpt-6.3-astra",
	} {
		if _, ok := rates[model]; !ok {
			t.Errorf("prices.json does not name %s", model)
		}
	}
	if _, err := loadCard([]byte(`[{"model":"claude-invented-1-1"},`)); err == nil {
		t.Error("loadCard of malformed JSON: want an error, got nil")
	}
	twice := []byte(`[{"model":"claude-invented-1-1"},{"model":"claude-invented-1-1"}]`)
	if _, err := loadCard(twice); err == nil {
		t.Error("loadCard of a card naming one model twice: want an error, got nil")
	}
	unbounded := []byte(`[{"model":"claude-invented-1-1","longPrompt":{"overTokens":0}}]`)
	if _, err := loadCard(unbounded); err == nil {
		t.Error("loadCard of a long-prompt tier over 0 tokens: want an error, got nil")
	}
}

// haikuUsage is a Claude Haiku 5.5 request whose prompt is input more than 90,000 tokens: 80,000 cache reads, and
// 5,000 cache writes at each time to live. With input 10,000 its prompt is exactly 100,000 tokens.
func haikuUsage(input int64) Usage {
	return Usage{Input: input, Output: 2_000, CacheRead: 80_000, CacheWrite5m: 5_000, CacheWrite1h: 5_000}
}

// TestGatewayListPriceLongPromptTier prices Claude Haiku 5.5 on each side of its 100,000-token prompt threshold. The
// rates are the published ones: up to 100,000 prompt tokens, $0.10 input, $0.50 output, $0.01 cache read, $0.125
// 5-minute and $0.20 1-hour cache write; over it, $0.50, $2.50, $0.05, $0.625 and $1. The prompt counts cache reads and
// writes, and a request over the threshold pays the long prices for every kind, its output too. The expected costs are
// worked by hand from those rates.
func TestGatewayListPriceLongPromptTier(t *testing.T) {
	for _, c := range []struct {
		name   string
		usage  Usage
		prompt int64
		want   Cost
	}{
		{
			// Input 10,000 at $0.10 is $0.001, output 2,000 at $0.50 is $0.001, cache read 80,000 at $0.01 is
			// $0.0008, and cache writes 5,000 at $0.125 and 5,000 at $0.20 are $0.001625.
			name: "a prompt of exactly 100,000 tokens", usage: haikuUsage(10_000), prompt: 100_000,
			want: Cost{Input: 1_000_000, Output: 1_000_000, CacheRead: 800_000, CacheWrite: 1_625_000},
		},
		{
			// Input 10,001 at $0.50 is $0.0050005, output 2,000 at $2.50 is $0.005, cache read 80,000 at $0.05 is
			// $0.004, and cache writes 5,000 at $0.625 and 5,000 at $1 are $0.008125.
			name: "a prompt of 100,001 tokens", usage: haikuUsage(10_001), prompt: 100_001,
			want: Cost{Input: 5_000_500, Output: 5_000_000, CacheRead: 4_000_000, CacheWrite: 8_125_000},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.usage.Prompt(); got != c.prompt {
				t.Errorf("Prompt() = %d, want %d", got, c.prompt)
			}
			cost, ok := Price("claude-haiku-5-5", c.usage)
			if !ok {
				t.Fatal("Price(claude-haiku-5-5): unknown, but the card names it")
			}
			if cost != c.want {
				t.Errorf("Price(claude-haiku-5-5) = %+v, want %+v", cost, c.want)
			}
		})
	}
}
