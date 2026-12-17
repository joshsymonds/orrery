package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The kinds a process run is recorded as: a step's gate, a node's check, a capture, a release step, an implementer's
// command and a command run's command.
const (
	ProcessRunStepGate           = "step gate"
	ProcessRunNodeCheck          = "node check"
	ProcessRunCapture            = "capture"
	ProcessRunReleaseStep        = "release step"
	ProcessRunImplementerCommand = "implementer command"
	ProcessRunCommand            = "command"
)

// The outcomes a test a process run ran can have.
const (
	TestPassed  = "pass"
	TestFailed  = "fail"
	TestSkipped = "skip"
)

// ErrProcessRunNotFound is returned when no process run has the id asked for.
var ErrProcessRunNotFound = errors.New("process run not found")

// ProcessRun is one finite process run as the store keeps it. A nil pointer means the run's kind lacks the value or it
// was not measured. Started and Ended are zero when not known.
type ProcessRun struct {
	// Execution preserves presence and process attribution independently of legacy paired cost columns.
	Execution *fleetv1.FleetReadings

	// ID is the run's id, set by RecordProcessRun.
	ID int64
	// Kind is one of the ProcessRun kinds.
	Kind string
	// Repository, Epic, Task, Step and Gate name what the run belongs to; each is empty when it belongs to none.
	Repository string
	Epic       string
	Task       string
	Step       string
	Gate       string
	// Round is the round of the step the run belongs to.
	Round int
	// Host is the engine host that ran the run.
	Host string
	// Argv is the argv the run executed; empty for a run with no argv, which has Command instead.
	Argv []string
	// Command is the command text of a run with no argv.
	Command string
	// CommandKey is the key of the run's command in its workspace, set by the store on record and read back. It is
	// CommandKey of Argv and Workspace.
	CommandKey string
	// Workspace and Revision are where the run ran and the revision it ran on.
	Workspace string
	Revision  string
	// Started and Ended are when the run started and ended.
	Started time.Time
	Ended   time.Time
	// QueuedAt and GrantedAt are when the run was queued for a machine and when it was granted one; zero when not known.
	QueuedAt  time.Time
	GrantedAt time.Time
	// RunUsec is how long the run took, in microseconds.
	RunUsec int64
	// WorkUsec is the work the run did, in microseconds; zero when not reported.
	WorkUsec int64
	// Exit is the run's exit code; Killed is whether the run was killed.
	Exit   *int
	Killed *bool
	// Cost is what the run cost its host's scope: CPU time and peak memory.
	Cost *GateCost
	// HostLoadStart and HostLoadEnd are the engine host's one-minute load, as a percent of its CPUs, at the start and at
	// the end of the run.
	HostLoadStart *float64
	HostLoadEnd   *float64
	// Machine and MachineInstance name the machine the run ran on, as the run reported it.
	Machine         string
	MachineInstance string
	// MachineCPUs and MachineMemBytes are the size of that machine as the run reported it: its CPUs and its memory. They
	// are not kept with the run; RecordProcessRun keeps them in the fleet's machines instead. Zero when not reported.
	MachineCPUs     int
	MachineMemBytes int64
	// Runner is the runner the run went through, empty for the requesting host. GPU is the GPUs the run kept busy and
	// PeakVRAMBytes its peak video memory, nil when not measured. MachineGPUs and MachineVRAMBytes are the GPUs and video
	// memory of its machine as the run reported them; RecordProcessRun keeps them in the fleet host the run ran on, and
	// they are not kept with the run.
	Runner           string
	GPU              *float64
	PeakVRAMBytes    *int64
	MachineGPUs      int
	MachineVRAMBytes int64
	// MachineLoadStart and MachineLoadEnd are the machine's one-minute load, as a percent of its CPUs, at the start and
	// at the end of the run, as the run reported it.
	MachineLoadStart *float64
	MachineLoadEnd   *float64
	// Output is where the run's output is kept.
	Output string
	// Grant is the id of the grant the run ran under, empty when none.
	Grant string
	// LongestStallUsec is the longest stall the run measured, and HeldUsec the time it held its grant, both in
	// microseconds; each is nil when not measured.
	LongestStallUsec *int64
	HeldUsec         *int64
	// StopChoice is the choice of the ruling that stopped the run's attempt: rerun, move or stop, empty for an attempt
	// that ended on its own. StopReason is the reason that ruling gave, empty when none was given.
	StopChoice string
	StopReason string
	// NoOutput is whether the stopped attempt's holder left no exit record, so no output was kept.
	NoOutput bool
	// KeyLines are the key lines of the run's output, as the run kept them.
	KeyLines []string
	// Stdout is the newest output the run kept on its stdout.
	Stdout string
	// Stderr is the newest output the run kept on its stderr.
	Stderr string
	// LastRuling is the last ruling made on the run's grant while the run ran, nil when none. Only CommandRuns fills it;
	// RecordProcessRun and ProcessRun leave it nil.
	LastRuling *RunRuling
}

