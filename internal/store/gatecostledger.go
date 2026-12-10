package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// MeasuredDuration is the measured run time of one command of a project's gate runs: its kind, its argv, and the
// wall-clock run time in microseconds of its latest run that was not killed and has a measured run time.
type MeasuredDuration struct {
	Kind    string
	Argv    []string
	RunUsec int64
}

// MeasuredDurations returns, for each distinct kind and command of project's gate runs, the argv and run time of its
// latest run that was not killed and has a measured run time, latest by ended and then by id. A command is a run's
// CommandKey, so runs of one command in different worktrees, or at different commits, are one command. The durations
// are newest first, by the end of the run each one is, with no cap on their count.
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

// CommandSize is the size of a command of a project, as its latest measurement reads: the cost, run time and work of that
// measurement, and the machine it ran on. Measured is false when the command has no measurement, and then its cost, run
// time and work are zero.
type CommandSize struct {
	PeakBytes, CPUUsec, RunUsec, WorkUsec int64
	Measured                              bool
	Machine                               string
}

// CommandSize returns the size of the command argv of project, read from its latest measurement. A measurement is a run
// of kind capture, node check or step gate, of the same project and argv, that was not killed, that measured a cost, and
// whose machine is empty, names its host, or reported work_usec. A run that reported a machine other than its host and no
// work_usec, as a box run recorded before work_usec was kept does, is no measurement, so it gives no size. When task is
// set the measurement is the latest of that task of epic, and the latest in the project when that task has none; with no
// task it is the latest in the project. The latest is by ended and then by id. Measured is then set, with the
// measurement's cost, run_usec and work_usec, and Machine is the name of the run's machine, or its host when the machine
// is empty. With no measurement, Machine is the name of the machine the command's latest run of any outcome reported, in
// the task when the task has one, else in the project, or empty.
func (s *Store) CommandSize(ctx context.Context, project, epic, task string, argv []string) (CommandSize, error) {
	encoded, err := encodeList(argv)
	if err != nil {
		return CommandSize{}, fmt.Errorf("argv of command size in project %s: %w", project, err)
	}
	queries := sqlcgen.New(s.read)
	measured, err := queries.MeasuredCommandSize(ctx, sqlcgen.MeasuredCommandSizeParams{
		Repository: project, Argv: encoded, Epic: epic, Task: task,
	})
	if errors.Is(err, sql.ErrNoRows) && task != "" {
		measured, err = queries.MeasuredCommandSize(ctx, sqlcgen.MeasuredCommandSizeParams{
			Repository: project, Argv: encoded,
		})
	}
	if err == nil {
		return CommandSize{
			PeakBytes: measured.PeakBytes.Int64,
			CPUUsec:   measured.CpuUsec.Int64,
			RunUsec:   measured.RunUsec,
			WorkUsec:  measured.WorkUsec.Int64,
			Measured:  true,
			Machine:   measuredMachine(measured.Machine, measured.Host),
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CommandSize{}, fmt.Errorf("command size in project %s: %w", project, err)
	}
	machine, err := latestCommandMachine(ctx, queries, project, epic, task, encoded)
	if err != nil {
		return CommandSize{}, err
	}
	return CommandSize{Machine: machineName(machine)}, nil
}

// latestCommandMachine returns the machine that the latest run of the command encoded as argv in project reported, of any
// outcome: the latest in the task when task is set and has one, else the latest in the project. It returns "" when there
// is no such run, or when the run reported no machine.
func latestCommandMachine(
	ctx context.Context, queries *sqlcgen.Queries, project, epic, task, argv string,
) (string, error) {
	if task != "" {
		machine, err := queries.LatestTaskCommandMachine(ctx, sqlcgen.LatestTaskCommandMachineParams{
			Repository: project, Argv: argv, Epic: epic, Task: task,
		})
		if err == nil {
			return machine, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("latest machine of command in task %s of project %s: %w", task, project, err)
		}
	}
	machine, err := queries.LatestCommandMachine(
		ctx,
		sqlcgen.LatestCommandMachineParams{Repository: project, Argv: argv},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("latest machine of command in project %s: %w", project, err)
	}
	return machine, nil
}

// measuredMachine returns the name of a measured run's machine, or its host when the machine is empty.
func measuredMachine(machine, host string) string {
	if machine == "" {
		return host
	}
	return machineName(machine)
}

// machineName returns the name of a machine: the part of it before its first slash, so orrery-gate/64 is orrery-gate.
func machineName(machine string) string {
	name, _, _ := strings.Cut(machine, "/")
	return name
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
