package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AccountPing is a completed check. It carries no response text or credentials.
type AccountPing struct {
	At     int64
	Access string
}

// Only Start's forwarded subscription can own a ping, never the caller or a resolved default.
func writePing(ctx context.Context, tx *sql.Tx, id int64, finish Finish) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO account_pings(account, request_id, checked_at, access_status)
   SELECT stored_account_id, request_id, ?, ? FROM request_sources
   WHERE request_id=? AND kind='gateway' AND stored_kind='subscription'
   ON CONFLICT(account) DO UPDATE SET
     request_id=excluded.request_id, checked_at=excluded.checked_at, access_status=excluded.access_status
   WHERE (excluded.checked_at, excluded.request_id) > (account_pings.checked_at, account_pings.request_id)`,
		finish.CompletedAt, finish.PingAccess, id)
	if err != nil {
		return fmt.Errorf("record account ping: %w", err)
	}
	return nil
}

// AccountPings also works before the gateway has created or migrated the ledger.
func (r *Reader) AccountPings(ctx context.Context) (result map[string]AccountPing, err error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var ready bool
	const schema = `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='account_pings')`
	if err = db.QueryRowContext(ctx, schema).Scan(&ready); err != nil {
		return nil, fmt.Errorf("read ping schema: %w", err)
	}
	if !ready {
		return map[string]AccountPing{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT account,checked_at,access_status FROM account_pings`)
	if err != nil {
		return nil, fmt.Errorf("read account pings: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	result = make(map[string]AccountPing)
	for rows.Next() {
		var id string
		var ping AccountPing
		if err = rows.Scan(&id, &ping.At, &ping.Access); err != nil {
			return nil, fmt.Errorf("scan account ping: %w", err)
		}
		result[id] = ping
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account pings: %w", err)
	}
	return result, nil
}
