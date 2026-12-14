package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Reads and merges discount the old omission mark only for an intact gateway observation: check its exact source
// and carrier by primary key, including NULL fields. An unsupported mark remains an invalidation.
const legacyDroppedSQL = `CASE WHEN dropped = 0 THEN 0 WHEN EXISTS (
		SELECT 1 FROM requests
		JOIN request_claims c ON c.request_id = requests.id AND c.claim = limit_readings.claim
		JOIN limit_claim_models m ON m.account = requests.account AND m.claim = c.claim
			AND m.model = requests.resolved_model
		WHERE requests.id = limit_readings.request_id AND requests.id > 0
		AND requests.account = limit_readings.account AND requests.completed_at = limit_readings.observed_at
		AND c.status = limit_readings.status
		AND c.utilization IS limit_readings.utilization AND c.reset_at IS limit_readings.reset_at
	) THEN 0 ELSE dropped END`

// The omission writer never advanced a watermark. A later invalidation wins even over intact source fields.
const effectiveDroppedSQL = `CASE WHEN updated_at > observed_at THEN dropped ELSE ` + legacyDroppedSQL + ` END`

const readingsColumns = `SELECT account, claim, utilization, reset_at, status, observed_at, `
const readingsFrom = ` AS dropped FROM limit_readings ORDER BY account, claim`

// ReadingsQuery returns history, not a judgment about expiry. Never replay older claims or change the file.
const ReadingsQuery = readingsColumns + effectiveDroppedSQL + readingsFrom

// Reading is one usage limit reading of an account and claim. A nil Utilization or Reset is a reading that gives none,
// and Observed is in unix seconds.
type Reading struct {
	Account     string
	Claim       string
	Utilization *float64
	Reset       *int64
	Status      string
	Observed    int64
	Dropped     bool
}

// Readings returns the usage limit readings, one for each account and claim. It returns nil, and no error, when the
// ledger file is absent.
func (r *Reader) Readings(ctx context.Context) ([]Reading, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	readings, err := queryReadings(ctx, db)
	return readings, errors.Join(err, db.Close())
}

// queryReadings runs ReadingsQuery on db and scans each reading it returns.
func queryReadings(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (readings []Reading, err error) {
	// A read-only consumer may open the ledger before either writer has run migration 00006.
	var ordered bool
	const hasOrder = `SELECT EXISTS (SELECT 1 FROM pragma_table_info('limit_readings') WHERE name='updated_at')`
	if err = db.QueryRowContext(ctx, hasOrder).Scan(&ordered); err != nil {
		return nil, fmt.Errorf("read ledger clock schema: %w", err)
	}
	query := ReadingsQuery
	if !ordered {
		query = readingsColumns + legacyDroppedSQL + readingsFrom
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query readings: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	readings = []Reading{}
	for rows.Next() {
		var reading Reading
		var utilization sql.NullFloat64
		var reset sql.NullInt64
		if err = rows.Scan(
			&reading.Account, &reading.Claim, &utilization, &reset,
			&reading.Status, &reading.Observed, &reading.Dropped,
		); err != nil {
			return nil, fmt.Errorf("scan reading: %w", err)
		}
		if utilization.Valid {
			value := utilization.Float64
			reading.Utilization = &value
		}
		if reset.Valid {
			value := reset.Int64
			reading.Reset = &value
		}
		readings = append(readings, reading)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read readings: %w", err)
	}
	return readings, nil
}
