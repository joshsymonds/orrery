package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SessionAccountQuery reads the account of the newest request the Claude session its one ? names made, through the
// requests_claude_session index.
const SessionAccountQuery = `SELECT account FROM requests WHERE claude_session = ? ORDER BY started_at DESC, id DESC
	LIMIT 1`

// SessionAccount returns the account the Claude session's newest request was sent with, and whether the session made
// a request. It returns "", false and no error when the ledger file is absent or the session made none.
func (r *Reader) SessionAccount(ctx context.Context, claudeSession string) (string, bool, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return "", false, err
	}
	var account string
	err = db.QueryRowContext(ctx, SessionAccountQuery, claudeSession).Scan(&account)
	found := err == nil
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		err = fmt.Errorf("query session account: %w", err)
	}
	if closeErr := db.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close ledger: %w", closeErr))
	}
	if err != nil {
		return "", false, err
	}
	return account, found, nil
}