// ProcessRunTest is one test a process run ran, as its report named it. Outcome is TestPassed, TestFailed or
// TestSkipped.
type ProcessRunTest struct {
	Name     string
	Package  string
	Duration time.Duration
	Outcome  string
}

// RecordedRun is a process run with the tests it ran, longest first.
type RecordedRun struct {
	Run   ProcessRun
	Tests []ProcessRunTest
}

// GateHistoryQuery selects the history of one gate: the runs of a repository's gates with one command key, outside one
// epic, on one machine.
type GateHistoryQuery struct {
	Repository, CommandKey, Epic, Machine string
	Limit                                 int
}

// commitID matches a commit id: 40 hex digits standing alone, not part of a longer word.
var commitID = regexp.MustCompile(`\b[0-9a-fA-F]{40}\b`)

// CommandKey returns the key a run's command is grouped by in its workspace. The command's elements are joined by single
// spaces, runs of white space made one space and the ends trimmed; each occurrence of a non-empty workspace becomes
// <workspace>, and each standalone commit id, 40 hex digits, becomes <commit>. The same command in the same workspace
// has the same key, and two different commands have different keys.
func CommandKey(command []string, workspace string) string {
	key := strings.Join(strings.Fields(strings.Join(command, " ")), " ")
	if ws := strings.Join(strings.Fields(workspace), " "); ws != "" {
		key = strings.ReplaceAll(key, ws, "<workspace>")
	}
	return commitID.ReplaceAllString(key, "<commit>")
}

