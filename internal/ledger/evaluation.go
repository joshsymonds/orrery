package ledger

import (
	"context"
	"errors"
	"fmt"
)

// EvaluationUsage counts finalized accounting rows and their observed tokens.
// Each cost is nil unless the step has a complete total for that measure.
type EvaluationUsage struct {
	TokensMissing                                                          bool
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
		&routed, &list, &usage.TokensMissing,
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
// A partial Codex sample adds no request or delta. Only a later advance on the
// same execution and thread can cover its reported counters. partialSample
// stores the quoted thread ID as the first field of ref.
// A count_tokens operation with no usage can still have explicit zero prices.
// For generation, only metered routes can establish a charge, and Bedrock
// records a rate-card estimate. A metered gateway may have no provider label.
const evaluationQuery = `WITH step AS MATERIALIZED (
	SELECT session_id FROM llm_sessions WHERE step_id = ?1
), candidates AS (
	SELECT request_id FROM llm_events WHERE session_id IN step AND request_id IS NOT NULL
	UNION
	SELECT id FROM requests WHERE claude_session IN (SELECT thread FROM llm_bindings WHERE session_id IN step)
), gaps AS (
	SELECT 1 FROM llm_events p
	WHERE p.session_id IN step AND p.kind = 'codex_partial'
	AND NOT EXISTS (
		SELECT 1 FROM llm_events a JOIN codex_usage c ON c.request_id = a.request_id
		WHERE a.session_id = p.session_id AND a.kind = 'codex_advance' AND a.id > p.id
			AND instr(p.ref, json_quote(c.thread_id) || ':') = 1
			AND c.input_tokens >= coalesce(p.cumulative_input, 0)
			AND c.cached_tokens >= coalesce(p.cumulative_read, 0)
			AND c.output_tokens >= coalesce(p.cumulative_output, 0)
			AND c.reasoning_tokens >= coalesce(p.cumulative_reasoning, 0)
	)
), attributed AS (
	SELECT t.kind,t.usage_state,t.input_tokens, t.output_tokens, t.cache_read_tokens, t.cache_write_tokens,
		r.completed_at IS NOT NULL AND t.outcome != 'open' AS finalized,
		t.outcome != 'incomplete' AND NOT EXISTS (SELECT 1 FROM gaps) AS complete,
		CASE
			WHEN t.kind = 'count_tokens' AND t.usage_state = 'missing' AND t.billed_cost_nano_usd = 0 THEN 0
			WHEN t.usage_state = 'complete' AND t.billing = 'metered' AND t.provider IS NOT 'bedrock'
				THEN t.billed_cost_nano_usd
		END AS routed,
		CASE
			WHEN t.kind = 'count_tokens' AND t.usage_state = 'missing' AND t.list_cost_nano_usd = 0 THEN 0
			WHEN t.usage_state = 'complete' THEN t.list_cost_nano_usd
		END AS list
	FROM llm_trace t JOIN requests r ON r.id = t.request_id
	WHERE t.request_id IN candidates AND t.step_id = ?1
)
SELECT count(*) FILTER (WHERE finalized),
	coalesce(sum(input_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(output_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(cache_read_tokens) FILTER (WHERE finalized), 0),
	coalesce(sum(cache_write_tokens) FILTER (WHERE finalized), 0),
	CASE WHEN count(routed) FILTER (WHERE finalized AND complete) = count(*) THEN sum(routed) END,
	CASE WHEN count(list) FILTER (WHERE finalized AND complete) = count(*) THEN sum(list) END,
 EXISTS(SELECT 1 FROM gaps) OR count(*) FILTER (WHERE kind != 'count_tokens' AND
 (NOT finalized OR usage_state != 'complete' OR NOT complete OR
 (input_tokens IS NULL AND output_tokens IS NULL AND cache_read_tokens IS NULL AND cache_write_tokens IS NULL))) > 0
FROM attributed`
