package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// GateCostRun is one run of a gate, as the ledger of gate runs keeps it: the project it belongs to, its kind, one of
// capture, node check or step gate, its argv, what the run measured, whether it was killed at its memory cap or its
// time limit, and when it ended.
type GateCostRun struct {
	Project, Kind string
	Argv          []string
	Cost          GateCost
	Killed        bool
	Ended         time.Time
}

// RecordGateCost stores run in the ledger of gate runs.
func (s *Store) RecordGateCost(ctx context.Context, run GateCostRun) error {
	argv, err := encodeList(run.Argv)
	if err != nil {
		return fmt.Errorf("argv of gate run in project %s: %w", run.Project, err)
	}
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if insertErr := queries.InsertGateCost(ctx, sqlcgen.InsertGateCostParams{
			Project: run.Project, Kind: run.Kind, Argv: argv, CpuUsec: run.Cost.CPUUsec,
			PeakBytes: run.Cost.PeakBytes, Killed: boolInt(run.Killed), Ended: run.Ended.Unix(),
		}); insertErr != nil {
			return fmt.Errorf("insert gate run in project %s: %w", run.Project, insertErr)
		}
		return nil
	})
}

// ExpectedGateCost returns the cost a gate of project, of kind, that runs argv is expected to have: the cost of the
// latest run that was not killed, latest by ended and then by id, of the same argv in the same project, of any kind.
// When there is none, it is the latest run that was not killed of the same project and kind. The bool is false when
// neither exists, so the cost is not measured.
func (s *Store) ExpectedGateCost(ctx context.Context, project, kind string, argv []string) (GateCost, bool, error) {
	encoded, err := encodeList(argv)
	if err != nil {
		return GateCost{}, false, fmt.Errorf("argv of expected gate cost in project %s: %w", project, err)
	}
	stored, err := sqlcgen.New(s.read).ExpectedGateCost(ctx, sqlcgen.ExpectedGateCostParams{
		Project: project, Argv: encoded, Kind: kind,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return GateCost{}, false, nil
	}
	if err != nil {
		return GateCost{}, false, fmt.Errorf("expected gate cost in project %s: %w", project, err)
	}
	return GateCost{CPUUsec: stored.CpuUsec, PeakBytes: stored.PeakBytes}, true, nil
}
