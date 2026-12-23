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
// EventRetention. The marshaled health is stored as given.
func (s *Store) SaveHostHealth(ctx context.Context, host string, hostTime, received time.Time, health []byte) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		err := queries.InsertHostHealth(ctx, sqlcgen.InsertHostHealthParams{
			Host: host, HostTime: hostTime.Unix(), Received: received.Unix(), Health: health,
		})
		if err != nil {
			return fmt.Errorf("save host health: %w", err)
		}
		cutoff := received.Add(-EventRetention).Unix()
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

// HostHealthBetween returns the health messages host sent that the controller received in [from, to], oldest first. It
// reads on the store's read connection and changes nothing.
func (s *Store) HostHealthBetween(ctx context.Context, host string, from, to time.Time) ([]HostHealth, error) {
	rows, err := sqlcgen.New(s.read).ListHostHealthBetween(ctx, sqlcgen.ListHostHealthBetweenParams{
		Host: host, FromUnix: from.Unix(), ToUnix: to.Unix(),
	})
	if err != nil {
		return nil, fmt.Errorf("list health of %s from %s to %s: %w", host, from, to, err)
	}
	healths := make([]HostHealth, 0, len(rows))
	for _, row := range rows {
		healths = append(healths, hostHealthOf(row))
	}
	return healths, nil
}
