package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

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
	err = usageRows(ctx, tx, usageWindowsSQL+` ORDER BY provider, scope_key, claim`, &inventory.Windows, windowFields)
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

const usageWindowsSQL = `SELECT provider, scope_key, claim, source_key, request_id, period_key, duration_seconds,
 updated_at, observed_at, utilization, utilization_observed_at, reset_at, stale_at, status, limited FROM usage_windows`

func windowFields(window *UsageWindow) []any {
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
}

func usageRows[Row any](
	ctx context.Context,
	tx *sql.Tx,
	query string,
	dest *[]Row,
	fields func(*Row) []any,
	args ...any,
) (err error) {
	rows, err := tx.QueryContext(ctx, query, args...)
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

// requestUsageIn runs after the request has been finalized but before any legacy rows
// change. The immutable Start, not a claim header, owns the request's attribution.
func requestUsageIn(ctx context.Context, tx *sql.Tx, id int64, finish Finish) error {
	src, sourceErr := requestSourceIn(ctx, tx, id)
	if sourceErr != nil {
		return sourceErr
	}
	if len(finish.Claims) == 0 && src.Provider == "" {
		return nil
	}
	if err := beginUsageIn(ctx, tx); err != nil {
		return err
	}
	if len(finish.Claims) == 0 {
		member, readErr := observationSource(ctx, tx, src, src.Provider, finish.CompletedAt, id)
		if readErr != nil {
			return readErr
		}
		return writeUsageIn(ctx, tx, UsageChanges{Sources: []UsageSource{member}})
	}
	for _, c := range finish.Claims {
		if err := observeIn(ctx, tx, src, finish.CompletedAt, id, c); err != nil {
			return err
		}
	}
	return nil
}

func observationSource(
	ctx context.Context,
	tx *sql.Tx,
	pathInfo Attribution,
	provider Provider,
	at, id int64,
) (UsageSource, error) {
	if pathInfo.Kind == "" {
		var account, seat string
		if err := tx.QueryRowContext(ctx, `SELECT account,seat FROM requests WHERE id=?`, id).
			Scan(&account, &seat); err != nil {
			return UsageSource{}, fmt.Errorf("read legacy path: %w", err)
		}
		return legacyGateway(account, seat, provider, at), nil
	}
	src := pathInfo.Membership(provider, at)
	// The subscription actually forwarded by the gateway is local account evidence for
	// Claude. It says nothing about a translator's upstream login. A billed seat alone
	// is only a reporting path, even when its owner is known.
	if src.Key == src.SourceKey && pathInfo.Kind == SourceGateway && pathInfo.StoredKind == StoredSubscription &&
		provider == ProviderClaude && (pathInfo.Provider == "" || pathInfo.Provider == provider) {
		path := fmt.Sprintf("orrery:stored:v1:%q:%q", provider, pathInfo.StoredAccountID)
		src.Key = fmt.Sprintf("stored:%x", sha256.Sum256([]byte(path)))
	}
	return src, nil
}

func sampleWindow(src UsageSource, id int64, claim Claim) UsageWindow {
	window := UsageWindow{UsageScope: src.UsageScope, Claim: claim.Slot, SourceKey: src.SourceKey, RequestID: id,
		UpdatedAt: src.UpdatedAt, ObservedAt: new(src.UpdatedAt), DurationSeconds: claim.DurationSeconds,
		Utilization: claim.Utilization, ResetAt: claim.Reset, StaleAt: claim.StaleAt, Limited: claim.Limited}
	if claim.Status != "" {
		window.Status = new(claim.Status)
	}
	if claim.Utilization != nil {
		window.UtilizationObservedAt = new(src.UpdatedAt)
	}
	if claim.Reset != nil {
		window.PeriodKey = strconv.FormatInt(*claim.Reset, 10)
	}
	return window
}

func hasWindowEvidence(claim Claim) bool {
	return claim.DurationSeconds != nil || claim.Utilization != nil || claim.Reset != nil ||
		claim.Status != "" || claim.Limited != nil
}

func observeIn(ctx context.Context, tx *sql.Tx, pathInfo Attribution, at, id int64, raw Claim) error {
	claim := usageClaim(raw)
	if claim.Slot == "" || !hasWindowEvidence(claim) {
		return nil
	}
	src, err := observationSource(ctx, tx, pathInfo, claim.Provider, at, id)
	if err != nil {
		return err
	}
	window := sampleWindow(src, id, claim)
	prior, err := priorUsageIn(ctx, tx, window)
	if err != nil {
		return err
	}
	changes := UsageChanges{Sources: []UsageSource{src}}
	if claim.Status == withdrawn {
		// Leave the last state behind the fence for ordering. A withdrawal naming
		// another period never erases the current one.
		changes.Withdrawals = []UsageWithdrawal{
			{UsageScope: src.UsageScope, Claim: claim.Slot, PeriodKey: window.PeriodKey, UpdatedAt: at},
		}
		return writeUsageIn(ctx, tx, changes)
	}
	fences := prior.fences()
	if fences.hidden(window) {
		return nil
	}
	if len(prior.Windows) > 0 {
		old := prior.Windows[0]
		// A partial replay without a reset cannot evade its period's fence.
		if window.PeriodKey == "" && fences.blocks(old.UsageScope, old.Claim, old.PeriodKey, at) {
			return nil
		}
		var accepted bool
		window, accepted = old.mergeSample(claim, window, fences.hidden(old))
		if !accepted || fences.hidden(window) {
			return writeUsageIn(ctx, tx, changes)
		}
	}
	changes.Windows = []UsageWindow{window}
	return writeUsageIn(ctx, tx, changes)
}

func priorUsageIn(ctx context.Context, tx *sql.Tx, window UsageWindow) (UsageInventory, error) {
	var prior UsageInventory
	err := usageRows(
		ctx,
		tx,
		usageWindowsSQL+` WHERE provider=? AND scope_key=? AND claim=?`,
		&prior.Windows,
		windowFields,
		window.Provider,
		window.Key,
		window.Claim,
	)
	if err != nil {
		return prior, fmt.Errorf("prior usage slot: %w", err)
	}
	err = usageRows(ctx, tx, `SELECT provider,scope_key,claim,period_key,updated_at FROM usage_withdrawals
 WHERE provider=? AND scope_key=? AND (claim='' OR claim=?)`, &prior.Withdrawals, func(f *UsageWithdrawal) []any {
		return []any{&f.Provider, &f.Key, &f.Claim, &f.PeriodKey, &f.UpdatedAt}
	}, window.Provider, window.Key, window.Claim)
	if err != nil {
		return prior, fmt.Errorf("prior withdrawals: %w", err)
	}
	return prior, nil
}

func (w UsageWindow) state() readingState {
	state := readingState{Claim: Claim{Name: w.Claim, Utilization: w.Utilization, Reset: w.ResetAt},
		updated: w.UpdatedAt, observed: w.UpdatedAt, requestID: w.RequestID}
	if w.Status != nil {
		state.Status = *w.Status
	}
	if w.ObservedAt != nil {
		state.observed = *w.ObservedAt
	}
	if w.UtilizationObservedAt != nil {
		state.observed = *w.UtilizationObservedAt
	}
	return state
}

// Use the same boundary, tie and retention decisions as routing. Duration is an
// additional provider boundary, not part of the claim key. A shorter replacement
// can reset sooner. In either direction start completely empty.
func (w UsageWindow) mergeSample(claim Claim, sample UsageWindow, invalidated bool) (UsageWindow, bool) {
	at := sample.UpdatedAt
	changed := w.DurationSeconds != nil && claim.DurationSeconds != nil && *w.DurationSeconds != *claim.DurationSeconds
	if changed {
		return sample, at > w.UpdatedAt && (claim.Reset == nil || *claim.Reset > at)
	}
	old := w.state()
	old.dropped = invalidated
	if old.codexResetDrift(claim, at) {
		claim.Reset = w.ResetAt
		sample.ResetAt, sample.PeriodKey = w.ResetAt, w.PeriodKey
	}
	next, ok := old.merge(claim, at, sample.RequestID)
	if !ok {
		return w, false
	}
	if invalidated || old.Status == withdrawn || old.Reset != nil && at >= *old.Reset ||
		(claim.Reset != nil && (old.Reset == nil || *old.Reset != *claim.Reset)) {
		return sample, true
	}
	return w.retainFields(sample, old, next), true
}

func (w UsageWindow) retainFields(sample UsageWindow, old, next readingState) UsageWindow {
	at := sample.UpdatedAt
	if sample.DurationSeconds == nil && sample.Utilization == nil {
		sample.DurationSeconds = w.DurationSeconds
	}
	if sample.ResetAt == nil {
		sample.ResetAt, sample.PeriodKey = w.ResetAt, w.PeriodKey
	}
	if next.Status != "" {
		sample.Status = new(next.Status)
	}
	if sample.Limited == nil {
		sample.Limited = w.Limited
	}
	if next.Utilization != nil {
		sample.Utilization = next.Utilization
		sample.UtilizationObservedAt = new(next.observed)
	}
	if next.observed < at ||
		(at == old.updated && old.Utilization != nil && old.observed == at && next.Utilization != nil) {
		sample.SourceKey, sample.RequestID, sample.StaleAt = w.SourceKey, w.RequestID, w.StaleAt
		if next.Utilization == nil {
			sample.ObservedAt = w.ObservedAt
		}
	}
	return sample
}
