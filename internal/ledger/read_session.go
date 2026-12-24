package ledger

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// totalsColumns selects, for each group of a Claude session's finalized requests, the Claude session, the seat and the
// stored account the group's rows name, the resolved model and agent type, and the group's totals. A SUM skips a NULL
// cost, and a cost sum with no known cost is 0. Each per-kind list cost is the sum of its column when every finalized
// request of the group has it, and NULL when any lacks it.
const totalsColumns = `claude_session, seat, account, resolved_model, agent_type, COUNT(*),
	SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens),
	COALESCE(SUM(billed_cost_nano_usd), 0), COALESCE(SUM(list_cost_nano_usd), 0),
	CASE WHEN COUNT(list_input_nano_usd) = COUNT(*) THEN SUM(list_input_nano_usd) END,
	CASE WHEN COUNT(list_output_nano_usd) = COUNT(*) THEN SUM(list_output_nano_usd) END,
	CASE WHEN COUNT(list_cache_read_nano_usd) = COUNT(*) THEN SUM(list_cache_read_nano_usd) END,
	CASE WHEN COUNT(list_cache_write_nano_usd) = COUNT(*) THEN SUM(list_cache_write_nano_usd) END`

// totalsGroupBy groups the rows of totalsColumns by the Claude session, seat, stored account, model and agent type that
// a group of requests shares. The account a group ran on is read from its seat and stored account in Go, so the
// groups are kept apart by both here.
const totalsGroupBy = `claude_session, seat, account, resolved_model, agent_type`

// SessionTotalsQuery totals the finalized requests of the Claude session its one ? names, for each seat, stored
// account, resolved model and agent type. It reads only requests, and it finds the session's rows through the
// requests_claude_session index.
const SessionTotalsQuery = `SELECT ` + totalsColumns + `
	FROM requests
	WHERE claude_session = ? AND completed_at IS NOT NULL
	GROUP BY ` + totalsGroupBy

// SessionTotal is the requests and tokens one session made on one account, for one model and agent type. Account is
// the account the requests ran on, by usage.md section 4, and it is empty for the requests that ran on none. The cost
// fields are in nano US dollars. Each ListInput, ListOutput, ListCacheRead and ListCacheWrite cost is the list cost of
// that token kind, and it is nil when any finalized request of the total has no cost for that kind.
type SessionTotal struct {
	Account               string
	Model                 string
	AgentType             string
	Requests              int64
	InputTokens           int64
	OutputTokens          int64
	CacheReadTokens       int64
	CacheWriteTokens      int64
	BilledCostNanoUSD     int64
	ListCostNanoUSD       int64
	ListInputNanoUSD      *int64
	ListOutputNanoUSD     *int64
	ListCacheReadNanoUSD  *int64
	ListCacheWriteNanoUSD *int64
}

// SessionTotals returns the totals of the finalized requests the Claude session made, one for each account, model and
// agent type. The account of each request is named by the reader's accounts, as WithAccounts sets them. An in-flight
// request is not counted. It returns nil, and no error, when the ledger file is absent.
func (r *Reader) SessionTotals(ctx context.Context, claudeSession string) ([]SessionTotal, error) {
	return r.ExecutionTotals(ctx, "", claudeSession)
}

// ExecutionTotals restricts reports with a known execution to that session.
// Gateway and legacy rows retain their thread join.
func (r *Reader) ExecutionTotals(ctx context.Context, id, claudeSession string) ([]SessionTotal, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	totals, err := querySessionTotals(ctx, db, claudeSession, r.accounts, id)
	return totals, errors.Join(err, db.Close())
}

