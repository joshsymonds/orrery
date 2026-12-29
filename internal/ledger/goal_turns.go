package ledger

import (
	"context"
	"encoding/json"
	"fmt"
)

// GoalTurnUsage restricts GoalUsage to identified work. Each write maps to
// the same key as the other writes answered by that turn. Use that key for
// source priority too, since a summary can name a different write from the
// primary request. A time overlap alone cannot identify a mixed turn unless
// every dispatched write belongs to that same answer.
func (l *Ledger) GoalTurnUsage(
	ctx context.Context,
	id string,
	from int64,
	writes map[string]string,
) (Consumption, error) {
	if l == nil || len(writes) == 0 {
		return Consumption{Incomplete: true}, nil
	}
	keys, err := json.Marshal(writes)
	if err != nil {
		return Consumption{}, fmt.Errorf("encode goal writes: %w", err)
	}
	var u Consumption
	err = l.db.QueryRowContext(ctx, `
 WITH owned AS MATERIALIZED (SELECT key AS write_id, value AS answer FROM json_each(?)),
 samples AS (
 SELECT CASE WHEN s.turn_id IS NOT NULL THEN (SELECT answer FROM owned WHERE write_id=s.turn_id)
 ELSE (
   SELECT min(o.answer) FROM llm_events t LEFT JOIN owned o ON o.write_id=t.turn_id
   WHERE t.session_id=s.session_id AND t.kind='turn' AND t.dispatch_ms<=s.observed_ms
     AND (t.ended_ms IS NULL OR t.ended_ms>=s.observed_ms)
   HAVING count(*)=count(o.answer) AND min(o.answer)=max(o.answer)
 ) END AS answer,
 CASE WHEN request_id IS NOT NULL THEN 1 WHEN kind='claude_completion' THEN 2 ELSE 3 END AS priority,
 coalesce(input_tokens,0)+coalesce(cache_read_tokens,0)+coalesce(cache_write_tokens,0)+coalesce(output_tokens,0) AS tokens,
 billed_cost_nano_usd,usage_state
 FROM llm_trace s WHERE session_id=? AND observed_ms>=? AND superseded_by IS NULL
 AND (request_id IS NOT NULL OR kind IN ('claude_completion','claude_summary'))
 ), ranked AS (
 SELECT *,min(priority) OVER(PARTITION BY answer) AS best FROM samples WHERE answer IS NOT NULL
 )
 SELECT count(*) FILTER(WHERE priority<3),coalesce(sum(tokens),0),
 CASE WHEN count(billed_cost_nano_usd)=count(*) THEN sum(billed_cost_nano_usd) END,
 count(*)=0 OR count(*) FILTER(WHERE usage_state!='complete' OR priority=3)>0
 FROM ranked WHERE best=priority`, string(keys), id, from).Scan(&u.Requests, &u.Tokens, &u.Billed, &u.Incomplete)
	if err != nil {
		return u, fmt.Errorf("read goal turn usage: %w", err)
	}
	return u, nil
}
