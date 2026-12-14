package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// UsageReadings takes field 1 and the scoped inventory from one SQLite snapshot. A reader can
// reach an old ledger before a writer migrates it. Such a file has no durable generation and
// can supply only field 1, never an authoritative empty snapshot.
func (r *Reader) UsageReadings(ctx context.Context) ([]Reading, UsageInventory, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, UsageInventory{Generation: 1}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, UsageInventory{}, errors.Join(fmt.Errorf("begin readings: %w", err), db.Close())
	}
	readings, err := queryReadings(ctx, tx)
	var inventory UsageInventory
	if err == nil {
		inventory, err = readInventoryIn(ctx, tx, readings)
	}
	if joined := errors.Join(err, tx.Rollback(), db.Close()); joined != nil {
		return nil, UsageInventory{}, joined
	}
	return readings, inventory, nil
}

func readInventoryIn(ctx context.Context, tx *sql.Tx, readings []Reading) (UsageInventory, error) {
	var migrated bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM goose_db_version WHERE version_id=7 AND is_applied)`).
		Scan(&migrated)
	if err != nil {
		return UsageInventory{}, fmt.Errorf("read usage migration: %w", err)
	}
	if !migrated {
		return UsageInventory{}, nil
	}
	inventory, err := usageInventoryIn(ctx, tx)
	if err != nil {
		return UsageInventory{}, err
	}
	if inventory.Generation == 1 {
		inventory.UsageChanges, err = legacyUsageIn(ctx, tx, readings)
	}
	return inventory, err
}

// Take the writer lock even for a requestless push. Generation one denotes the untouched
// migration. Freeze its exact legacy projection BEFORE the first scoped write can overwrite
// any of those host/account rows. Never replay field 1 over the merged inventory thereafter.
func beginUsageIn(ctx context.Context, tx *sql.Tx) error {
	var previous int64
	err := tx.QueryRowContext(ctx, `UPDATE usage_generation SET generation=generation+1 RETURNING generation-1`).
		Scan(&previous)
	if err != nil {
		return fmt.Errorf("begin usage generation: %w", err)
	}
	if previous != 1 {
		return nil
	}
	readings, err := queryReadings(ctx, tx)
	if err != nil || len(readings) == 0 {
		return err
	}
	changes, err := legacyUsageIn(ctx, tx, readings)
	if err != nil {
		return err
	}
	return writeUsageIn(ctx, tx, changes)
}

func nativeSource(account string) Attribution {
	return Attribution{
		Kind:     SourceNative,
		Host:     strings.TrimPrefix(account, codexAccountPrefix),
		Provider: ProviderCodex,
	}
}

// A legacy caller UUID or account name is a discriminator only. It is neither a display
// label nor proof of a subscription, even if an account with that ID exists today.
func legacyGateway(account, seat string, provider Provider, at int64) UsageSource {
	src := Attribution{Kind: SourceGateway, Seat: seat}.Membership(provider, at)
	path := fmt.Sprintf("orrery:legacy:v1:%q:%q", src.SourceKey, account)
	src.SourceKey = fmt.Sprintf("source:%x", sha256.Sum256([]byte(path)))
	src.Key = src.SourceKey
	return src
}

// Only the old Codex claim spelling carries slot/duration evidence on untyped writes.
func legacySlot(claim Claim) Claim {
	claim.Slot = claim.Name
	suffix, ok := strings.CutPrefix(claim.Name, "codex-")
	slot, duration, _ := strings.Cut(suffix, "-")
	if !ok || claim.Provider == ProviderClaude || (slot != "primary" && slot != "secondary") {
		return claim
	}
	claim.Provider, claim.Slot = ProviderCodex, slot
	const secondsPerMinute = 60
	if minutes, found := strings.CutSuffix(duration, "m"); found && claim.DurationSeconds == nil {
		n, err := strconv.ParseInt(minutes, 10, 64)
		if err == nil && n > 0 && n <= math.MaxInt64/secondsPerMinute {
			claim.DurationSeconds = new(n * secondsPerMinute)
		}
	}
	return claim
}

func usageClaim(claim Claim) Claim {
	if claim.Slot == "" {
		claim = legacySlot(claim)
	}
	if claim.Provider == "" {
		claim.Provider = ProviderClaude
	}
	if claim.DurationSeconds != nil && *claim.DurationSeconds <= 0 {
		claim.DurationSeconds = nil
	}
	if claim.Utilization != nil && *claim.Utilization > 1 {
		claim.Utilization = nil
	}
	return readingFields(claim)
}

type usageSlot struct {
	UsageScope
	claim string
}

func legacyUsageIn(ctx context.Context, tx *sql.Tx, readings []Reading) (UsageChanges, error) {
	var changes UsageChanges
	var ordered bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('limit_readings') WHERE name='updated_at')`).
		Scan(&ordered)
	if err != nil {
		return changes, fmt.Errorf("legacy reading schema: %w", err)
	}
	// Use the effective drop mark from queryReadings, including R2's recoverable omissions.
	slots := make(map[usageSlot]int)
	sources := make(map[string]int)
	for _, r := range readings {
		if r.Dropped || r.Claim == "" {
			continue
		}
		src, window, readErr := legacyWindow(ctx, tx, r, ordered)
		if readErr != nil {
			return UsageChanges{}, readErr
		}
		if i, ok := sources[src.SourceKey]; !ok {
			sources[src.SourceKey] = len(changes.Sources)
			changes.Sources = append(changes.Sources, src)
		} else if src.UpdatedAt > changes.Sources[i].UpdatedAt {
			changes.Sources[i] = src
		}
		slot := usageSlot{window.UsageScope, window.Claim}
		if i, ok := slots[slot]; !ok {
			slots[slot] = len(changes.Windows)
			changes.Windows = append(changes.Windows, window)
		} else if window.UpdatedAt > changes.Windows[i].UpdatedAt {
			changes.Windows[i] = window
		}
	}
	return changes, nil
}

