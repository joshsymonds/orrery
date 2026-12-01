package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// HostReport is the last heartbeat a host reported. Host is the orrery name of the host, Heard the time the controller
// last heard from it, and Heartbeat the marshaled orrery.fleet.v1.Heartbeat it sent.
type HostReport struct {
	Host      string
	Heard     time.Time
	Heartbeat []byte
}

// SaveHostReport stores heartbeat as the last heartbeat of host, heard at heard, replacing the one stored before. The
// marshaled heartbeat is stored as given.
func (s *Store) SaveHostReport(ctx context.Context, host string, heard time.Time, heartbeat []byte) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		err := queries.UpsertHostReport(ctx, sqlcgen.UpsertHostReportParams{
			Host: host, Heard: heard.Unix(), Heartbeat: heartbeat,
		})
		if err != nil {
			return fmt.Errorf("save host report: %w", err)
		}
		return nil
	})
}

// HostReport returns the last heartbeat stored for host. The bool is false, with no error, when host has never
// reported.
func (s *Store) HostReport(ctx context.Context, host string) (HostReport, bool, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HostReport{}, false, fmt.Errorf("begin host report read: %w", err)
	}
	row, getErr := sqlcgen.New(tx).GetHostReport(ctx, host)
	if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
		return HostReport{}, false, errors.Join(getErr, tx.Rollback())
	}
	if err = tx.Commit(); err != nil {
		return HostReport{}, false, fmt.Errorf("end host report read: %w", err)
	}
	if errors.Is(getErr, sql.ErrNoRows) {
		return HostReport{}, false, nil
	}
	return hostReportOf(row), true, nil
}

// HostReports returns the last heartbeat stored for every host, in host order. It reads on the store's read connection
// and returns an error that matches ErrUnavailable when the store file is missing or the database is busy.
func (r *Reader) HostReports(ctx context.Context) ([]HostReport, error) {
	var reports []HostReport
	err := r.readEngine(ctx, func(queries *sqlcgen.Queries) error {
		rows, readErr := queries.ListHostReports(ctx)
		if readErr != nil {
			return fmt.Errorf("list host reports: %w", readErr)
		}
		reports = make([]HostReport, 0, len(rows))
		for _, row := range rows {
			reports = append(reports, hostReportOf(row))
		}
		return nil
	})
	return reports, err
}

// hostReportOf returns the HostReport of one host_reports row.
func hostReportOf(row sqlcgen.HostReport) HostReport {
	return HostReport{Host: row.Host, Heard: time.Unix(row.Heard, 0), Heartbeat: row.Heartbeat}
}