// RecordProcessRun records a finite process run and returns its id. It sets the run's CommandKey from Argv and Workspace,
// or from Command when Argv is empty, and ignores any CommandKey the caller set. The run's kind, host and times are kept
// as given, and so are its stop, its no-output flag, its key lines and its stdout and stderr. In the same write it
// records the size of the run's machine in the fleet's machines when the run reported both its CPUs and its memory (see
// recordFleetMachine), and the size of its fleet host when the run names one and reported the same (see
// recordFleetHostSize). Once the write commits, the hook OnProcessRunRecorded sets is called with
// the run as recorded. The run's grant, longest stall and held time are kept as given.
func (s *Store) RecordProcessRun(ctx context.Context, run ProcessRun) (int64, error) {
	argv, err := encodeList(run.Argv)
	if err != nil {
		return 0, fmt.Errorf("argv of %s process run in %s: %w", run.Kind, run.Repository, err)
	}
	keyLines, err := encodeList(run.KeyLines)
	if err != nil {
		return 0, fmt.Errorf("key lines of %s process run in %s: %w", run.Kind, run.Repository, err)
	}
	command := run.Argv
	if len(command) == 0 {
		command = []string{run.Command}
	}
	key := CommandKey(command, run.Workspace)
	cpu, peak := costColumns(run.Cost)
	var id int64
	err = s.write(ctx, func(queries *sqlcgen.Queries) error {
		var insertErr error
		id, insertErr = queries.InsertProcessRun(ctx, sqlcgen.InsertProcessRunParams{
			Kind: run.Kind, Repository: run.Repository, Epic: run.Epic, Task: run.Task, Step: run.Step, Gate: run.Gate,
			Round: int64(run.Round), Host: run.Host, Argv: argv, Command: run.Command,
			CommandKey: key, Workspace: run.Workspace, Revision: run.Revision,
			Started: unixMilli(run.Started), Ended: unixMilli(run.Ended), RunUsec: run.RunUsec,
			Exit: intColumn(run.Exit), Killed: killedColumn(run.Killed), CpuUsec: cpu, PeakBytes: peak,
			HostLoadStart: floatColumn(run.HostLoadStart), HostLoadEnd: floatColumn(run.HostLoadEnd),
			Machine: run.Machine, MachineInstance: run.MachineInstance,
			MachineLoadStart: floatColumn(run.MachineLoadStart), MachineLoadEnd: floatColumn(run.MachineLoadEnd),
			Output:   run.Output,
			QueuedAt: unixMilli(run.QueuedAt), GrantedAt: unixMilli(run.GrantedAt), WorkUsec: workColumn(run.WorkUsec),
			Runner: run.Runner, Gpu: floatColumn(run.GPU), PeakVramBytes: vramColumn(run.PeakVRAMBytes),
			Grant: run.Grant, LongestStallUsec: usecColumn(run.LongestStallUsec), HeldUsec: usecColumn(run.HeldUsec),
			StopChoice: run.StopChoice, StopReason: run.StopReason, NoOutput: boolInt(run.NoOutput), KeyLines: keyLines,
			Stdout: displayText(run.Stdout), Stderr: displayText(run.Stderr),
		})
		if insertErr != nil {
			return fmt.Errorf("insert %s process run in %s: %w", run.Kind, run.Repository, insertErr)
		}
		if run.Execution != nil {
			if saveErr := saveExecution(ctx, queries, id, run); saveErr != nil {
				return saveErr
			}
		}
		if machineErr := recordFleetMachine(ctx, queries, run); machineErr != nil {
			return machineErr
		}
		return recordFleetHostSize(ctx, queries, run)
	})
	if err != nil {
		return 0, err
	}
	recorded := run
	recorded.ID, recorded.CommandKey = id, key
	if fn := s.processRunRecorded.Load(); fn != nil {
		(*fn)(recorded)
	}
	return id, nil
}

// RecordProcessRunTests records the tests a process run ran, for the run with the id given. The tests are kept in the
// order given. It returns ErrProcessRunNotFound when no run has the id, and then records none of them.
func (s *Store) RecordProcessRunTests(ctx context.Context, run int64, tests []ProcessRunTest) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := queries.GetProcessRun(ctx, run); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("tests of process run %d: %w", run, ErrProcessRunNotFound)
			}
			return fmt.Errorf("read process run %d: %w", run, err)
		}
		for _, test := range tests {
			if err := queries.InsertProcessRunTest(ctx, sqlcgen.InsertProcessRunTestParams{
				Run: run, Name: test.Name, Package: test.Package, DurationUsec: test.Duration.Microseconds(),
				Outcome: test.Outcome,
			}); err != nil {
				return fmt.Errorf("insert test %s of process run %d: %w", test.Name, run, err)
			}
		}
		return nil
	})
}

