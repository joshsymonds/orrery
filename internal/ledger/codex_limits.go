package ledger

import (
	"context"
	"errors"
	"fmt"
)

const codexAccountPrefix = "codex-native:"

// CodexAccount names the direct login on the given host, independently of gateway accounts.
// This identifies the source of the readings, not the person signed in on the machine.
func CodexAccount(host string) string { return codexAccountPrefix + host }

// RecordCodexLimit records one asynchronous subscription window update. Codex can send these
// before any turn, with no associated request (request_id 0). Updating a slot says nothing about
// other slots, and a usage sample carries no claims, so neither drops the others' readings.
func (l *Ledger) RecordCodexLimit(ctx context.Context, account string, observed int64, claim Claim) error {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin Codex limit: %w", err)
	}
	if err = beginUsageIn(ctx, tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	source := claim.Source
	if source.Kind == "" {
		source = nativeSource(account)
	}
	claim.Provider = ProviderCodex
	if err = observeIn(ctx, tx, source, observed, 0, claim); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	_, err = tx.ExecContext(ctx, upsertReadingSQL, account, claim.Name, claim.Utilization,
		claim.Reset, claim.Status, observed, 0)
	if err != nil {
		return fmt.Errorf("record Codex limit %q: %w", claim.Name, errors.Join(err, tx.Rollback()))
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit Codex limit: %w", err)
	}
	return nil
}
