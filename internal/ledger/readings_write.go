package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
)

const (
	withdrawn = "withdrawn"
	rejected  = "rejected"
)

// Start with a write even on conflict. This takes SQLite's writer lock before reading the prior state, including
// for a native push whose transaction (unlike Finish's) hasn't already written a request.
const insertReadingSQL = `INSERT INTO limit_readings
	(account, claim, utilization, reset_at, status, observed_at, request_id, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (account, claim) DO NOTHING`

const priorReadingSQL = `SELECT utilization, reset_at, status, observed_at, request_id,
	COALESCE(updated_at, observed_at), ` + effectiveDroppedSQL + `
	FROM limit_readings WHERE account = ? AND claim = ?`

const updateReadingSQL = `UPDATE limit_readings SET utilization = ?, reset_at = ?, status = ?,
	observed_at = ?, request_id = ?, updated_at = ?, dropped = 0 WHERE account = ? AND claim = ?`

// Only normalize the copy for limit_readings. Finish has already recorded the answer itself in request_claims.
func readingFields(fields Claim) Claim {
	if u := fields.Utilization; u != nil && (*u < 0 || math.IsNaN(*u) || math.IsInf(*u, 0)) {
		fields.Utilization = nil
	}
	if fields.Reset != nil && *fields.Reset <= 0 {
		fields.Reset = nil
	}
	fields.Status = strings.TrimSpace(fields.Status)
	if fields.Status == withdrawn {
		fields.Utilization = nil
	}
	return fields
}

type readingState struct {
	Claim
	observed, requestID, updated int64
	dropped                      bool
}

func mergeReadingIn(ctx context.Context, tx *sql.Tx, account string, at, id int64, claim Claim) error {
	fields := readingFields(claim)
	if fields.Utilization == nil && fields.Reset == nil && fields.Status == "" {
		return nil
	}
	result, err := tx.ExecContext(
		ctx,
		insertReadingSQL,
		account,
		fields.Name,
		fields.Utilization,
		fields.Reset,
		fields.Status,
		at,
		id,
		at,
	)
	if err != nil {
		return fmt.Errorf("insert reading: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("read inserted count: %w", err)
	}
	if inserted != 0 {
		return nil
	}
	var old readingState
	err = tx.QueryRowContext(ctx, priorReadingSQL, account, fields.Name).Scan(&old.Utilization, &old.Reset, &old.Status,
		&old.observed, &old.requestID, &old.updated, &old.dropped)
	if err != nil {
		return fmt.Errorf("read prior reading: %w", err)
	}
	if old.codexResetDrift(fields, at) {
		fields.Reset = old.Reset
	}
	next, accept := old.merge(fields, at, id)
	if !accept {
		return nil
	}
	_, err = tx.ExecContext(ctx, updateReadingSQL, next.Utilization, next.Reset, next.Status,
		next.observed, next.requestID, next.updated, account, fields.Name)
	if err != nil {
		return fmt.Errorf("update reading: %w", err)
	}
	return nil
}

// Codex reports window lengths in minutes, but its reset estimate can move back
// by a few seconds between requests. Keep the recorded boundary as the anchor
// for sub-minute corrections so successive reports cannot walk it backwards.
// Only a newer utilization for a still-live window can make this correction.
func (old readingState) codexResetDrift(fields Claim, at int64) bool {
	const secondsPerMinute = 60
	if fields.Provider != ProviderCodex || fields.DurationSeconds == nil || *fields.DurationSeconds <= 0 ||
		fields.Utilization == nil || at <= old.updated {
		return false
	}
	if old.Reset == nil || fields.Reset == nil || *fields.Reset <= at {
		return false
	}
	earlierBy := *old.Reset - *fields.Reset
	return earlierBy > 0 && earlierBy < secondsPerMinute
}

// A new boundary starts empty. A bare reset cannot date an unbounded observation, and a stale period cannot
// displace a newer one even if its response was received later.
func (old readingState) merge(fields Claim, at, id int64) (readingState, bool) {
	if at < old.updated || old.stalePeriod(fields.Reset, at) {
		return old, false
	}
	next := readingState{Claim: fields, observed: at, requestID: id, updated: at}
	if old.dropped || old.Status == withdrawn || (old.Reset != nil && at >= *old.Reset) {
		return next, at > old.updated && canReplace(old, next)
	}
	if fields.Reset != nil && (old.Reset == nil || *old.Reset != *fields.Reset) {
		return next, old.acceptBoundary(next)
	}
	if at == old.updated {
		return old.complete(fields, id)
	}
	return old.retain(next), true
}

func (old readingState) acceptBoundary(next readingState) bool {
	if next.updated == old.updated {
		// An explicit rejection through a later reset extends the limit without lifting it. Use only
		// the new window's fields; neither a bare boundary nor an allowance can do this on a tie.
		return old.Reset != nil && next.Status == rejected
	}
	return canReplace(old, next)
}

func canReplace(old, next readingState) bool {
	// A reset alone can roll a known window forward, but cannot lift an invalidation or give a period to
	// evidence with no known reset.
	return next.Utilization != nil || next.Status != "" ||
		(old.Reset != nil && !old.dropped && old.Status != withdrawn)
}

func (old readingState) stalePeriod(reset *int64, at int64) bool {
	return reset != nil && (*reset <= at || (old.Reset != nil && *reset < *old.Reset))
}

// The displayed value owns the observation clock and source. With no utilization, that's the status, or just
// the boundary if neither report has a status.
func (old readingState) retain(next readingState) readingState {
	next.Reset = old.Reset
	if next.Utilization == nil && next.Status != withdrawn && (old.Utilization != nil || next.Status == "") {
		next.Utilization, next.observed, next.requestID = old.Utilization, old.observed, old.requestID
	}
	if next.Status == "" {
		next.Status = old.Status
	}
	return next
}

// Within one second, fill holes but don't let a replay overwrite a value or its source. Withdrawal takes
// precedence over rejection, and rejection over allowance. Only a strictly later observation can lift either.
func (old readingState) complete(fields Claim, id int64) (readingState, bool) {
	if fields.Status == withdrawn {
		old.Status, old.Utilization = withdrawn, nil
		old.observed, old.requestID = old.updated, id
		return old, true
	}
	if old.Status == rejected && fields.Status != "" && fields.Status != rejected {
		return old, false
	}
	changed := false
	// The first report this second may have advanced only the status, retaining an older utilization.
	if fields.Utilization != nil && (old.Utilization == nil || old.observed < old.updated) {
		old.Utilization, old.observed, old.requestID = fields.Utilization, old.updated, id
		changed = true
	}
	if fields.Status != "" && (old.Status == "" || (fields.Status == rejected && old.Status != rejected)) {
		old.Status = fields.Status
		if old.Utilization == nil {
			old.observed, old.requestID = old.updated, id
		}
		changed = true
	}
	return old, changed
}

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
		if err := mergeReadingIn(ctx, tx, account, finish.CompletedAt, id, claim); err != nil {
			return fmt.Errorf("upsert reading %q for request %d: %w", claim.Name, id, err)
		}
		if _, err := tx.ExecContext(ctx, recordClaimModelSQL, account, claim.Name, finish.ResolvedModel); err != nil {
			return fmt.Errorf("record model of claim %q for request %d: %w", claim.Name, id, err)
		}
	}
	return nil
}
