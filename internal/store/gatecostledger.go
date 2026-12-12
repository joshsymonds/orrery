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

// commandSizeRuns is how many of a command's newest measured runs that recorded a held time size it.
const commandSizeRuns = 10

// CommandSize is the size of a command of a project, as its newest measured runs read: the largest peak memory of
// them, the largest peak video memory, the cores of the run that kept the most cores busy, with that run's CPU time,
// run time and work, each less the time that run was held, and its GPUs, and the machine and instance the command's
// newest run of any outcome ran on. Measured is false when the command has no run that sizes it, and then its peak,
// video memory, CPU time, run time, work and GPUs are zero. When Measured is true, Machine is that run's machine, or
// its host when the machine is empty; when Measured is false, Machine is the name of that run's machine only, with no
// host, so it is empty when the run's machine is empty. Instance is the machine_instance of that newest run, empty
// when it reported none.
type CommandSize struct {
	PeakBytes, CPUUsec, RunUsec, WorkUsec int64
	Measured                              bool
	Machine                               string
	GPU                                   float64
	VRAMBytes                             int64
	Instance                              string
}

// CommandSize returns the size of the command argv of project. Its measured runs are the runs of kind capture, node
// check or step gate, of the same project and argv, that were not killed, that measured a cost and a held time, and
// whose machine is empty, names their host, or reported work_usec. The loads a run recorded are not read. When task is
// set the runs are of that task of epic, and when that task has no run that sizes the command the runs are of the
// project. The newest 10 measured runs, by ended and then by id, are considered, and each that sizes the command
// counts. A run's time is its work_usec when set, else its run_usec: a run whose held time is at least that time sizes
// nothing, and a run whose time is zero, unmeasured, is held for none of it. Each sizing run's RunUsec and WorkUsec are
// taken less its held time, so its cores are its CPU time over the time it was free to work. PeakBytes is the largest
// peak_bytes of the sizing runs, VRAMBytes the largest peak_vram_bytes, and CPUUsec, RunUsec, WorkUsec and GPU are
// those of the run with the largest cores, as grants.Expectation.Cores computes them, and its gpu. A run that recorded
// no gpu or peak_vram_bytes reads as zero of it. The first such run wins a tie, so the newest of equal cores is kept.
// Measured is then set, and Machine is the machine the command's newest run of any outcome ran on, in the task when the
// task has any run, else in the project: that run's machine, or its host when that run's machine is empty. A command
// none of whose runs sizes it is unmeasured, and its Machine is only the name of that run's machine, the part of it
// before its first slash, and is empty when that run's machine is empty: it never takes the host. Instance is the
// machine_instance of that same newest run, measured or not. A command that never ran has an empty Machine and
// Instance.
func (s *Store) CommandSize(ctx context.Context, project, epic, task string, argv []string) (CommandSize, error) {
	encoded, err := encodeList(argv)
	if err != nil {
		return CommandSize{}, fmt.Errorf("argv of command size in project %s: %w", project, err)
	}
	queries := sqlcgen.New(s.read)
	runs, err := queries.MeasuredCommandSize(ctx, sqlcgen.MeasuredCommandSizeParams{
		Repository: project, Argv: encoded, Epic: epic, Task: task, MaxRuns: commandSizeRuns,
	})
	if err != nil {
		return CommandSize{}, fmt.Errorf("command size in project %s: %w", project, err)
	}
	size, sized := sizeOfRuns(runs)
	if !sized && task != "" {
		runs, err = queries.MeasuredCommandSize(ctx, sqlcgen.MeasuredCommandSizeParams{
			Repository: project, Argv: encoded, MaxRuns: commandSizeRuns,
		})
		if err != nil {
			return CommandSize{}, fmt.Errorf("command size in project %s: %w", project, err)
		}
		size, sized = sizeOfRuns(runs)
	}
	machine, host, instance, err := latestCommandMachine(ctx, queries, project, epic, task, encoded)
	if err != nil {
		return CommandSize{}, err
	}
	if !sized {
		return CommandSize{Machine: machineName(machine), Instance: instance}, nil
	}
	size.Measured, size.Machine, size.Instance = true, runMachine(machine, host), instance
	return size, nil
}

// sizeOfRuns returns the size the measured runs of a command give, newest first, and true, or false when none of them
// sizes it: a run that held its whole time sizes nothing. A run whose time is zero, its time not measured, is held for
// none of it, so it sizes as it always did. The size is as CommandSize documents it, without its machine and instance,
// which are not read from the runs.
func sizeOfRuns(runs []sqlcgen.MeasuredCommandSizeRow) (CommandSize, bool) {
	var size CommandSize
	sized := false
	bestCores := -1.0
	for _, run := range runs {
		held := run.HeldUsec.Int64
		elapsed := run.RunUsec
		if run.WorkUsec.Valid {
			elapsed = run.WorkUsec.Int64
		}
		if elapsed > 0 && held >= elapsed {
			continue
		}
		sized = true
		cpu, runFree, workFree := run.CpuUsec.Int64, run.RunUsec-held, int64(0)
		if run.WorkUsec.Valid {
			workFree = run.WorkUsec.Int64 - held
		}
		size.PeakBytes = max(size.PeakBytes, run.PeakBytes.Int64)
		size.VRAMBytes = max(size.VRAMBytes, run.PeakVramBytes.Int64)
		if cores := runCores(cpu, runFree, workFree); cores > bestCores {
			bestCores = cores
			size.CPUUsec, size.RunUsec, size.WorkUsec = cpu, runFree, workFree
			size.GPU = run.Gpu.Float64
		}
	}
	return size, sized
}

// runCores returns the cores a measured run kept busy: its CPU time over its work when work is set, else over its run
// time when that is set, else zero. It is grants.Expectation.Cores, which this package cannot call.
func runCores(cpu, run, work int64) float64 {
	switch {
	case work > 0:
		return float64(cpu) / float64(work)
	case run > 0:
		return float64(cpu) / float64(run)
	default:
		return 0
	}
}

// latestCommandMachine returns the machine, host and machine_instance of the latest run of the command encoded as argv
// in project, of any outcome: the latest in the task when task is set and has one, else the latest in the project. The
// machine is that run's machine column as recorded, which is empty for a local run, and the host is its host. All three
// are "" when there is no such run. The caller decides whether the host stands in for an empty machine (see
// runMachine).
func latestCommandMachine(
	ctx context.Context, queries *sqlcgen.Queries, project, epic, task, argv string,
) (machine, host, instance string, err error) {
	if task != "" {
		latest, taskErr := queries.LatestTaskCommandMachine(ctx, sqlcgen.LatestTaskCommandMachineParams{
			Repository: project, Argv: argv, Epic: epic, Task: task,
		})
		if taskErr == nil {
			return latest.Machine, latest.Host, latest.MachineInstance, nil
		}
		if !errors.Is(taskErr, sql.ErrNoRows) {
			return "", "", "", fmt.Errorf(
				"latest machine of command in task %s of project %s: %w", task, project, taskErr,
			)
		}
	}
	latest, err := queries.LatestCommandMachine(
		ctx,
		sqlcgen.LatestCommandMachineParams{Repository: project, Argv: argv},
	)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", fmt.Errorf("latest machine of command in project %s: %w", project, err)
	}
	return latest.Machine, latest.Host, latest.MachineInstance, nil
}

// runMachine returns the name of a run's machine, or its host when the machine is empty.
func runMachine(machine, host string) string {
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