// ProcessRuns returns the process runs of a repository, newest first, or of every repository's when repository is
// empty.
func (s *Store) ProcessRuns(ctx context.Context, repository string) ([]ProcessRun, error) {
	queries := sqlcgen.New(s.read)
	rows, err := queries.ListProcessRuns(ctx, repository)
	if err != nil {
		return nil, fmt.Errorf("list process runs of %q: %w", repository, err)
	}
	runs := make([]ProcessRun, 0, len(rows))
	for _, row := range rows {
		run, readErr := processRunOf(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// ProcessRun returns the process run with the id given and the tests it ran, longest first. It returns
// ErrProcessRunNotFound when no run has the id.
func (s *Store) ProcessRun(ctx context.Context, id int64) (ProcessRun, []ProcessRunTest, error) {
	queries := sqlcgen.New(s.read)
	row, err := queries.GetProcessRun(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ProcessRun{}, nil, ErrProcessRunNotFound
	}
	if err != nil {
		return ProcessRun{}, nil, fmt.Errorf("read process run %d: %w", id, err)
	}
	run, err := processRunOf(ctx, queries, row)
	if err != nil {
		return ProcessRun{}, nil, err
	}
	tests, err := processRunTests(ctx, queries, id)
	if err != nil {
		return ProcessRun{}, nil, err
	}
	return run, tests, nil
}

// processRunTests returns the tests the process run with the id given ran, longest first, as queries read them.
func processRunTests(ctx context.Context, queries *sqlcgen.Queries, id int64) ([]ProcessRunTest, error) {
	rows, err := queries.ListProcessRunTests(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list tests of process run %d: %w", id, err)
	}
	tests := make([]ProcessRunTest, 0, len(rows))
	for _, test := range rows {
		tests = append(tests, ProcessRunTest{
			Name: test.Name, Package: test.Package, Duration: time.Duration(test.DurationUsec) * time.Microsecond,
			Outcome: test.Outcome,
		})
	}
	return tests, nil
}

// recordedRunOf reads a process_runs row with the tests it ran, as queries read them.
func recordedRunOf(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.ProcessRun) (RecordedRun, error) {
	run, err := processRunOf(ctx, queries, row)
	if err != nil {
		return RecordedRun{}, err
	}
	tests, err := processRunTests(ctx, queries, row.ID)
	if err != nil {
		return RecordedRun{}, err
	}
	return RecordedRun{Run: run, Tests: tests}, nil
}

// GateHistory returns the runs of kind step gate or node check in q.Repository that exited 0 and were not killed, whose
// command key is q.CommandKey, whose epic is not q.Epic, and whose machine (its reported machine, else its host) is
// q.Machine, newest first by end, at most q.Limit, each with its tests.
func (s *Store) GateHistory(ctx context.Context, query GateHistoryQuery) ([]RecordedRun, error) {
	queries := sqlcgen.New(s.read)
	rows, err := queries.GateHistory(ctx, sqlcgen.GateHistoryParams{
		Repository: query.Repository, Epic: query.Epic, CommandKey: query.CommandKey, Machine: query.Machine,
		MaxRuns: int64(query.Limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list gate history of %q in %q: %w", query.CommandKey, query.Repository, err)
	}
	history := make([]RecordedRun, 0, len(rows))
	for _, row := range rows {
		run, readErr := recordedRunOf(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		history = append(history, run)
	}
	return history, nil
}

// CheckRun returns the process run that the node check with id check entered, which is the run whose output is
// "node check <id>" (internal/enginehost/nodecheck.go:458-460 sets that output), the newest when there are several, with
// its tests. It returns false when there is none.
func (s *Store) CheckRun(ctx context.Context, check string) (RecordedRun, bool, error) {
	queries := sqlcgen.New(s.read)
	var sample string
	err := s.read.QueryRowContext(ctx, "SELECT sample FROM epic_node_checks WHERE id=$1 AND state='ended'", check).
		Scan(&sample)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RecordedRun{}, false, fmt.Errorf("read check sample: %w", err)
	}
	if sample != "" {
		check = sample
	}
	row, err := queries.GetCheckRun(ctx, "node check "+check)
	if errors.Is(err, sql.ErrNoRows) {
		return RecordedRun{}, false, nil
	}
	if err != nil {
		return RecordedRun{}, false, fmt.Errorf("read run of node check %s: %w", check, err)
	}
	run, err := recordedRunOf(ctx, queries, row)
	if err != nil {
		return RecordedRun{}, false, err
	}
	return run, true, nil
}

// normalRunSample is how many of the newest passing runs NormalRunTime takes its median from.
const normalRunSample = 30

// middlePair is how many middle values a median of an even count is the mean of: a pair. It is also the divisor that
// tells an even count from an odd one.
const middlePair = 2

// NormalRunTime returns the normal run time of the runs of kind that share commandKey in repository and ran on machine:
// the median of the run times of the newest normalRunSample of them that passed, with exit 0, were not killed and have
// a measured run time. The count is how many runs that median is read from. With an even count the median is the mean
// of the two middle run times. It returns zero and zero when no such run is recorded.
func (s *Store) NormalRunTime(
	ctx context.Context, repository, kind, commandKey, machine string,
) (time.Duration, int, error) {
	usecs, err := sqlcgen.New(s.read).NewestPassingRunTimes(ctx, sqlcgen.NewestPassingRunTimesParams{
		Repository: repository, Kind: kind, CommandKey: commandKey, Machine: machine, Count: normalRunSample,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("passing run times of %q in %s on %s: %w", commandKey, repository, machine, err)
	}
	count := len(usecs)
	if count == 0 {
		return 0, 0, nil
	}
	slices.Sort(usecs)
	middle := count / middlePair
	if count%middlePair == 1 {
		return time.Duration(usecs[middle]) * time.Microsecond, count, nil
	}
	return time.Duration(usecs[middle-1]+usecs[middle]) * time.Microsecond / middlePair, count, nil
}

// StoppedRun returns the newest process run recorded under grant whose stop choice is stop, and whether one is. Newest
// is the latest ended, or started when it has not ended, with the higher id first when those are equal. It returns
// false, and no error, when no such run is recorded under grant.
func (s *Store) StoppedRun(ctx context.Context, grant string) (ProcessRun, bool, error) {
	queries := sqlcgen.New(s.read)
	row, err := queries.GetStoppedRun(ctx, grant)
	if errors.Is(err, sql.ErrNoRows) {
		return ProcessRun{}, false, nil
	}
	if err != nil {
		return ProcessRun{}, false, fmt.Errorf("read stopped process run of grant %s: %w", grant, err)
	}
	run, err := processRunOf(ctx, queries, row)
	if err != nil {
		return ProcessRun{}, false, err
	}
	return run, true, nil
}

// CommandRuns returns at most limit process runs of repository whose command key is commandKey, of any kind, newest
// first. A limit of zero or less returns no runs. Each run's LastRuling is the last ruling made on its grant while it ran
// (see lastRunRulingOf), nil when there is none.
func (s *Store) CommandRuns(ctx context.Context, repository, commandKey string, limit int) ([]ProcessRun, error) {
	if limit <= 0 {
		return nil, nil
	}
	queries := sqlcgen.New(s.read)
	rows, err := queries.ListCommandRuns(ctx, sqlcgen.ListCommandRunsParams{
		Repository: repository, CommandKey: commandKey, Count: int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list runs of %q in %s: %w", commandKey, repository, err)
	}
	runs := make([]ProcessRun, 0, len(rows))
	for _, row := range rows {
		run, readErr := processRunOf(ctx, queries, row)
		if readErr != nil {
			return nil, readErr
		}
		ruling, ruled, rulingErr := lastRunRulingOf(ctx, queries, run)
		if rulingErr != nil {
			return nil, rulingErr
		}
		if ruled {
			run.LastRuling = &ruling
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// processRunOf reads a process_runs row as a ProcessRun. An argv stored as [] reads as nil, and a NULL column as nil or
// the zero value, never as an invented one.
func processRunOf(ctx context.Context, queries *sqlcgen.Queries, row sqlcgen.ProcessRun) (ProcessRun, error) {
	argv, err := decodeList[string](row.Argv)
	if err != nil {
		return ProcessRun{}, fmt.Errorf("argv of process run %d: %w", row.ID, err)
	}
	keyLines, err := decodeList[string](row.KeyLines)
	if err != nil {
		return ProcessRun{}, fmt.Errorf("key lines of process run %d: %w", row.ID, err)
	}
	var execution *fleetv1.FleetReadings
	err = loadExecution(ctx, queries, row.ID, &execution)
	if err != nil {
		return ProcessRun{}, err
	}
	return ProcessRun{
		Execution: execution,
		ID:        row.ID, Kind: row.Kind, Repository: row.Repository, Epic: row.Epic, Task: row.Task, Step: row.Step,
		Gate: row.Gate, Round: int(row.Round), Host: row.Host, Argv: argv, Command: row.Command,
		CommandKey: row.CommandKey, Workspace: row.Workspace, Revision: row.Revision,
		Started: timeOfMilli(row.Started), Ended: timeOfMilli(row.Ended),
		QueuedAt: timeOfMilli(row.QueuedAt), GrantedAt: timeOfMilli(row.GrantedAt),
		RunUsec: row.RunUsec, WorkUsec: row.WorkUsec.Int64,
		Exit: intOfColumn(row.Exit), Killed: killedOfColumn(row.Killed), Cost: costOf(row.CpuUsec, row.PeakBytes),
		HostLoadStart: floatOfColumn(row.HostLoadStart), HostLoadEnd: floatOfColumn(row.HostLoadEnd),
		Machine: row.Machine, MachineInstance: row.MachineInstance,
		MachineLoadStart: floatOfColumn(row.MachineLoadStart), MachineLoadEnd: floatOfColumn(row.MachineLoadEnd),
		Runner: row.Runner, GPU: floatOfColumn(row.Gpu), PeakVRAMBytes: vramOfColumn(row.PeakVramBytes),
		Output: row.Output, Grant: row.Grant, LongestStallUsec: usecOfColumn(row.LongestStallUsec),
		HeldUsec: usecOfColumn(row.HeldUsec), StopChoice: row.StopChoice, StopReason: row.StopReason,
		NoOutput: row.NoOutput != 0, KeyLines: keyLines, Stdout: row.Stdout, Stderr: row.Stderr,
	}, nil
}

// unixMilli returns t in unix milliseconds, or NULL for the zero time, which is not known.
func unixMilli(t time.Time) sql.NullInt64 {
	if t.IsZero() {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: true}
}

// timeOfMilli returns the time a unix-millisecond column holds, or the zero time when it is NULL.
func timeOfMilli(ms sql.NullInt64) time.Time {
	if !ms.Valid {
		return time.Time{}
	}
	return time.UnixMilli(ms.Int64)
}

// workColumn returns the column holding usec, or NULL when usec is zero, which means the work was not reported.
func workColumn(usec int64) sql.NullInt64 {
	if usec == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: usec, Valid: true}
}

// intColumn returns the column holding v, or NULL when v is nil.
func intColumn(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

// intOfColumn returns the int a column holds, or nil when it is NULL.
func intOfColumn(column sql.NullInt64) *int {
	if !column.Valid {
		return nil
	}
	v := int(column.Int64)
	return &v
}

// killedColumn returns the 0 or 1 column holding flag, or NULL when flag is nil.
func killedColumn(flag *bool) sql.NullInt64 {
	if flag == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: boolInt(*flag), Valid: true}
}

// killedOfColumn returns the flag a 0 or 1 column holds, or nil when it is NULL.
func killedOfColumn(column sql.NullInt64) *bool {
	if !column.Valid {
		return nil
	}
	flag := column.Int64 != 0
	return &flag
}

// floatColumn returns the column holding v, or NULL when v is nil.
func floatColumn(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

// vramColumn returns the column holding v, or NULL when v is nil.
func vramColumn(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

// vramOfColumn returns the int64 a column holds, or nil when it is NULL.
func vramOfColumn(column sql.NullInt64) *int64 {
	if !column.Valid {
		return nil
	}
	v := column.Int64
	return &v
}

// usecColumn returns the column holding v, a time in microseconds, or NULL when v is nil.
func usecColumn(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

// usecOfColumn returns the time in microseconds a column holds, or nil when it is NULL.
func usecOfColumn(column sql.NullInt64) *int64 {
	if !column.Valid {
		return nil
	}
	v := column.Int64
	return &v
}

// floatOfColumn returns the float a column holds, or nil when it is NULL.
func floatOfColumn(column sql.NullFloat64) *float64 {
	if !column.Valid {
		return nil
	}
	v := column.Float64
	return &v
}
