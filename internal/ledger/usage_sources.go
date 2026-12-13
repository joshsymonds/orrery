package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// Provider scopes a quota key or claim; it is not inferred from a requested model.
type Provider string

// SourceKind describes where a report was collected, not an account type.
type SourceKind string

// StoredKind describes the evidence for a stored account at request time.
type StoredKind string

// Providers, reporting paths and stored relations occupy separate namespaces.
const (
	ProviderClaude Provider = "claude"
	ProviderCodex  Provider = "codex"

	SourceNative  SourceKind = "native"
	SourceGateway SourceKind = "gateway"

	StoredBilled       StoredKind = "billed"
	StoredSubscription StoredKind = "subscription"
)

// Attribution is evidence from the actual operation. Empty means unobserved. Provider qualifies
// QuotaKey only; StoredAccountID is the local billed or subscription relation, never a provider ID.
type Attribution struct {
	Kind            SourceKind
	Host, Seat      string
	Provider        Provider
	QuotaKey        session.QuotaKey
	StoredKind      StoredKind
	StoredAccountID string
}

// NativeStart binds the event's own evidence without changing the legacy host-based spend key.
func NativeStart(host string, start Start, event session.Usage) Start {
	start.Account = CodexAccount(host)
	start.Seat = start.Account
	start.Source = Attribution{Kind: SourceNative, Host: host, Provider: ProviderCodex, QuotaKey: event.QuotaKey}
	return start
}

// NativeClaim converts an asynchronous report for RecordCodexLimit, without a request or a login lookup.
func NativeClaim(host string, event session.RateLimit) Claim {
	claim := Claim{
		Name: event.Kind, Status: event.Status, Utilization: event.Utilization, Limited: event.Limited,
		Provider: ProviderCodex, Slot: event.Slot,
		Source: Attribution{Kind: SourceNative, Host: host, Provider: ProviderCodex, QuotaKey: event.QuotaKey},
	}
	if !event.ResetsAt.IsZero() {
		claim.Reset = new(event.ResetsAt.Unix())
	}
	if event.DurationSeconds != nil && *event.DurationSeconds > 0 {
		claim.DurationSeconds = event.DurationSeconds
	}
	return claim
}

// UsageScope identifies a row. Key is namespaced: quota: for verified provider evidence,
// stored: for substantiated local account identity, source: for an unidentified reporter.
type UsageScope struct {
	Provider Provider
	Key      string
}

// UsageSource is one membership, not the current login of a host or the owner of a seat.
type UsageSource struct {
	UsageScope
	SourceKey       string
	Kind            SourceKind
	Host, Seat      string
	StoredKind      StoredKind
	StoredAccountID string
	UpdatedAt       int64
}

// Membership binds a claim to its reporting path. Never apply one provider's key to another
// provider's claim, or promote stored billing evidence alone to a verified provider login.
func (a Attribution) Membership(provider Provider, at int64) UsageSource {
	path := fmt.Sprintf("orrery:source:v1:%q:%q:%q:%q:%q:%q", provider, a.Kind, a.Host, a.Seat,
		a.StoredKind, a.StoredAccountID)
	sourceKey := fmt.Sprintf("source:%x", sha256.Sum256([]byte(path)))
	scope := UsageScope{Provider: provider, Key: sourceKey}
	if a.QuotaKey != "" && a.Provider == provider && provider != "" {
		scope.Key = string(a.QuotaKey)
	}
	return UsageSource{
		UsageScope: scope, SourceKey: sourceKey, Kind: a.Kind, Host: a.Host, Seat: a.Seat,
		StoredKind: a.StoredKind, StoredAccountID: a.StoredAccountID, UpdatedAt: at,
	}
}

// UsageWindow is the merged state of one stable claim. UpdatedAt orders reports; ObservedAt and
// UtilizationObservedAt date the displayed observations. RequestID zero is a standalone sample.
type UsageWindow struct {
	UsageScope
	Claim, SourceKey, PeriodKey string
	RequestID, UpdatedAt        int64
	DurationSeconds             *int64
	ObservedAt                  *int64
	Utilization                 *float64
	UtilizationObservedAt       *int64
	ResetAt, StaleAt            *int64
	Status                      *string
	Limited                     *bool
}

// UsageWithdrawal fences a row, a claim or a particular period, even after a replacement arrives.
type UsageWithdrawal struct {
	UsageScope
	Claim, PeriodKey string
	UpdatedAt        int64
}

// UsageChanges holds accepted state, not raw samples. Omission is not withdrawal.
type UsageChanges struct {
	Sources     []UsageSource
	Windows     []UsageWindow
	Withdrawals []UsageWithdrawal
}

// UsageInventory is a single ledger snapshot, including fences needed to interpret retained rows.
type UsageInventory struct {
	Generation int64
	UsageChanges
}

// requestSourceIn recovers Start's evidence at Finish. A legacy request has none.
func requestSourceIn(ctx context.Context, tx *sql.Tx, id int64) (Attribution, error) {
	var src Attribution
	err := tx.QueryRowContext(ctx, `SELECT kind, host, seat, provider, quota_key, stored_kind, stored_account_id
		FROM request_sources WHERE request_id = ?`, id).Scan(&src.Kind, &src.Host, &src.Seat, &src.Provider,
		&src.QuotaKey, &src.StoredKind, &src.StoredAccountID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Attribution{}, fmt.Errorf("read request source: %w", err)
	}
	return src, nil
}

