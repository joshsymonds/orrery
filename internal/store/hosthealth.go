package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// HostHealth is one health message a host sent. ID numbers it in the order the controller stored it, Host is the orrery
// name of the host, HostTime the host's own clock when it built the message, and Received the controller's clock when
// it stored it. Health is the marshaled orrery.fleet.v1.Health the host sent.
type HostHealth struct {
	ID       int64
	Host     string
	HostTime time.Time
	Received time.Time
	Health   []byte
}

// SaveHostHealth stores health as a new health message of host, sent at hostTime by the host's clock and received at
// received by the controller's. In the same write it prunes every host's rows received before received minus
// EventRetention. The controller binds the sample to the authenticated host and stamps its receipt.
func (s *Store) SaveHostHealth(ctx context.Context, host string, hostTime, received time.Time, health []byte) error {
	stamped, sample, stampErr := nodeSample(host, received, health)
	if stampErr != nil {
		return stampErr
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		err := queries.InsertHostHealth(ctx, sqlcgen.InsertHostHealthParams{
			Host: host, HostTime: hostTime.Unix(), Received: received.Unix(), Health: stamped,
		})
		if err != nil {
			return fmt.Errorf("save host health: %w", err)
		}
		if sample != nil {
			row, readErr := queries.GetNewestHostHealth(ctx, host)
			if readErr != nil {
				return fmt.Errorf("find inserted node health: %w", readErr)
			}
			if sampleErr := insertSample(ctx, queries, sample, &row.ID); sampleErr != nil {
				return sampleErr
			}
		}
		// The writer need not enforce ON DELETE CASCADE. Remove linked indexes while the health IDs still exist.
		cutoff := received.Add(-EventRetention).Unix()
		if err = queries.PruneHostHealthSamples(ctx, cutoff); err != nil {
			return fmt.Errorf("prune host health samples: %w", err)
		}
		if err = queries.PruneHostHealth(ctx, cutoff); err != nil {
			return fmt.Errorf("prune host health: %w", err)
		}
		return nil
	})
}

// NewestHostHealth returns the newest health message stored for host, the one with the highest ID. The bool is false,
// with no error, when host has none.
func (s *Store) NewestHostHealth(ctx context.Context, host string) (HostHealth, bool, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HostHealth{}, false, fmt.Errorf("begin host health read: %w", err)
	}
	row, getErr := sqlcgen.New(tx).GetNewestHostHealth(ctx, host)
	if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
		return HostHealth{}, false, errors.Join(getErr, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return HostHealth{}, false, fmt.Errorf("end host health read: %w", err)
	}
	if errors.Is(getErr, sql.ErrNoRows) {
		return HostHealth{}, false, nil
	}
	return hostHealthOf(row), true, nil
}

// NewestHostHealths returns the newest health message stored for every host, one to each host, in host order. It reads
// on the store's read connection and returns an error that matches ErrUnavailable when the store file is missing or the
// database is busy, as HostReports does.
func (r *Reader) NewestHostHealths(ctx context.Context) ([]HostHealth, error) {
	var inbox []HostHealth
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		rows, readErr := queries.ListNewestHostHealth(ctx)
		if readErr != nil {
			return fmt.Errorf("list newest host health: %w", readErr)
		}
		inbox = make([]HostHealth, 0, len(rows))
		for _, row := range rows {
			inbox = append(inbox, hostHealthOf(row))
		}
		return nil
	})
	return inbox, err
}

// hostHealthOf returns the HostHealth of one host_health row.
func hostHealthOf(row sqlcgen.HostHealth) HostHealth {
	return HostHealth{
		ID: row.ID, Host: row.Host, HostTime: time.Unix(row.HostTime, 0), Received: time.Unix(row.Received, 0),
		Health: row.Health,
	}
}
