package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ModelSessionTotalsQuery totals the finalized requests that started in [?, ?) for each resolved model and Claude
// session, in model then Claude session order. Its window is on started_at, so it reads through requests_started_at. A
// cost SUM skips a NULL cost and reads 0 when no cost is known, and each NULL cost is counted: the list cost's as an
// unpriced request, the billed cost's as an unbilled one.
const ModelSessionTotalsQuery = `SELECT resolved_model, claude_session, COUNT(*),
	SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens),
	COALESCE(SUM(billed_cost_nano_usd), 0), COALESCE(SUM(list_cost_nano_usd), 0),
	COALESCE(SUM(list_input_nano_usd), 0), COALESCE(SUM(list_output_nano_usd), 0),
	COALESCE(SUM(list_cache_read_nano_usd), 0), COALESCE(SUM(list_cache_write_nano_usd), 0),
	COALESCE(SUM(CASE WHEN list_cost_nano_usd IS NULL THEN 1 ELSE 0 END), 0),
	COALESCE(SUM(CASE WHEN billed_cost_nano_usd IS NULL THEN 1 ELSE 0 END), 0)
	FROM requests
	WHERE completed_at IS NOT NULL AND started_at >= ? AND started_at < ?
	GROUP BY resolved_model, claude_session
	ORDER BY resolved_model, claude_session`

// ModelTotal is what a set of requests did: their number, their tokens by kind, and their costs in nano US dollars.
// The billed and list costs sum the requests whose cost is known, and UnbilledRequests and UnpricedRequests count the
// requests whose billed or list cost is unknown, so a cost is complete only when its count is 0. The four list costs by
// kind sum the same requests as ListCostNanoUSD.
type ModelTotal struct {
	Requests              int64
	InputTokens           int64
	OutputTokens          int64
	CacheReadTokens       int64
	CacheWriteTokens      int64
	BilledCostNanoUSD     int64
	ListCostNanoUSD       int64
	ListInputNanoUSD      int64
	ListOutputNanoUSD     int64
	ListCacheReadNanoUSD  int64
	ListCacheWriteNanoUSD int64
	UnpricedRequests      int64
	UnbilledRequests      int64
}

// Add adds other's requests, tokens, costs and counts to t.
func (t *ModelTotal) Add(other ModelTotal) {
	t.Requests += other.Requests
	t.InputTokens += other.InputTokens
	t.OutputTokens += other.OutputTokens
	t.CacheReadTokens += other.CacheReadTokens
	t.CacheWriteTokens += other.CacheWriteTokens
	t.BilledCostNanoUSD += other.BilledCostNanoUSD
	t.ListCostNanoUSD += other.ListCostNanoUSD
	t.ListInputNanoUSD += other.ListInputNanoUSD
	t.ListOutputNanoUSD += other.ListOutputNanoUSD
	t.ListCacheReadNanoUSD += other.ListCacheReadNanoUSD
	t.ListCacheWriteNanoUSD += other.ListCacheWriteNanoUSD
	t.UnpricedRequests += other.UnpricedRequests
	t.UnbilledRequests += other.UnbilledRequests
}

// ModelSessionTotal is what one Claude session's requests to one model did over a span. Model is the resolved model,
// empty for the requests no answer named a model for, and ClaudeSession is empty for the requests that carry none.
type ModelSessionTotal struct {
	Model         string
	ClaudeSession string
	ModelTotal
}

// ModelSessionTotals returns the totals of the finalized requests that started in the half-open span [from, to), in
// unix seconds, one for each resolved model and Claude session they carry. An in-flight request is not counted. It
// returns nil, and no error, when the ledger file is absent.
func (r *Reader) ModelSessionTotals(ctx context.Context, from, to int64) ([]ModelSessionTotal, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	totals, err := queryModelSessionTotals(ctx, db, from, to)
	return totals, errors.Join(err, db.Close())
}

// queryModelSessionTotals runs ModelSessionTotalsQuery on db over [from, to) and scans each total it returns.
func queryModelSessionTotals(
	ctx context.Context,
	db *sql.DB,
	from, to int64,
) (totals []ModelSessionTotal, err error) {
	rows, err := db.QueryContext(ctx, ModelSessionTotalsQuery, from, to)
	if err != nil {
		return nil, fmt.Errorf("query model totals: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	totals = []ModelSessionTotal{}
	for rows.Next() {
		var total ModelSessionTotal
		if err = rows.Scan(
			&total.Model,
			&total.ClaudeSession,
			&total.Requests,
			&total.InputTokens,
			&total.OutputTokens,
			&total.CacheReadTokens,
			&total.CacheWriteTokens,
			&total.BilledCostNanoUSD,
			&total.ListCostNanoUSD,
			&total.ListInputNanoUSD,
			&total.ListOutputNanoUSD,
			&total.ListCacheReadNanoUSD,
			&total.ListCacheWriteNanoUSD,
			&total.UnpricedRequests,
			&total.UnbilledRequests,
		); err != nil {
			return nil, fmt.Errorf("scan model total: %w", err)
		}
		totals = append(totals, total)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read model totals: %w", err)
	}
	return totals, nil
}