// querySessionTotals runs SessionTotalsQuery on db for claudeSession, names each group's account by accounts, and
// returns the totals of the session in account, model then agent type order.
func querySessionTotals(
	ctx context.Context,
	db *sql.DB,
	claudeSession string,
	accounts AccountMap, id string,
) (totals []SessionTotal, err error) {
	query := SessionTotalsQuery
	args := []any{claudeSession}
	if id != "" {
		var enabled bool
		enabled, err = hasObservations(ctx, db)
		if err != nil {
			return nil, err
		}
		if enabled {
			query = `SELECT ` + totalsColumns + ` FROM requests WHERE claude_session=? AND completed_at IS NOT NULL
 AND NOT EXISTS(SELECT 1 FROM llm_events e WHERE e.request_id=requests.id AND e.session_id<>?) GROUP BY ` + totalsGroupBy
			args = append(args, id)
		}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query session totals: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	byClaude, err := scanTotals(rows, accounts)
	if err != nil {
		return nil, err
	}
	return sortedTotals(byClaude[claudeSession]), nil
}

// totalKey names one total: the account, model and agent type its requests share.
type totalKey struct {
	account, model, agentType string
}

// scanTotals scans each group rows hold, and merges the groups into one total for each Claude session, account, model
// and agent type. A group's account is the one accounts names for its seat and stored account. It returns the error
// that stopped the scan, if any.
func scanTotals(rows *sql.Rows, accounts AccountMap) (map[string]map[totalKey]*SessionTotal, error) {
	byClaude := map[string]map[totalKey]*SessionTotal{}
	for rows.Next() {
		var claudeSession, seat, stored string
		var group SessionTotal
		if err := rows.Scan(
			&claudeSession,
			&seat,
			&stored,
			&group.Model,
			&group.AgentType,
			&group.Requests,
			&group.InputTokens,
			&group.OutputTokens,
			&group.CacheReadTokens,
			&group.CacheWriteTokens,
			&group.BilledCostNanoUSD,
			&group.ListCostNanoUSD,
			&group.ListInputNanoUSD,
			&group.ListOutputNanoUSD,
			&group.ListCacheReadNanoUSD,
			&group.ListCacheWriteNanoUSD,
		); err != nil {
			return nil, fmt.Errorf("scan session total: %w", err)
		}
		group.Account = accounts.Of(seat, stored)
		totals := byClaude[claudeSession]
		if totals == nil {
			totals = map[totalKey]*SessionTotal{}
			byClaude[claudeSession] = totals
		}
		key := totalKey{account: group.Account, model: group.Model, agentType: group.AgentType}
		if total, found := totals[key]; found {
			total.add(group)
		} else {
			totals[key] = &group
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read session totals: %w", err)
	}
	return byClaude, nil
}

// add adds the sums of group to t. A list cost kind stays unknown when either side of its sum is unknown.
func (t *SessionTotal) add(group SessionTotal) {
	t.Requests += group.Requests
	t.InputTokens += group.InputTokens
	t.OutputTokens += group.OutputTokens
	t.CacheReadTokens += group.CacheReadTokens
	t.CacheWriteTokens += group.CacheWriteTokens
	t.BilledCostNanoUSD += group.BilledCostNanoUSD
	t.ListCostNanoUSD += group.ListCostNanoUSD
	t.ListInputNanoUSD = addKnown(t.ListInputNanoUSD, group.ListInputNanoUSD)
	t.ListOutputNanoUSD = addKnown(t.ListOutputNanoUSD, group.ListOutputNanoUSD)
	t.ListCacheReadNanoUSD = addKnown(t.ListCacheReadNanoUSD, group.ListCacheReadNanoUSD)
	t.ListCacheWriteNanoUSD = addKnown(t.ListCacheWriteNanoUSD, group.ListCacheWriteNanoUSD)
}

// addKnown returns the sum of two list costs of one kind, or nil when either of them is unknown.
func addKnown(a, b *int64) *int64 {
	if a == nil || b == nil {
		return nil
	}
	sum := *a + *b
	return &sum
}

// sortedTotals returns the totals in account, model then agent type order.
func sortedTotals(totals map[totalKey]*SessionTotal) []SessionTotal {
	sorted := make([]SessionTotal, 0, len(totals))
	for _, total := range totals {
		sorted = append(sorted, *total)
	}
	slices.SortFunc(sorted, func(a, b SessionTotal) int {
		return cmp.Or(
			cmp.Compare(a.Account, b.Account),
			cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.AgentType, b.AgentType),
		)
	})
	return sorted
}
