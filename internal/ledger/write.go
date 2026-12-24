package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Claim is one usage limit claim a request reported. A nil Utilization or Reset is a reading that gives none.
type Claim struct {
	Name        string
	Utilization *float64
	Reset       *int64
	Status      string

	Source          Attribution // Standalone readings; request claims can use Start.Source.
	Provider        Provider    // Per claim: one answer can report more than one provider.
	Slot            string      // Independent of Name, the field-1 key.
	DurationSeconds *int64
	Limited         *bool
	StaleAt         *int64 // Explicit freshness boundary, never a read-time estimate.
}

// Start is a request as it starts, before its tokens and cost are known. Directory is the directory the request was
// routed from, PinnedBy the pin that chose its account, ResolvedAccount the account routing resolved to and Reason why;
// each is empty when none applies. ReasoningEffort is the caller's explicit level, empty when unobserved.
type Start struct {
	Attempt                                                                                  *Attempt
	ObservedMS                                                                               int64
	Account, CallerAccount, Seat, Context, RequestedModel, ClaudeSession, AgentID, AgentType string
	Directory, PinnedBy, ResolvedAccount, Reason, ReasoningEffort                            string
	StartedAt                                                                                int64
	Source                                                                                   Attribution
}

// Finish is a request as it completes. A nil BilledCostNanoUSD or ListCostNanoUSD is an unknown cost. The four
// ListXCostNanoUSD fields are the list cost by token kind, which sum to ListCostNanoUSD; a nil one is an unknown kind.
type Finish struct {
	Attempt                   *Attempt
	ReasoningTokens           *int64
	PingAccess                string // Empty except for a check pinned to a stored subscription.
	CompletedAt               int64
	ResolvedModel             string
	InputTokens               int64
	OutputTokens              int64
	CacheReadTokens           int64
	CacheWriteTokens          int64
	BilledCostNanoUSD         *int64
	ListCostNanoUSD           *int64
	ListInputCostNanoUSD      *int64
	ListOutputCostNanoUSD     *int64
	ListCacheReadCostNanoUSD  *int64
	ListCacheWriteCostNanoUSD *int64
	Claims                    []Claim
}

// insertRequestSQL stores a request as it starts. Its completion, tokens and costs keep the column defaults until
// Finish sets them.
const insertRequestSQL = `INSERT INTO requests
	(started_at, account, seat, context, requested_model, claude_session, agent_id, agent_type,
	directory, pinned_by, resolved_account, reason, reasoning_effort)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// finishRequestSQL sets a request's completion, tokens and costs. It matches only a request not yet finalized, so an
// id with no row and an id already finalized both match nothing.
const finishRequestSQL = `UPDATE requests SET
	completed_at = ?, resolved_model = ?, input_tokens = ?, output_tokens = ?, cache_read_tokens = ?,
	cache_write_tokens = ?, billed_cost_nano_usd = ?, list_cost_nano_usd = ?, list_input_nano_usd = ?,
	list_output_nano_usd = ?, list_cache_read_nano_usd = ?, list_cache_write_nano_usd = ?
	WHERE id = ? AND completed_at IS NULL`

// insertClaimSQL stores one usage limit claim a request reported.
const insertClaimSQL = `INSERT INTO request_claims (request_id, claim, utilization, reset_at, status)
	VALUES (?, ?, ?, ?, ?)`

// Start records the start of a request and returns the id the request is known by. The request is stored under
// Start.Account, or under Start.CallerAccount when Account is empty.
func (l *Ledger) Start(ctx context.Context, start Start) (requestID int64, resultErr error) {
	defer l.track(ctx, "start", &resultErr)
	if start.Attempt == nil && start.Source == (Attribution{}) {
		return startRequest(ctx, l.db, start)
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin attributed request: %w", err)
	}
	id, err := startRequest(ctx, tx, start)
	if err != nil {
		return 0, errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit attributed request: %w", err)
	}
	return id, nil
}

// startRequest inserts a request on the gateway's connection or inside a native usage transaction.
func startRequest(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, start Start) (int64, error) {
	account := start.Account
	if account == "" {
		account = start.CallerAccount
	}
	result, err := db.ExecContext(ctx, insertRequestSQL,
		start.StartedAt, account, start.Seat, start.Context, start.RequestedModel, start.ClaudeSession,
		start.AgentID, start.AgentType, start.Directory, start.PinnedBy, start.ResolvedAccount, start.Reason,
		start.ReasoningEffort)
	if err != nil {
		return 0, fmt.Errorf("insert request: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("read inserted request id: %w", err)
	}
	if src := start.Source; src != (Attribution{}) {
		_, err = db.ExecContext(ctx, `INSERT INTO request_sources
			(request_id, kind, host, seat, provider, quota_key, stored_kind, stored_account_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, src.Kind, src.Host, src.Seat, src.Provider, src.QuotaKey,
			src.StoredKind, src.StoredAccountID)
		if err != nil {
			return 0, fmt.Errorf("insert request source: %w", err)
		}
	}
	if a := start.Attempt; a != nil {
		_, err = db.ExecContext(ctx, `INSERT INTO llm_events(request_id,kind,observed_ms,started_ms,provider,billing)
 VALUES(?,'preflight',?,?,nullif(?,''),nullif(?,''))`, id, a.StartedMS, a.StartedMS, a.Provider, a.Billing)
		if err != nil {
			return 0, fmt.Errorf("start observation: %w", err)
		}
	}
	return id, nil
}

