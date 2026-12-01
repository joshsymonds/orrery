package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// EpicTotalsQuery totals the finalized requests of the Claude sessions its n ? marks name, for each Claude session,
// seat, stored account, resolved model and agent type. It selects the columns of SessionTotalsQuery, which lead with
// the Claude session, and it reads only requests. It finds the rows through the requests_claude_session index.
func EpicTotalsQuery(n int) string {
	var marks strings.Builder
	for i := range n {
		if i > 0 {
			marks.WriteString(", ")
		}
		marks.WriteString("?")
	}
	return fmt.Sprintf(`SELECT `+totalsColumns+`
	FROM requests
	WHERE claude_session IN (%s) AND completed_at IS NOT NULL
	GROUP BY `+totalsGroupBy, marks.String())
}

// EpicTotals returns the totals of the finalized requests each of claudeSessions made, one for each account, model and
// agent type, as SessionTotals does, keyed by the Claude session. The accounts are the reader's, as WithAccounts sets
// them. A Claude session with no finalized request has no entry. An empty id is skipped, and a duplicate is queried
// once. It returns nil, and no error, when no id is left or when the ledger file is absent, and in those cases it runs
// no query.
func (r *Reader) EpicTotals(ctx context.Context, claudeSessions []string) (map[string][]SessionTotal, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	ids := distinctClaudeSessions(claudeSessions)
	if len(ids) == 0 {
		return nil, errors.Join(db.Close())
	}
	totals, err := queryEpicTotals(ctx, db, ids, r.accounts)
	return totals, errors.Join(err, db.Close())
}

// distinctClaudeSessions returns the non-empty ids of claudeSessions, each once, in the order they first appear.
func distinctClaudeSessions(claudeSessions []string) []string {
	seen := make(map[string]bool, len(claudeSessions))
	ids := make([]string, 0, len(claudeSessions))
	for _, id := range claudeSessions {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids
}

// queryEpicTotals runs EpicTotalsQuery on db for claudeSessions, names each group's account by accounts, and returns
// the totals of each Claude session in account, model then agent type order.
func queryEpicTotals(
	ctx context.Context,
	db *sql.DB,
	claudeSessions []string,
	accounts AccountMap,
) (totals map[string][]SessionTotal, err error) {
	args := make([]any, len(claudeSessions))
	for i, id := range claudeSessions {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, EpicTotalsQuery(len(claudeSessions)), args...)
	if err != nil {
		return nil, fmt.Errorf("query epic totals: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	byClaude, err := scanTotals(rows, accounts)
	if err != nil {
		return nil, err
	}
	totals = make(map[string][]SessionTotal, len(byClaude))
	for claudeSession, group := range byClaude {
		totals[claudeSession] = sortedTotals(group)
	}
	return totals, nil
}