func legacyWindow(ctx context.Context, tx *sql.Tx, reading Reading, ordered bool) (UsageSource, UsageWindow, error) {
	const from = ` FROM limit_readings l LEFT JOIN requests reading ON reading.id=l.request_id WHERE l.account=? AND l.claim=?`
	query := `SELECT l.request_id,coalesce(reading.seat,''),l.observed_at` + from
	if ordered {
		query = `SELECT l.request_id,coalesce(reading.seat,''),coalesce(l.updated_at,l.observed_at)` + from
	}
	var id, updated int64
	var seat string
	if err := tx.QueryRowContext(ctx, query, reading.Account, reading.Claim).Scan(&id, &seat, &updated); err != nil {
		return UsageSource{}, UsageWindow{}, fmt.Errorf("legacy reading provenance: %w", err)
	}
	claim := Claim{Name: reading.Claim, Utilization: reading.Utilization, Status: reading.Status, Reset: reading.Reset}
	if id == 0 && strings.HasPrefix(reading.Account, codexAccountPrefix) {
		claim.Provider = ProviderCodex
	}
	claim = usageClaim(claim)
	src := legacyGateway(reading.Account, seat, claim.Provider, updated)
	if id == 0 && claim.Provider == ProviderCodex {
		src = nativeSource(reading.Account).Membership(claim.Provider, updated)
	}
	w := sampleWindow(src, id, claim)
	w.ObservedAt = new(reading.Observed)
	if w.Utilization != nil {
		w.UtilizationObservedAt = new(reading.Observed)
	}
	return src, w, nil
}

type fenceKey struct {
	UsageScope
	claim, period string
}
type usageFences map[fenceKey]int64

func (inventory UsageInventory) fences() usageFences {
	fences := make(usageFences, len(inventory.Withdrawals))
	for _, f := range inventory.Withdrawals {
		fences[fenceKey{f.UsageScope, f.Claim, f.PeriodKey}] = f.UpdatedAt
	}
	return fences
}
func (fences usageFences) blocks(scope UsageScope, claim, period string, at int64) bool {
	fence, ok := fences[fenceKey{scope, claim, period}]
	return ok && at <= fence
}
func (fences usageFences) hidden(window UsageWindow) bool {
	scope, slot, at := window.UsageScope, window.Claim, window.UpdatedAt
	return fences.blocks(scope, "", "", at) || fences.blocks(scope, slot, "", at) ||
		fences.blocks(scope, slot, window.PeriodKey, at)
}

// Active returns just memberships and windows not superseded by a row, claim or period
// withdrawal. A complete inventory expresses those removals by omission, even after restart.
func (inventory UsageInventory) Active() UsageChanges {
	fences := inventory.fences()
	return UsageChanges{
		Sources: slices.DeleteFunc(
			slices.Clone(inventory.Sources),
			func(src UsageSource) bool { return fences.blocks(src.UsageScope, "", "", src.UpdatedAt) },
		),
		Windows: slices.DeleteFunc(slices.Clone(inventory.Windows), func(window UsageWindow) bool {
			return window.Status != nil && *window.Status == withdrawn || fences.hidden(window)
		}),
	}
}
