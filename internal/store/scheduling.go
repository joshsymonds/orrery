package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrSchedulingConflict reports a save that does not follow the stored version. Load the record again before deciding.
var ErrSchedulingConflict = errors.New("scheduling record changed since it was read")

// SchedulingRecord returns a record the whole fleet shares and its version. An absent record is version 0 with no data.
func (s *Store) SchedulingRecord(ctx context.Context, key string) (int64, []byte, error) {
	row, err := sqlcgen.New(s.read).GetSchedulingRecord(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("read scheduling record %s: %w", key, err)
	}
	return row.Version, row.Data, nil
}

// SaveSchedulingRecord stores data as version, which must be one above the stored version. Otherwise it returns an
// error matching ErrSchedulingConflict and changes nothing. An error matching ErrCommitUnknown leaves open whether the
// save happened.
func (s *Store) SaveSchedulingRecord(ctx context.Context, key string, version int64, data []byte) error {
	return s.saveSchedulingRecord(ctx, key, version, data, nil)
}

func (s *Store) saveSchedulingRecord(ctx context.Context, key string, version int64, data, history []byte) error {
	if key == "" {
		return fmt.Errorf("scheduling record: %w", ErrEmptyRowID)
	}
	if version < 1 {
		return fmt.Errorf("scheduling record %s: version %d is below 1", key, version)
	}
	if data == nil {
		data = []byte{}
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		var saved int64
		var err error
		if version == 1 {
			saved, err = queries.InsertSchedulingRecord(ctx, sqlcgen.InsertSchedulingRecordParams{Key: key, Data: data})
		} else {
			saved, err = queries.ReplaceSchedulingRecord(ctx, sqlcgen.ReplaceSchedulingRecordParams{
				Key: key, Version: version, Data: data,
			})
		}
		if err == nil && saved == 0 {
			err = ErrSchedulingConflict
		}
		if err == nil && history != nil {
			err = queries.SaveFleetHistory(ctx, sqlcgen.SaveFleetHistoryParams{Version: version, Data: history})
		}
		if err != nil {
			return fmt.Errorf("save scheduling record %s version %d: %w", key, version, err)
		}
		return nil
	})
}

// FleetParts omits payloads matching the caller's cached versions.
// History version zero denotes an inline record (or an empty ledger).
func (s *Store) FleetParts(ctx context.Context, active, history int64) (int64, int64, []byte, []byte, error) {
	row, err := sqlcgen.New(s.read).
		GetFleetParts(ctx, sqlcgen.GetFleetPartsParams{ActiveVersion: active, HistoryVersion: history})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil, nil, nil
	}
	if err != nil {
		return 0, 0, nil, nil, fmt.Errorf("read fleet parts: %w", err)
	}
	return row.Version, row.HistoryVersion, row.Active, row.History, nil
}

// WriteFleetParts advances the fleet CAS and atomically replaces history when supplied.
func (s *Store) WriteFleetParts(ctx context.Context, version int64, active, history []byte) error {
	return s.saveSchedulingRecord(ctx, "fleet", version, active, history)
}
