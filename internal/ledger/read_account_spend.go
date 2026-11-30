package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The spans AccountSpend reaches back from its end, in seconds.
const (
	spendDay   = 24 * 60 * 60
	spendWeek  = 7 * spendDay
	spendMonth = 31 * spendDay
)

// AccountSpendQuery totals, for each seat its n ? marks name, the finalized requests that started in the 31 days
// before its end. Its first two ? mark the starts of the last day and the last 7 days, and its last two the start of
// the 31 days and the end. For each seat it sums the billed cost of the requests that started at or after each of
// those starts, and the billed cost of all of them. It counts the requests whose billed or list cost is unknown. A
// SUM skips a NULL cost. The rows are found through the requests_seat_started_at index, by seat and started_at.
func AccountSpendQuery(n int) string {
	var marks strings.Builder
	for i := range n {
		if i > 0 {
			marks.WriteString(", ")
		}
		marks.WriteString("?")
	}
	return fmt.Sprintf(`SELECT seat,
	COALESCE(SUM(CASE WHEN started_at >= ? THEN billed_cost_nano_usd END), 0),
	COALESCE(SUM(CASE WHEN started_at >= ? THEN billed_cost_nano_usd END), 0),
	COALESCE(SUM(billed_cost_nano_usd), 0),
	COALESCE(SUM(CASE WHEN billed_cost_nano_usd IS NULL OR list_cost_nano_usd IS NULL THEN 1 ELSE 0 END), 0)
	FROM requests
	WHERE completed_at IS NOT NULL AND seat IN (%s) AND started_at >= ? AND started_at < ?
	GROUP BY seat
	ORDER BY seat`, marks.String())
}

// SeatWindows is what one seat's finalized requests spent over the windows AccountSpend reads, which all end at the
// same time: the billed cost over the last day, the last 7 days and the last 31 days, in nano US dollars, and the
// number of the requests in the last 31 days whose cost is unknown.
type SeatWindows struct {
	Seat               string
	Billed1dNanoUSD    int64
	Billed7dNanoUSD    int64
	Billed31dNanoUSD   int64
	Unknown31dRequests int64
}

// AccountSpend returns, for each of seats with a finalized request in the 31 days before to, in unix seconds, what that
// seat's requests spent over the last day, the last 7 days and the last 31 days. Each window is half-open, [to - span,
// to). A request counts toward its seat whatever account its row names, so a request stored before its seat's account
// existed counts too. A seat with no such request has no entry. It returns nil, and no error, when the ledger file is
// absent, and when seats is empty it runs no query.
func (r *Reader) AccountSpend(ctx context.Context, to int64, seats []string) ([]SeatWindows, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	if len(seats) == 0 {
		return nil, errors.Join(db.Close())
	}
	spend, err := queryAccountSpend(ctx, db, to, seats)
	return spend, errors.Join(err, db.Close())
}

// queryAccountSpend runs AccountSpendQuery on db for seats, with the windows ending at to, and scans each seat it
// returns.
func queryAccountSpend(ctx context.Context, db *sql.DB, to int64, seats []string) (spend []SeatWindows, err error) {
	args := make([]any, 0, len(seats)+4)
	args = append(args, to-spendDay, to-spendWeek)
	for _, seat := range seats {
		args = append(args, seat)
	}
	args = append(args, to-spendMonth, to)
	rows, err := db.QueryContext(ctx, AccountSpendQuery(len(seats)), args...)
	if err != nil {
		return nil, fmt.Errorf("query account spend: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	spend = []SeatWindows{}
	for rows.Next() {
		var seatWindows SeatWindows
		if err = rows.Scan(
			&seatWindows.Seat,
			&seatWindows.Billed1dNanoUSD,
			&seatWindows.Billed7dNanoUSD,
			&seatWindows.Billed31dNanoUSD,
			&seatWindows.Unknown31dRequests,
		); err != nil {
			return nil, fmt.Errorf("scan account spend: %w", err)
		}
		spend = append(spend, seatWindows)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read account spend: %w", err)
	}
	return spend, nil
}
