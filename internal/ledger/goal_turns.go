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
	// Sweep inclusive spans in dispatch, sample, end order. Give each
	// answer a positive integer (zero denotes unowned). Only the first
	// dispatch and last end of an answer change the set of active answers.
	// When its size is one, the sum of its keys identifies that answer.
	//
	// Read the recorded write directly. Asking llm_trace for its inferred
	// turn_id would itself search all turns for each unidentified sample.
	var u Consumption
	err = l.db.QueryRowContext(ctx, `
 WITH owned AS MATERIALIZED (
   SELECT key AS write_id, dense_rank() OVER (ORDER BY value) AS answer FROM json_each(?1)
 ), turns AS MATERIALIZED (
   SELECT t.id, t.dispatch_ms, t.ended_ms, coalesce(o.answer,0) AS answer
   FROM llm_events t LEFT JOIN owned o ON o.write_id=t.turn_id
   WHERE t.session_id=?2 AND t.kind='turn' AND t.dispatch_ms IS NOT NULL
     AND (t.ended_ms IS NULL OR t.ended_ms>=max(t.dispatch_ms,?3))
 ), boundaries AS (
   SELECT id, dispatch_ms AS ms, 1 AS delta, answer FROM turns
   UNION ALL
   SELECT id, ended_ms, -1, answer FROM turns WHERE ended_ms IS NOT NULL
 ), depths AS (
   SELECT *,sum(delta) OVER (
     PARTITION BY answer ORDER BY ms,delta DESC,id ROWS UNBOUNDED PRECEDING
   ) AS depth FROM boundaries
 ), timeline AS (
   SELECT ms,delta,answer,NULL AS priority,NULL AS tokens,NULL AS billed_cost_nano_usd,NULL AS usage_state
   FROM depths WHERE (delta=1 AND depth=1) OR (delta=-1 AND depth=0)
   UNION ALL
   SELECT s.observed_ms,0,CASE WHEN e.turn_id IS NOT NULL THEN coalesce(o.answer,0) END,
     CASE WHEN s.request_id IS NOT NULL THEN 1 WHEN s.kind='claude_completion' THEN 2 ELSE 3 END,
     coalesce(s.input_tokens,0)+coalesce(s.cache_read_tokens,0)+coalesce(s.cache_write_tokens,0)+coalesce(s.output_tokens,0),
     s.billed_cost_nano_usd,s.usage_state
   FROM llm_trace s JOIN llm_events e ON e.id=s.id LEFT JOIN owned o ON o.write_id=e.turn_id
   WHERE s.session_id=?2 AND s.observed_ms>=?3 AND s.superseded_by IS NULL
     AND (s.request_id IS NOT NULL OR s.kind IN ('claude_completion','claude_summary'))
 ), samples AS (
   SELECT delta,coalesce(answer,
     CASE WHEN sum(delta) OVER w=1 THEN sum(answer*delta) OVER w END) AS answer,
     priority,tokens,billed_cost_nano_usd,usage_state
   FROM timeline WINDOW w AS (ORDER BY ms,delta DESC ROWS UNBOUNDED PRECEDING)
 ), ranked AS (
   SELECT *,min(priority) OVER(PARTITION BY answer) AS best FROM samples WHERE delta=0 AND answer>0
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
