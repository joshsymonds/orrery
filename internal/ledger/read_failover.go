package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// FailoverRowsQuery selects the requests that resolved to one account and failed over, newest first. A request that
// failed over has a reason that starts with "failover ". It reads only requests, through no index on resolved_account.
const FailoverRowsQuery = `SELECT account, reason
	FROM requests
	WHERE resolved_account = ? AND reason LIKE 'failover %'
	ORDER BY started_at DESC, id DESC`

// FailoverRow is one request that resolved to an account and failed over: the account it ran on, and the reason it
// records.
type FailoverRow struct {
	Account string
	Reason  string
}

// FailoverRows returns the requests that resolved to account and failed over, newest first. It returns nil, and no
// error, when the ledger file is absent.
func (r *Reader) FailoverRows(ctx context.Context, account string) ([]FailoverRow, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	rows, err := queryFailoverRows(ctx, db, account)
	return rows, errors.Join(err, db.Close())
}

// queryFailoverRows runs FailoverRowsQuery on db for account and scans each row it returns.
func queryFailoverRows(ctx context.Context, db *sql.DB, account string) (rows []FailoverRow, err error) {
	result, err := db.QueryContext(ctx, FailoverRowsQuery, account)
	if err != nil {
		return nil, fmt.Errorf("query failover rows: %w", err)
	}
	defer func() { err = errors.Join(err, result.Close()) }()
	rows = []FailoverRow{}
	for result.Next() {
		var row FailoverRow
		if err = result.Scan(&row.Account, &row.Reason); err != nil {
			return nil, fmt.Errorf("scan failover row: %w", err)
		}
		rows = append(rows, row)
	}
	if err = result.Err(); err != nil {
		return nil, fmt.Errorf("read failover rows: %w", err)
	}
	return rows, nil
}
