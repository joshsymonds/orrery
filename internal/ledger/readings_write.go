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

// dropOmittedSQL marks dropped each stored reading of the account that the request omits, when the request's model has
// carried the claim before and the request is not older than the reading. The claims the request carries are the rows
// finishIn stored for it in request_claims, so a reading they name is left alone.
const dropOmittedSQL = `UPDATE limit_readings SET dropped = 1
	WHERE account = ? AND observed_at <= ?
	AND NOT EXISTS (SELECT 1 FROM request_claims c WHERE c.request_id = ? AND c.claim = limit_readings.claim)
	AND EXISTS (SELECT 1 FROM limit_claim_models m
		WHERE m.account = limit_readings.account AND m.claim = limit_readings.claim AND m.model = ?)`

// writeReadingsIn writes the usage limit readings of the request id, finalized as finish, within tx. The request's
// stored account owns them. It upserts each claim the request carries and records the request's model as having
// carried it, then marks dropped each stored reading the request omits that its model has carried.
func writeReadingsIn(ctx context.Context, tx *sql.Tx, id int64, finish Finish) error {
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
	if _, err := tx.ExecContext(ctx, dropOmittedSQL,
		account, finish.CompletedAt, id, finish.ResolvedModel); err != nil {
		return fmt.Errorf("drop readings omitted by request %d: %w", id, err)
	}
	return nil
}
