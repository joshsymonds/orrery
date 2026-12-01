package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// upsertSeatKeySQL stores a seat's key fingerprint and the second it was read at, replacing the seat's stored row.
const upsertSeatKeySQL = `INSERT INTO seat_keys (seat, fingerprint, read_at) VALUES (?, ?, ?)
	ON CONFLICT (seat) DO UPDATE SET fingerprint = excluded.fingerprint, read_at = excluded.read_at`

// seatKeysQuery selects every seat's key fingerprint and read time, one row for each seat.
const seatKeysQuery = `SELECT seat, fingerprint, read_at FROM seat_keys`

// SeatKey is a seat's recorded key, as its fingerprint and the unix second it was read at. The ledger holds no key.
type SeatKey struct {
	Fingerprint string
	ReadAt      int64
}

// RecordSeatKey records the key fingerprint read for seat at the unix second at, replacing the seat's stored row.
func (l *Ledger) RecordSeatKey(ctx context.Context, seat, fingerprint string, at int64) error {
	if _, err := l.db.ExecContext(ctx, upsertSeatKeySQL, seat, fingerprint, at); err != nil {
		return fmt.Errorf("record key of seat %q: %w", seat, err)
	}
	return nil
}

// SeatKeys returns the recorded key of each seat, keyed by seat. It returns nil, and no error, when the ledger file is
// absent.
func (r *Reader) SeatKeys(ctx context.Context) (map[string]SeatKey, error) {
	db, ok, err := r.open(ctx)
	if err != nil || !ok {
		return nil, err
	}
	keys, err := querySeatKeys(ctx, db)
	return keys, errors.Join(err, db.Close())
}

// querySeatKeys runs seatKeysQuery on db and returns the key of each seat it reads.
func querySeatKeys(ctx context.Context, db *sql.DB) (keys map[string]SeatKey, err error) {
	rows, err := db.QueryContext(ctx, seatKeysQuery)
	if err != nil {
		return nil, fmt.Errorf("query seat keys: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	keys = map[string]SeatKey{}
	for rows.Next() {
		var seat string
		var key SeatKey
		if err = rows.Scan(&seat, &key.Fingerprint, &key.ReadAt); err != nil {
			return nil, fmt.Errorf("scan seat key: %w", err)
		}
		keys[seat] = key
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read seat keys: %w", err)
	}
	return keys, nil
}
