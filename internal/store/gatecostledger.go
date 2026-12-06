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
// capture, node check or step gate, its argv, what the run measured, its wall-clock run time in microseconds, whether it
// was killed at its memory cap or its time limit, and when it ended. RunUsec is zero when the run time was not measured.
type GateCostRun struct {
	Project, Kind string
	Argv          []string
	Cost          GateCost
	RunUsec       int64
	Killed        bool
	Ended         time.Time
}

// RecordGateCost stores run in the ledger of gate runs, as a process run of its project's repository.
func (s *Store) RecordGateCost(ctx context.Context, run GateCostRun) error {
	killed := run.Killed
	cost := run.Cost
	if _, err := s.RecordProcessRun(ctx, ProcessRun{
		Kind: run.Kind, Repository: run.Project, Argv: run.Argv, Cost: &cost, RunUsec: run.RunUsec, Killed: &killed,
		Ended: run.Ended,
	}); err != nil {
		return fmt.Errorf("record gate run in project %s: %w", run.Project, err)
	}
	return nil
}

// ExpectedGateCost returns the cost and the wall-clock run time in microseconds a gate of project, of kind, that runs
// argv is expected to have: the cost and run time of the latest run that was not killed, latest by ended and then by id,
// of the same argv in the same project, of any kind. When there is none, they are those of the latest run that was not
// killed of the same project and kind. The bool is false when neither exists, so the cost is not measured. A run stored
// before its run time was measured has a run time of zero, which is unmeasured run time.
func (s *Store) ExpectedGateCost(
	ctx context.Context, project, kind string, argv []string,
) (cost GateCost, runUsec int64, ok bool, err error) {
	encoded, err := encodeList(argv)
	if err != nil {
		return GateCost{}, 0, false, fmt.Errorf("argv of expected gate cost in project %s: %w", project, err)
	}
	stored, err := sqlcgen.New(s.read).ExpectedGateCost(ctx, sqlcgen.ExpectedGateCostParams{
		Repository: project, Argv: encoded, Kind: kind,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return GateCost{}, 0, false, nil
	}
	if err != nil {
		return GateCost{}, 0, false, fmt.Errorf("expected gate cost in project %s: %w", project, err)
	}
	return GateCost{CPUUsec: stored.CpuUsec.Int64, PeakBytes: stored.PeakBytes.Int64}, stored.RunUsec, true, nil
}

// GrantGranted returns when the live grant with id was granted, which is where a gate re-adopted under that grant
// measures its run time from. The grant's start is stored at whole-second precision (GrantRow.Granted). An id that is
// not a live grant is an error.
func (s *Store) GrantGranted(ctx context.Context, id string) (time.Time, error) {
	grants, err := s.Grants(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("read grant %s: %w", id, err)
	}
	for _, grant := range grants {
		if grant.ID == id {
			return grant.Granted, nil
		}
	}
	return time.Time{}, fmt.Errorf("grant %s is not live", id)
}
