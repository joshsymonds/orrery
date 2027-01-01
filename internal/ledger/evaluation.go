package ledger

import (
	"context"
	"errors"
	"fmt"
)

// EvaluationUsage counts finalized accounting rows and their observed tokens.
// Each cost is nil unless the step has a complete total for that measure.
type EvaluationUsage struct {
	Requests, InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens int64
	RoutedUSD, ListUSD                                                     *float64
}

// Evaluation reads usage for one exact Vada step ID, excluding child steps.
// An absent ledger or a step without attributed requests returns the zero value.
func (r *Reader) Evaluation(ctx context.Context, stepID string) (usage EvaluationUsage, err error) {
	db, ok, err := r.open(ctx)
	if !ok {
		return usage, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if ok, err = hasObservations(ctx, db); err != nil || !ok {
		return usage, err
	}

	var routed, list *int64
	err = db.QueryRowContext(ctx, evaluationQuery, stepID).Scan(
		&usage.Requests, &usage.InputTokens, &usage.OutputTokens, &usage.CacheReadTokens, &usage.CacheWriteTokens,
		&routed, &list,
	)
	if err != nil {
		return EvaluationUsage{}, fmt.Errorf("read evaluation usage: %w", err)
	}
	const nanosPerUSD = 1e9
	if routed != nil {
		usage.RoutedUSD = new(float64(*routed) / nanosPerUSD)
	}
	if list != nil {
		usage.ListUSD = new(float64(*list) / nanosPerUSD)
	}
	return usage, nil
}

// Find candidate requests through the session and thread indexes before
// consulting llm_trace for exact attribution. A thread can have multiple
// bindings, and an explicit execution takes precedence over any binding.
// Keep open requests in the price denominator but out of the counts.
// Only metered routes can establish a charge, and Bedrock records a rate-card
// estimate in the billed column. A metered gateway may have no provider label.
const evaluationQuery = `WITH step AS MATERIALIZED (
	SELECT session_id FROM llm_sessions WHERE step_id = ?1
), candidates AS (
	SELECT request_id FROM llm_events WHERE session_id IN step AND request_id IS NOT NULL
	UNION
	SELECT id FROM requests WHERE claude_session IN (SELECT thread FROM llm_bindings WHERE session_id IN step)
), attributed AS (
	SELECT t.input_tokens, t.output_tokens, t.cache_read_tokens, t.cache_write_tokens,
		r.completed_at IS NOT NULL AND t.outcome != 'open' AS finalized,
		t.usage_state = 'complete' AND t.outcome != 'incomplete' AS complete,
		CASE WHEN t.billing = 'metered' AND t.provider IS NOT 'bedrock' THEN t.billed_cost_nano_usd END AS routed,
		t.list_cost_nano_usd AS list
	FROM llm_trace t JOIN requests r ON r.id = t.request_id
	WHERE t.request_id IN candidates AND t.step_id = ?1
)
SELECT count(*) FILTER (WHERE finalized),
	coalesce(sum(input_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(output_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(cache_read_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(cache_write_tokens) FILTER (WHERE finalized), 0),
	CASE WHEN count(routed) FILTER (WHERE finalized AND complete) = count(*) THEN sum(routed) END,
	CASE WHEN count(list) FILTER (WHERE finalized AND complete) = count(*) THEN sum(list) END
FROM attributed`
