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

// MeasuredDuration is the measured run time of one command of a project's gate runs: its kind, its argv, and the
// wall-clock run time in microseconds of its latest run that was not killed and has a measured run time.
type MeasuredDuration struct {
	Kind    string
	Argv    []string
	RunUsec int64
}

// MeasuredDurations returns, for each distinct kind and argv of project's gate runs, the run time of its latest run that
// was not killed and has a measured run time, latest by ended and then by id. The durations are newest first, by the
// end of the run each one is, with no cap on their count.
func (s *Store) MeasuredDurations(ctx context.Context, project string) ([]MeasuredDuration, error) {
	rows, err := sqlcgen.New(s.read).MeasuredDurations(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("measured durations in project %s: %w", project, err)
	}
	durations := make([]MeasuredDuration, 0, len(rows))
	for _, row := range rows {
		argv, decodeErr := decodeList[string](row.Argv)
		if decodeErr != nil {
			return nil, fmt.Errorf("argv of measured duration in project %s: %w", project, decodeErr)
		}
		durations = append(durations, MeasuredDuration{Kind: row.Kind, Argv: argv, RunUsec: row.RunUsec})
	}
	return durations, nil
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
			PeakBytes: run.Cost.PeakBytes, RunUsec: run.RunUsec, Killed: boolInt(run.Killed),
			Ended: run.Ended.Unix(),
		}); insertErr != nil {
			return fmt.Errorf("insert gate run in project %s: %w", run.Project, insertErr)
		}
		return nil
	})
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
		Project: project, Argv: encoded, Kind: kind,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return GateCost{}, 0, false, nil
	}
	if err != nil {
		return GateCost{}, 0, false, fmt.Errorf("expected gate cost in project %s: %w", project, err)
	}
	return GateCost{CPUUsec: stored.CpuUsec, PeakBytes: stored.PeakBytes}, stored.RunUsec, true, nil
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