// Finish records the completion of the request id, with its tokens, its costs and the claims it reported, and it
// writes the account's usage limit readings from those claims. It runs in one transaction, and it refuses an id with
// no row, or a request already finalized, with an error and no change.
func (l *Ledger) Finish(ctx context.Context, id int64, finish Finish) (resultErr error) {
	defer l.track(ctx, "finish", &resultErr)
	if finish.Attempt != nil {
		defer l.incomplete(ctx, id, &resultErr)
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin finish: %w", err)
	}
	if err = finishIn(ctx, tx, id, finish); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if a := finish.Attempt; a != nil {
		_, err = tx.ExecContext(
			ctx,
			`UPDATE llm_events SET kind=?,dispatch_ms=?,first_ms=?,ended_ms=?,http_status=?,outcome=?,failure=?,usage_state=?,reasoning_tokens=?,missing_input=?,missing_output=?,missing_read=?,missing_write=? WHERE request_id=?`,
			a.Kind,
			a.DispatchMS,
			a.FirstMS,
			a.EndedMS,
			a.Status,
			a.Outcome,
			a.Failure,
			a.Usage,
			a.Reasoning,
			a.MissingInput,
			a.MissingOutput,
			a.MissingRead,
			a.MissingWrite,
			id,
		)
		if err != nil {
			return errors.Join(fmt.Errorf("finish observation: %w", err), tx.Rollback())
		}
	}
	if finish.PingAccess != "" {
		if err = writePing(ctx, tx, id, finish); err != nil {
			return errors.Join(err, tx.Rollback())
		}
	}
	if err = requestUsageIn(ctx, tx, id, finish); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = writeReadingsIn(ctx, tx, id, finish); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit finish: %w", err)
	}
	return nil
}

// finishIn finalizes the request id within tx and stores its claims. It returns an error, for the caller to roll tx
// back, when no open request has the id or a statement fails.
func finishIn(ctx context.Context, tx *sql.Tx, id int64, finish Finish) error {
	result, err := tx.ExecContext(ctx, finishRequestSQL,
		finish.CompletedAt, finish.ResolvedModel, finish.InputTokens, finish.OutputTokens,
		finish.CacheReadTokens, finish.CacheWriteTokens, finish.BilledCostNanoUSD, finish.ListCostNanoUSD,
		finish.ListInputCostNanoUSD, finish.ListOutputCostNanoUSD, finish.ListCacheReadCostNanoUSD,
		finish.ListCacheWriteCostNanoUSD, id)
	if err != nil {
		return fmt.Errorf("update request %d: %w", id, err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read updated request count: %w", err)
	}
	if updated == 0 {
		return fmt.Errorf("request %d: no such request, or it is already finalized", id)
	}
	for _, c := range finish.Claims {
		if _, err = tx.ExecContext(ctx, insertClaimSQL, id, c.Name, c.Utilization, c.Reset, c.Status); err != nil {
			return fmt.Errorf("insert claim %q for request %d: %w", c.Name, id, err)
		}
	}
	return nil
}

func (l *Ledger) incomplete(ctx context.Context, id int64, resultErr *error) {
	if *resultErr == nil {
		return
	}
	_, err := l.db.ExecContext(context.WithoutCancel(ctx), `UPDATE llm_events SET outcome='incomplete',failure='write'
 WHERE request_id=? AND outcome='open' AND EXISTS(SELECT 1 FROM requests WHERE id=? AND completed_at IS NULL)`, id, id)
	*resultErr = errors.Join(*resultErr, err)
}
