package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// DirectoryTotalsQuery totals the finalized requests that started in [?, ?) for each directory, in directory order. Its
// window is on started_at, so it reads through requests_started_at. A SUM skips a NULL billed cost, and a row with
// either its billed or its list cost unknown counts once as an unknown-cost request.
const DirectoryTotalsQuery = `SELECT directory, COUNT(*),
	SUM(input_tokens), SUM(output_tokens), SUM(cache_read_tokens), SUM(cache_write_tokens),
	COALESCE(SUM(billed_cost_nano_usd), 0),
	COALESCE(SUM(CASE WHEN billed_cost_nano_usd IS NULL OR list_cost_nano_usd IS NULL THEN 1 ELSE 0 END), 0)
	FROM requests
	WHERE completed_at IS NOT NULL AND started_at >= ? AND started_at < ?
	GROUP BY directory
	ORDER BY directory`

// DirectoryTotal is what one directory's requests did over a span: their number, their tokens by kind, the billed cost
// in nano US dollars, and the number of them whose cost is unknown. Directory is empty for the requests that carry
// none.
type DirectoryTotal struct {
	Directory           string
	Requests            int64
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheWriteTokens    int64
	BilledCostNanoUSD   int64
	UnknownCostRequests int64
}

// DirectoryTotals returns the totals of the finalized requests that started in the half-open span [from, to), in unix
// seconds, one for each directory they carry. An in-flight request is not counted. It returns nil, and no error, when
// the ledger file is absent.
func (r *Reader) DirectoryTotals(ctx context.Context, from, to int64) ([]DirectoryTotal, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	totals, err := queryDirectoryTotals(ctx, db, from, to)
	return totals, errors.Join(err, db.Close())
}

// queryDirectoryTotals runs DirectoryTotalsQuery on db over [from, to) and scans each directory it returns.
func queryDirectoryTotals(ctx context.Context, db *sql.DB, from, to int64) (totals []DirectoryTotal, err error) {
	rows, err := db.QueryContext(ctx, DirectoryTotalsQuery, from, to)
	if err != nil {
		return nil, fmt.Errorf("query directory totals: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	totals = []DirectoryTotal{}
	for rows.Next() {
		var total DirectoryTotal
		if err = rows.Scan(
			&total.Directory,
			&total.Requests,
			&total.InputTokens,
			&total.OutputTokens,
			&total.CacheReadTokens,
			&total.CacheWriteTokens,
			&total.BilledCostNanoUSD,
			&total.UnknownCostRequests,
		); err != nil {
			return nil, fmt.Errorf("scan directory total: %w", err)
		}
		totals = append(totals, total)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read directory totals: %w", err)
	}
	return totals, nil
}
