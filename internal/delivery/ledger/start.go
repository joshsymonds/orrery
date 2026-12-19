package ledger

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/joshsymonds/orrery/internal/delivery"
)

// Start reserves one attempt after admission, fenced to the requesting
// revision. Even a replay with the same identity must reconcile that command.
// Never hold the write transaction while a command runs.
func (l *Ledger) Start(ctx context.Context, c delivery.Claim, revision int64, attempt delivery.Attempt) error {
	if !complete(attempt.ID, attempt.Producer) || revision < 1 {
		return delivery.ErrInvalid
	}
	return l.write(ctx, "start attempt "+attempt.ID, func(tx *sql.Tx) error {
		current, err := read(ctx, tx, c.Delivery, c.ID, 0)
		if err != nil {
			return err
		}
		if current.Revision != revision || current.Withdrawn || !current.Claim.Equal(c) {
			return delivery.ErrStale
		}
		if current.Started != nil {
			return fmt.Errorf("attempt %q: %w", current.Started.ID, delivery.ErrStarted)
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO delivery.attempts
			(delivery, candidate, recipe, inputs, sample, attempt, producer)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
			c.Delivery, c.Candidate, c.Recipe, c.Inputs, c.Sample, attempt.ID, attempt.Producer)
		if err != nil {
			return fmt.Errorf("reserve attempt: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("count reserved attempts: %w", err)
		}
		if n != 1 {
			return delivery.ErrStarted
		}
		return nil
	})
}