// writeUsageIn stores the caller's merge result and advances its generation in the same transaction.
// The merging writer holds SQLite's write lock and checks prior windows and fences before calling.
func writeUsageIn(ctx context.Context, tx *sql.Tx, changes UsageChanges) error {
	for _, src := range changes.Sources {
		_, err := tx.ExecContext(ctx, `INSERT INTO usage_sources
			(provider, scope_key, source_key, kind, host, seat, stored_kind, stored_account_id, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (provider, scope_key, source_key) DO UPDATE SET updated_at = max(updated_at, excluded.updated_at)`,
			src.Provider, src.Key, src.SourceKey, src.Kind, src.Host, src.Seat, src.StoredKind, src.StoredAccountID,
			src.UpdatedAt)
		if err != nil {
			return fmt.Errorf("record usage membership: %w", err)
		}
	}
	for _, window := range changes.Windows {
		_, err := tx.ExecContext(
			ctx,
			`INSERT OR REPLACE INTO usage_windows
			(provider, scope_key, claim, source_key, request_id, period_key, duration_seconds, updated_at,
			observed_at, utilization, utilization_observed_at, reset_at, stale_at, status, limited)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			window.Provider,
			window.Key,
			window.Claim,
			window.SourceKey,
			window.RequestID,
			window.PeriodKey,
			window.DurationSeconds,
			window.UpdatedAt,
			window.ObservedAt,
			window.Utilization,
			window.UtilizationObservedAt,
			window.ResetAt,
			window.StaleAt,
			window.Status,
			window.Limited,
		)
		if err != nil {
			return fmt.Errorf("record usage window: %w", err)
		}
	}
	for _, fence := range changes.Withdrawals {
		_, err := tx.ExecContext(
			ctx,
			`INSERT INTO usage_withdrawals (provider, scope_key, claim, period_key, updated_at)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (provider, scope_key, claim, period_key)
			DO UPDATE SET updated_at = max(updated_at, excluded.updated_at)`,
			fence.Provider,
			fence.Key,
			fence.Claim,
			fence.PeriodKey,
			fence.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("record usage withdrawal: %w", err)
		}
	}
	var generation int64
	err := tx.QueryRowContext(ctx, `UPDATE usage_generation SET generation = generation + 1 RETURNING generation`).
		Scan(&generation)
	if err != nil {
		return fmt.Errorf("advance usage generation: %w", err)
	}
	return nil
}

// UsageInventory reads memberships, windows, withdrawals and their generation together. No ledger
// means the initial empty state; a failed query never returns a partial inventory as complete.
func (r *Reader) UsageInventory(ctx context.Context) (UsageInventory, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return UsageInventory{Generation: 1}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return UsageInventory{}, errors.Join(fmt.Errorf("begin usage inventory: %w", err), db.Close())
	}
	inventory, err := usageInventoryIn(ctx, tx)
	if joined := errors.Join(err, tx.Rollback(), db.Close()); joined != nil {
		return UsageInventory{}, joined
	}
	return inventory, nil
}

func usageInventoryIn(ctx context.Context, tx *sql.Tx) (UsageInventory, error) {
	var inventory UsageInventory
	err := tx.QueryRowContext(ctx, `SELECT generation FROM usage_generation`).Scan(&inventory.Generation)
	if err != nil {
		return UsageInventory{}, fmt.Errorf("read usage generation: %w", err)
	}
	err = usageRows(ctx, tx, `SELECT provider, scope_key, source_key, kind, host, seat, stored_kind,
		stored_account_id, updated_at FROM usage_sources ORDER BY provider, scope_key, source_key`,
		&inventory.Sources, func(src *UsageSource) []any {
			return []any{&src.Provider, &src.Key, &src.SourceKey, &src.Kind, &src.Host, &src.Seat,
				&src.StoredKind, &src.StoredAccountID, &src.UpdatedAt}
		})
	if err != nil {
		return UsageInventory{}, fmt.Errorf("read usage sources: %w", err)
	}
	err = usageRows(ctx, tx, `SELECT provider, scope_key, claim, source_key, request_id, period_key, duration_seconds,
		updated_at, observed_at, utilization, utilization_observed_at, reset_at, stale_at, status, limited
		FROM usage_windows ORDER BY provider, scope_key, claim`, &inventory.Windows, func(window *UsageWindow) []any {
		return []any{
			&window.Provider,
			&window.Key,
			&window.Claim,
			&window.SourceKey,
			&window.RequestID,
			&window.PeriodKey,
			&window.DurationSeconds,
			&window.UpdatedAt,
			&window.ObservedAt,
			&window.Utilization,
			&window.UtilizationObservedAt,
			&window.ResetAt,
			&window.StaleAt,
			&window.Status,
			&window.Limited,
		}
	})
	if err != nil {
		return UsageInventory{}, fmt.Errorf("read usage windows: %w", err)
	}
	err = usageRows(ctx, tx, `SELECT provider, scope_key, claim, period_key, updated_at FROM usage_withdrawals
		ORDER BY provider, scope_key, claim, period_key`, &inventory.Withdrawals, func(fence *UsageWithdrawal) []any {
		return []any{&fence.Provider, &fence.Key, &fence.Claim, &fence.PeriodKey, &fence.UpdatedAt}
	})
	if err != nil {
		return UsageInventory{}, fmt.Errorf("read usage withdrawals: %w", err)
	}
	return inventory, nil
}

func usageRows[Row any](
	ctx context.Context,
	tx *sql.Tx,
	query string,
	dest *[]Row,
	fields func(*Row) []any,
) (err error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query inventory: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var row Row
		if err = rows.Scan(fields(&row)...); err != nil {
			return fmt.Errorf("scan inventory: %w", err)
		}
		*dest = append(*dest, row)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("iterate inventory: %w", err)
	}
	return nil
}
