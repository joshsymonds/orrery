package ledger

import (
	"context"
	"fmt"
)

// Consumption counts usage once per request. A secondary report can supply
// tokens when a whole turn has no attributed primary requests.
type Consumption struct {
	Requests, Tokens int64
	Billed           *int64
	Incomplete       bool
	// ProvisionalTokens are included in Tokens for reservations, but a
	// request awaiting answer grouping could displace them at settlement.
	ProvisionalTokens int64
}

// GoalUsage reads the execution trace without creating a second spend record.
func (l *Ledger) GoalUsage(ctx context.Context, id string, from int64) (Consumption, error) {
	var u Consumption
	if l == nil {
		u.Incomplete = true
		return u, nil
	}
	err := l.db.QueryRowContext(ctx, `
 WITH samples AS (
 SELECT *, CASE WHEN request_id IS NOT NULL THEN 1
 WHEN kind='claude_completion' THEN 2 ELSE 3 END AS priority
 FROM llm_trace WHERE session_id=? AND observed_ms>=? AND superseded_by IS NULL
 AND (request_id IS NOT NULL OR kind IN ('claude_completion','claude_summary'))
 ), ranked AS (
 SELECT *,min(priority) OVER(PARTITION BY turn_id) AS best FROM samples
 )
 SELECT count(*) FILTER(WHERE priority<3),
 coalesce(sum(coalesce(input_tokens,0)+coalesce(cache_read_tokens,0)+coalesce(cache_write_tokens,0)+coalesce(output_tokens,0)),0),
 CASE WHEN count(billed_cost_nano_usd)=count(*) THEN sum(billed_cost_nano_usd) END,
 count(*)=0 OR count(*) FILTER(WHERE usage_state!='complete' OR priority=3)>0
 FROM ranked WHERE best=priority`, id, from).Scan(&u.Requests, &u.Tokens, &u.Billed, &u.Incomplete)
	if err != nil {
		return u, fmt.Errorf("read goal usage: %w", err)
	}
	return u, nil
}
