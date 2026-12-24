package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/ratecard"
)

// RecordCodex records the advance of a native thread's cumulative usage as one completed request.
// Start and finish share the observation time: the app-server reports no request start. A new turn
// or model does not reset the counters. A holder replay or a repeated final reading adds nothing.
func (l *Ledger) RecordCodex(ctx context.Context, start Start, usage session.Usage) (resultErr error) {
	defer l.track(ctx, "codex", &resultErr)
	if incompleteSample(usage) {
		return l.partialSample(ctx, start, usage)
	}
	if !validSample(usage) {
		return errors.New("invalid Codex thread or usage counters")
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin Codex usage: %w", err)
	}
	// Write first to acquire SQLite's writer lock before reading the last sample. A second writer
	// (including a concurrently running gateway) cannot invalidate the transaction's snapshot.
	start.ClaudeSession = usage.ThreadID
	id, err := startRequest(ctx, tx, start)
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	finish, advanced, err := codexAdvance(ctx, tx, usage)
	if err != nil || !advanced {
		return errors.Join(err, tx.Rollback())
	}
	finish.CompletedAt = start.StartedAt
	if err = finishIn(ctx, tx, id, finish); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO codex_usage
		(request_id, thread_id, turn_id, input_tokens, cached_tokens, output_tokens, reasoning_tokens)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, id, usage.ThreadID, usage.TurnID, usage.InputTokens, usage.CachedTokens,
		usage.OutputTokens, usage.ReasoningTokens)
	if err != nil {
		return errors.Join(fmt.Errorf("record Codex usage: %w", err), tx.Rollback())
	}
	if err = recordReport(ctx, tx, id, start, "codex", "codex_advance", finish.ReasoningTokens, nil); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = requestUsageIn(ctx, tx, id, finish); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit Codex usage: %w", err)
	}
	return nil
}

// codexAdvance separates cached input from uncached input. Reasoning is already part of output.
// Price the increment, so a thread crossing a long-prompt threshold does not upcharge short prompts.
func codexAdvance(ctx context.Context, tx *sql.Tx, usage session.Usage) (Finish, bool, error) {
	var prev session.Usage
	err := tx.QueryRowContext(ctx, `SELECT input_tokens, cached_tokens, output_tokens, reasoning_tokens
		FROM codex_usage WHERE thread_id = ? ORDER BY request_id DESC LIMIT 1`, usage.ThreadID).
		Scan(&prev.InputTokens, &prev.CachedTokens, &prev.OutputTokens, &prev.ReasoningTokens)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Finish{}, false, fmt.Errorf("read prior Codex usage: %w", err)
	}
	if usage.InputTokens <= prev.InputTokens && usage.OutputTokens <= prev.OutputTokens {
		return Finish{}, false, nil
	}
	cached := usage.CachedTokens - prev.CachedTokens
	input := usage.InputTokens - prev.InputTokens - cached
	output := usage.OutputTokens - prev.OutputTokens
	reasoning := usage.ReasoningTokens - prev.ReasoningTokens
	if cached < 0 || input < 0 || reasoning < 0 || reasoning > output {
		return Finish{}, false, errors.New("inconsistent cumulative Codex usage")
	}
	finish := Finish{
		ReasoningTokens: &reasoning,
		ResolvedModel:   usage.Model,
		InputTokens:     input,
		CacheReadTokens: cached,
		OutputTokens:    output,
	}
	if cost, ok := ratecard.Price(usage.Model, ratecard.Usage{Input: input, CacheRead: cached, Output: output}); ok {
		finish.ListCostNanoUSD = new(cost.Total())
		finish.ListInputCostNanoUSD = new(cost.Input)
		finish.ListCacheReadCostNanoUSD = new(cost.CacheRead)
		finish.ListOutputCostNanoUSD = new(cost.Output)
		finish.ListCacheWriteCostNanoUSD = new(cost.CacheWrite)
	}
	return finish, true, nil
}

// Incomplete thread totals are evidence only. Never subtract them from the
// cursor or attach a price. Keep cumulative input separate from uncached deltas.
func (l *Ledger) partialSample(ctx context.Context, s Start, u session.Usage) error {
	state := usagePartial
	if u.MissingInput && u.MissingCached && u.MissingOutput && u.MissingReasoning {
		state = usageMissing
	}
	key := fmt.Sprintf(
		"%q:%q:%d:%d:%d:%d:%t:%t:%t:%t",
		u.ThreadID,
		u.TurnID,
		u.InputTokens,
		u.CachedTokens,
		u.OutputTokens,
		u.ReasoningTokens,
		u.MissingInput,
		u.MissingCached,
		u.MissingOutput,
		u.MissingReasoning,
	)
	_, err := l.db.ExecContext(
		ctx,
		`INSERT INTO llm_events(session_id,kind,ref,provider_turn,provider,harness,observed_ms,usage_state,outcome,reported_model,
 cumulative_input,cumulative_read,cumulative_output,cumulative_reasoning)
 VALUES(?,'codex_partial',?,nullif(?,''),'codex','codex',nullif(?,0),?,'reported',?,
 CASE WHEN NOT ? THEN ? END,CASE WHEN NOT ? THEN ? END,CASE WHEN NOT ? THEN ? END,CASE WHEN NOT ? THEN ? END)
 ON CONFLICT DO NOTHING`,
		s.Context,
		key,
		u.TurnID,
		s.ObservedMS,
		state,
		u.Model,
		u.MissingInput,
		u.InputTokens,
		u.MissingCached,
		u.CachedTokens,
		u.MissingOutput,
		u.OutputTokens,
		u.MissingReasoning,
		u.ReasoningTokens,
	)
	if err != nil {
		return fmt.Errorf("save partial Codex sample: %w", err)
	}
	return nil
}

func incompleteSample(u session.Usage) bool {
	return u.ThreadID != "" && (u.MissingInput || u.MissingCached || u.MissingOutput || u.MissingReasoning)
}

func validSample(u session.Usage) bool {
	return u.ThreadID != "" && u.CachedTokens >= 0 && u.CachedTokens <= u.InputTokens && u.ReasoningTokens >= 0 &&
		u.ReasoningTokens <= u.OutputTokens
}
