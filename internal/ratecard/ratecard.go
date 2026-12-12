// Package ratecard prices an LLM request at list price, from the rate card embedded in prices.json. A card entry gives
// a model's price for each token kind in nano-USD per million tokens, and the entry names the page its prices came
// from. An entry may also give a long-prompt tier: other prices for each kind that a request pays in full when its
// prompt is over the tier's token count. Prices are integers throughout, so a request's cost is exact to the nano-USD
// and never a float.
package ratecard

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// Astra is the model ID the Codex translator reports for GPT-6.3 Astra.
const Astra = "gpt-6.3-astra"

// embeddedCard is the rate card, a JSON array of entries.
//
//go:embed prices.json
var embeddedCard []byte

// Usage is one request's tokens by kind. Cache writes are separated by lifetime.
type Usage struct {
	Input, Output, CacheRead, CacheWrite5m, CacheWrite30m, CacheWrite1h int64
}

// Cost is one request's list cost by kind, in nano-USD. CacheWrite sums writes priced at each lifetime's rate.
type Cost struct {
	Input, Output, CacheRead, CacheWrite int64
}

// Total returns the request's list cost, the sum of its four kinds.
func (c Cost) Total() int64 {
	return c.Input + c.Output + c.CacheRead + c.CacheWrite
}

// entry is one model's record in prices.json. Each rate is nano-USD per million tokens. LongPrompt is the model's
// long-prompt tier, nil when the model has one price at every prompt length.
type entry struct {
	Model  string `json:"model"`
	Source string `json:"source"`
	entryRates
	LongPrompt *longPromptEntry `json:"longPrompt"`
}

// entryRates is a price for each token kind, as prices.json writes it, in nano-USD per million tokens.
type entryRates struct {
	InputRate         int64 `json:"inputNanoUsdPerMtok"`
	OutputRate        int64 `json:"outputNanoUsdPerMtok"`
	CacheReadRate     int64 `json:"cacheReadNanoUsdPerMtok"`
	CacheWrite5mRate  int64 `json:"cacheWrite5mNanoUsdPerMtok"`
	CacheWrite30mRate int64 `json:"cacheWrite30mNanoUsdPerMtok"`
	CacheWrite1hRate  int64 `json:"cacheWrite1hNanoUsdPerMtok"`
}

// longPromptEntry is a long-prompt tier as prices.json writes it: the prices a request pays for every kind when its
// prompt is over OverTokens tokens.
type longPromptEntry struct {
	OverTokens int64 `json:"overTokens"`
	entryRates
}

// rates is a price for each token kind, in nano-USD per million tokens.
type rates struct {
	input, output, cacheRead, cacheWrite5m, cacheWrite30m, cacheWrite1h int64
}

// rate is one model's prices: base at every prompt length, and long for a prompt over longOver tokens when hasLong.
type rate struct {
	base     rates
	long     rates
	longOver int64
	hasLong  bool
}

// ratesOf returns the prices written as written.
func ratesOf(written entryRates) rates {
	return rates{
		input:         written.InputRate,
		output:        written.OutputRate,
		cacheRead:     written.CacheReadRate,
		cacheWrite5m:  written.CacheWrite5mRate,
		cacheWrite30m: written.CacheWrite30mRate,
		cacheWrite1h:  written.CacheWrite1hRate,
	}
}

// loadCard parses a rate card and returns its rates by model. It fails for a card that does not parse, that names a
// model twice, or whose long-prompt tier starts at no positive token count.
func loadCard(data []byte) (map[string]rate, error) {
	var items []entry
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("parse rate card: %w", err)
	}
	card := make(map[string]rate, len(items))
	for _, item := range items {
		if _, dup := card[item.Model]; dup {
			return nil, fmt.Errorf("rate card names model %q twice", item.Model)
		}
		model := rate{base: ratesOf(item.entryRates)}
		if item.LongPrompt != nil {
			if item.LongPrompt.OverTokens <= 0 {
				return nil, fmt.Errorf("rate card's long-prompt tier for %q starts at %d tokens, want more than 0",
					item.Model, item.LongPrompt.OverTokens)
			}
			model.long = ratesOf(item.LongPrompt.entryRates)
			model.longOver = item.LongPrompt.OverTokens
			model.hasLong = true
		}
		card[item.Model] = model
	}
	return card, nil
}

// Prompt returns the length of usage's prompt: its input tokens, cache reads and cache writes together.
func (u Usage) Prompt() int64 {
	return u.Input + u.CacheRead + u.CacheWrite5m + u.CacheWrite30m + u.CacheWrite1h
}

// Price returns the list cost of usage at model's list price. A request whose prompt is over the token count of the
// model's long-prompt tier pays the tier's price for every kind, its output too. It returns false, and a zero Cost, for
// a model or cache-write lifetime the card does not price. An absent rate is unknown. The embedded card is
// parsed on each call; it is small, and TestGatewayListPriceCardLoads fails the build's tests if it does not load, so a
// broken card never prices a request as unknown without a failing test.
func Price(model string, usage Usage) (Cost, bool) {
	card, err := loadCard(embeddedCard)
	if err != nil {
		return Cost{}, false
	}
	priced, ok := card[model]
	if !ok {
		return Cost{}, false
	}
	prices := priced.base
	if priced.hasLong && usage.Prompt() > priced.longOver {
		prices = priced.long
	}
	// The providers offer different cache lifetimes. Never silently price a write at an absent rate.
	if (usage.CacheWrite5m > 0 && prices.cacheWrite5m == 0) ||
		(usage.CacheWrite30m > 0 && prices.cacheWrite30m == 0) ||
		(usage.CacheWrite1h > 0 && prices.cacheWrite1h == 0) {
		return Cost{}, false
	}
	return Cost{
		Input:     perMTok(usage.Input, prices.input),
		Output:    perMTok(usage.Output, prices.output),
		CacheRead: perMTok(usage.CacheRead, prices.cacheRead),
		CacheWrite: perMTok(usage.CacheWrite5m, prices.cacheWrite5m) +
			perMTok(usage.CacheWrite30m, prices.cacheWrite30m) + perMTok(usage.CacheWrite1h, prices.cacheWrite1h),
	}, true
}

// perMTok returns the cost of tokens at rate nano-USD per million tokens, rounded down to a whole nano-USD. It splits
// tokens into whole millions and a remainder, so the product stays within int64 for any token count a request reports.
func perMTok(tokens, rate int64) int64 {
	return tokens/1_000_000*rate + tokens%1_000_000*rate/1_000_000
}
