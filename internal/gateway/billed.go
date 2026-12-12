package gateway

import (
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/ratecard"
)

// The billing names a seat may carry that bill nothing to the gateway's ledger. They are the names llmroutes validates
// a seat's billing against; a metered seat bills by the cost its upstream reports, and has no name read here.
const (
	billingSubscription = "subscription"
	billingSelfHosted   = "self_hosted"
)

// BilledCost is what one request costs in nano US dollars, and nil when that cost is unknown. Its rules are read in
// order: an answer that returned no usage costs nothing; an answer whose upstream reported a cost costs that cost; a
// forward seat, which is a subscription forward and sets no billing, costs nothing, and so does a seat billed as a
// subscription or self-hosted; a sigv4 seat, which reports no cost, costs the rate card's price of the Claude model the
// answer names, and that cost is unknown when the card names no such model; anything else, such as a metered seat with
// no reported cost, is unknown.
func BilledCost(seat llmroutes.Seat, forward bool, summary Summary) *int64 {
	if !summary.UsagePresent {
		return new(int64)
	}

	if summary.ProviderCostNanoUSD != nil {
		reported := *summary.ProviderCostNanoUSD

		return &reported
	}

	if forward || seat.Billing == billingSubscription || seat.Billing == billingSelfHosted {
		return new(int64)
	}

	if seat.AuthMode == llmroutes.AuthSigV4 {
		cost, ok := ratecard.Price(summary.ResolvedModel, cardUsage(summary))
		if !ok {
			return nil
		}

		return new(cost.Total())
	}

	return nil
}

// cardUsage is the tokens of one answer by the kinds the rate card prices. Its cache writes are split by their time to
// live, as the card prices them.
func cardUsage(summary Summary) ratecard.Usage {
	usage := ratecard.Usage{
		Input:        summary.InputTokens,
		Output:       summary.OutputTokens,
		CacheRead:    summary.CacheReadTokens,
		CacheWrite5m: summary.CacheWrite5mTokens,
		CacheWrite1h: summary.CacheWrite1hTokens,
	}
	if summary.ResolvedModel == ratecard.Astra {
		// CLIProxyAPI already removed hits and writes from input. It sends no retention override and reports
		// aggregate cache writes, so the equivalent API request pays the default 30-minute write rate.
		usage.CacheWrite30m = summary.CacheWriteTokens - usage.CacheWrite5m - usage.CacheWrite1h
	}
	return usage
}
