package ledger

import (
	"context"
	"database/sql"
	"fmt"
)

// upsertReadingSQL stores one claim's reading of an account. It replaces the stored reading only when that reading is
// not newer than the answer, and a reading it replaces is no longer dropped, since the answer carries the claim.
const upsertReadingSQL = `INSERT INTO limit_readings
	(account, claim, utilization, reset_at, status, observed_at, request_id, dropped)
	VALUES (?, ?, ?, ?, ?, ?, ?, 0)
	ON CONFLICT (account, claim) DO UPDATE SET
	utilization = excluded.utilization, reset_at = excluded.reset_at, status = excluded.status,
	observed_at = excluded.observed_at, request_id = excluded.request_id, dropped = 0
	WHERE limit_readings.observed_at <= excluded.observed_at`

// recordClaimModelSQL records that a model has carried a claim for an account.
const recordClaimModelSQL = `INSERT OR IGNORE INTO limit_claim_models (account, claim, model) VALUES (?, ?, ?)`

// writeReadingsIn records only claims the answer carries, under the request's stored account. The model history is
// provenance, not a promise that every answer from that model will report the same claims.
func writeReadingsIn(ctx context.Context, tx *sql.Tx, id int64, finish Finish) error {
	if len(finish.Claims) == 0 {
		return nil
	}
	var account string
	if err := tx.QueryRowContext(ctx, `SELECT account FROM requests WHERE id = ?`, id).Scan(&account); err != nil {
		return fmt.Errorf("read account of request %d: %w", id, err)
	}
	for _, claim := range finish.Claims {
		if _, err := tx.ExecContext(ctx, upsertReadingSQL, account, claim.Name, claim.Utilization, claim.Reset,
			claim.Status, finish.CompletedAt, id); err != nil {
			return fmt.Errorf("upsert reading %q for request %d: %w", claim.Name, id, err)
		}
		if _, err := tx.ExecContext(ctx, recordClaimModelSQL, account, claim.Name, finish.ResolvedModel); err != nil {
			return fmt.Errorf("record model of claim %q for request %d: %w", claim.Name, id, err)
		}
	}
	return nil
}
