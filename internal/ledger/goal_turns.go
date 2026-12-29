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
// every dispatched write belongs to that same answer. Pass all current
// starts in running, including independent writes. Until their grouping
// is known, defer summaries that could mask a higher-priority completion.
// Keep individual requests and completions already attributable to the Goal.
func (l *Ledger) GoalTurnUsage(
	ctx context.Context,
	id string,
	from int64,
	writes map[string]string,
	running ...string,
) (Consumption, error) {
	if l == nil || len(writes) == 0 {
		return Consumption{Incomplete: true}, nil
	}
	if len(running) <= 1 {
		running = nil
	}
	keys, err := json.Marshal(struct {
		Writes map[string]string `json:"writes"`
		Mixed  []string          `json:"mixed,omitempty"`
	}{writes, running})
	if err != nil {
		return Consumption{}, fmt.Errorf("encode goal writes: %w", err)
	}
	var u Consumption
	err = l.db.QueryRowContext(ctx, goalTurnUsageSQL, string(keys), id, from).
		Scan(&u.Requests, &u.Tokens, &u.Billed, &u.Incomplete, &u.ProvisionalTokens)
	if err != nil {
		return u, fmt.Errorf("read goal turn usage: %w", err)
	}
	return u, nil
}

// Seek explicit writes even outside their dispatch spans (late reports).
// Only the time-based fallback needs a sweep. Bound both inputs by owned
// dispatches so later conversation never extends a paused Goal's timeline.
// Include other spans already open at the first dispatch.
const goalTurnTimelineSQL = `
 WITH owned AS MATERIALIZED (
   SELECT key AS write_id, dense_rank() OVER (ORDER BY value) AS answer FROM json_each(?1,'$.writes')
 ), identified AS MATERIALIZED (
   SELECT e.id,e.kind,e.dispatch_ms,e.ended_ms,o.answer
   FROM owned o CROSS JOIN llm_events e INDEXED BY llm_by_turn
   WHERE e.session_id=?2 AND e.turn_id=o.write_id
     AND (e.kind IN ('turn','claude_completion','claude_summary') OR e.request_id IS NOT NULL)
 ), span AS MATERIALIZED (
   SELECT max(?3,min(dispatch_ms)) AS first_ms,max(coalesce(ended_ms,9223372036854775807)) AS last_ms
   FROM identified WHERE kind='turn' AND dispatch_ms IS NOT NULL
     AND (ended_ms IS NULL OR ended_ms>=max(dispatch_ms,?3))
 ), candidates AS (
   SELECT id,answer FROM identified WHERE kind!='turn'
   UNION ALL
   SELECT e.id,NULL FROM span CROSS JOIN llm_events e INDEXED BY llm_time
   WHERE e.observed_ms BETWEEN span.first_ms AND span.last_ms AND e.turn_id IS NULL
     AND (e.session_id=?2 OR e.session_id IS NULL)
     AND (e.request_id IS NOT NULL OR e.kind IN ('claude_completion','claude_summary'))
 ), turns AS MATERIALIZED (
   SELECT t.id, t.dispatch_ms, t.ended_ms, coalesce(o.answer,0) AS answer
   FROM span CROSS JOIN llm_events t INDEXED BY llm_turn_dispatch LEFT JOIN owned o ON o.write_id=t.turn_id
   WHERE t.session_id=?2 AND t.kind='turn' AND t.dispatch_ms<=span.last_ms
     AND (t.ended_ms IS NULL OR t.ended_ms>=max(t.dispatch_ms,span.first_ms))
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
   SELECT s.observed_ms,0,c.answer,
     CASE WHEN s.request_id IS NOT NULL THEN 1 WHEN s.kind='claude_completion' THEN 2 ELSE 3 END,
     coalesce(s.input_tokens,0)+coalesce(s.cache_read_tokens,0)+coalesce(s.cache_write_tokens,0)+coalesce(s.output_tokens,0),
     s.billed_cost_nano_usd,s.usage_state
   FROM candidates c CROSS JOIN llm_trace s ON s.id=c.id
   WHERE s.session_id=?2 AND s.observed_ms>=?3 AND s.superseded_by IS NULL
 )`

// Sweep inclusive spans in dispatch, sample, end order. Give each
// answer a positive integer (zero denotes unowned). Only the first
// dispatch and last end of an answer change the set of active answers.
// When its size is one, the sum of its keys identifies that answer.
//
// Read the recorded write directly. Asking llm_trace for its inferred
// turn_id would itself search all turns for each unidentified sample.
//
// A primary request on any running write (or within its dispatch span)
// may win over a named completion if the writes share an answer. Only
// that fallback stays provisional. Settled answers and attributed primary
// requests still count immediately toward exhaustion.
const goalTurnUsageSQL = goalTurnTimelineSQL + `, samples AS (
   SELECT delta,coalesce(answer,
     CASE WHEN sum(delta) OVER w=1 THEN sum(answer*delta) OVER w END) AS answer,
     priority,tokens,billed_cost_nano_usd,usage_state
   FROM timeline WINDOW w AS (ORDER BY ms,delta DESC ROWS UNBOUNDED PRECEDING)
 ), mixed AS (
   SELECT value AS write_id FROM json_each(?1,'$.mixed')
 ), pending AS (
   SELECT answer FROM owned WHERE write_id IN mixed
 ), possible_request AS (
   SELECT e.id FROM mixed m CROSS JOIN llm_events e INDEXED BY llm_by_turn
   WHERE e.session_id=?2 AND e.turn_id=m.write_id AND e.request_id IS NOT NULL
   UNION ALL
   SELECT e.id FROM mixed m CROSS JOIN llm_events t INDEXED BY llm_by_turn
   CROSS JOIN llm_events e INDEXED BY llm_time
   WHERE t.session_id=?2 AND t.turn_id=m.write_id AND t.kind='turn'
     AND e.observed_ms BETWEEN max(t.dispatch_ms,?3) AND coalesce(t.ended_ms,9223372036854775807)
     AND e.request_id IS NOT NULL AND e.turn_id IS NULL AND (e.session_id=?2 OR e.session_id IS NULL)
 ), ranked AS (
   SELECT *,min(priority) OVER(PARTITION BY answer) AS best FROM samples
   WHERE delta=0 AND answer>0 AND (priority<3 OR answer NOT IN pending)
 )
 SELECT count(*) FILTER(WHERE priority<3),coalesce(sum(tokens),0),
   CASE WHEN count(billed_cost_nano_usd)=count(*) THEN sum(billed_cost_nano_usd) END,
   count(*)=0 OR count(*) FILTER(WHERE usage_state!='complete' OR priority=3)>0,
   coalesce(sum(tokens) FILTER(WHERE priority=2 AND answer IN pending AND EXISTS (
     SELECT 1 FROM possible_request p CROSS JOIN llm_trace s ON s.id=p.id
     WHERE s.session_id=?2 AND s.observed_ms>=?3 AND s.superseded_by IS NULL
   )),0)
 FROM ranked WHERE best=priority`
