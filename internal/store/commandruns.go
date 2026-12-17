package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The states a command run is in.
const (
	// CommandQueued is a command run that waits for a machine.
	CommandQueued = "queued"

	// CommandRunning is a command run that runs on a machine.
	CommandRunning = "running"

	// CommandEnded is a command run that has ended, with the CommandEnd it recorded.
	CommandEnded = "ended"
)

// ErrCommandRunNotFound is returned when no command run has the id asked for.
var ErrCommandRunNotFound = errors.New("command run not found")

// CommandRun is one command run as the store keeps it: what `orrery command run` asked orreryd to run, for whom and
// where, and the grant and machine it was launched on. ID is the run's row id; the run's command id is "c" and ID.
type CommandRun struct {
	// Producer links a subscriber to physical work. Only physical rows have Action.
	Producer    int64
	LegacyWatch bool
	Action      string
	Fenced      bool
	Notify      bool                  // Register a durable command_end for an asynchronous caller on insertion.
	Signal      *fleetv1.FleetRequest // submission, inserted atomically with a new run
	// ID is the run's row id, set by AddCommandRun.
	ID int64
	// Caller is the orrery name of the caller that asked for the run, and Host is the engine host it was asked of.
	Caller      string
	SourceStamp string // advisory source worktree observation when launched, empty when unavailable
	Host        string
	// Dir is the absolute directory on the caller's host the command runs from, and Repository is the repository it is in.
	Dir        string
	Repository string
	// Argv is the command's own argv. Run is what is executed: the environment followed by Argv.
	Argv []string
	Run  []string
	// Limit is how long the command may run before it is limited.
	Limit time.Duration
	// State is one of CommandQueued, CommandRunning and CommandEnded.
	State string
	// Grant, Holder and Machine are the grant the run was placed on, the holder that launched it and the machine it runs
	// on; each is empty until the run is launched.
	Grant   string
	Holder  string
	Machine string
	// Launched is when the run was launched; zero until then.
	Launched time.Time
	// End is how the run ended; zero until it ends.
	End CommandEnd
	// Created is when the run was queued.
	Created time.Time
}

// CommandEnd is how a command run ended. State is one of exited, limit, stopped, not run and lost, and Exit is the exit
// code of a run that exited. Reason is why the run ended. Stdout and Stderr are the kept tails of the run's two output
// streams, and StdoutFrom and StderrFrom are the stream offsets of each tail's first byte. Ended is when the run ended.
type CommandEnd struct {
	State      string
	Exit       int
	Reason     string
	Stdout     []byte
	Stderr     []byte
	StdoutFrom int64
	StderrFrom int64
	Ended      time.Time
}

// AddCommandRun records the command run as given, with every field it has, and returns its row id. Argv and Run are
// kept as JSON arrays and Limit in whole seconds, so a Limit that is not a whole number of seconds is refused rather than
// cut short. The times are kept in unix milliseconds, NULL when zero. The ID the run has is ignored: the store sets it.
func (s *Store) AddCommandRun(ctx context.Context, run CommandRun) (int64, error) {
	if run.Action != "" {
		return 0, errors.New("shared command requires reservation")
	}
	r, err := s.ReserveCommand(ctx, run)
	return r.ID, err
}

// CommandReservation separates the submitted command from its execution.
type CommandReservation struct {
	ID, Physical int64
	Launch       bool
}

// ReserveCommand elects a single producer in the same transaction as its
// Warden request. Each subscription has its own durable terminal event.
func (s *Store) ReserveCommand(ctx context.Context, run CommandRun) (CommandReservation, error) {
	argv, err := encodeList(run.Argv)
	if err != nil {
		return CommandReservation{}, fmt.Errorf("argv of command run in %s: %w", run.Repository, err)
	}
	runArgv, err := encodeList(run.Run)
	if err != nil {
		return CommandReservation{}, fmt.Errorf("run of command run in %s: %w", run.Repository, err)
	}
	if run.Limit%time.Second != 0 {
		return CommandReservation{}, fmt.Errorf(
			"limit %v of command run in %s is not a whole number of seconds", run.Limit, run.Repository)
	}

	params := sqlcgen.AddCommandRunParams{
		LegacyWatch: boolInt(
			run.LegacyWatch,
		),
		Caller:       run.Caller,
		Host:         run.Host,
		Dir:          run.Dir,
		Repository:   run.Repository,
		Argv:         argv,
		Run:          runArgv,
		LimitSeconds: int64(run.Limit / time.Second),
		State:        run.State,
		GrantID:      run.Grant,
		Holder:       run.Holder,
		Machine:      run.Machine,
		Launched:     unixMilli(run.Launched),
		Created:      unixMilli(run.Created),
		EndState:     run.End.State,
		Exit:         int64(run.End.Exit),
		Reason:       run.End.Reason,
		Stdout:       tailColumn(run.End.Stdout),
		Stderr:       tailColumn(run.End.Stderr),
		StdoutFrom:   run.End.StdoutFrom,
		StderrFrom:   run.End.StderrFrom,
		Ended:        unixMilli(run.End.Ended),
	}
	var r CommandReservation
	err = s.write(ctx, func(q *sqlcgen.Queries) error {
		r, err = reserveCommand(ctx, q, params, run.Action)
		if err != nil {
			return err
		}
		if r.Launch {
			if signalErr := submitCommandSignal(ctx, q, run, r.Physical); signalErr != nil {
				return signalErr
			}
		}
		return notifyCommand(ctx, q, run, r.ID)
	})
	return r, err
}

func notifyCommand(ctx context.Context, queries *sqlcgen.Queries, run CommandRun, id int64) error {
	if run.Notify {
		work := "c" + strconv.FormatInt(id, 10)
		if beginErr := BeginWork(
			ctx,
			queries,
			PendingWork{
				Session: run.Caller,
				Kind:    CommandWork,
				Work:    work,
				Event:   CommandEventID(work),
				Started: run.Created,
			},
		); beginErr != nil {
			return beginErr
		}
	}
	return nil
}

func submitCommandSignal(ctx context.Context, queries *sqlcgen.Queries, run CommandRun, id int64) error {
	if request := run.Signal; request != nil {
		work := strconv.FormatInt(id, 10)
		request.RequestId = "c" + work
		request.Keys = []*fleetv1.FleetWorkKey{
			{
				Repository: request.Provenance.Project,
				Kind:       fleetv1.FleetWorkKind_FLEET_WORK_KIND_COMMAND,
				WorkId:     work,
			},
		}
		return submitSignal(ctx, queries, request)
	}
	return nil
}

// RecordCommandLaunch records that the command run id was launched on machine under grant, by holder, at a time, and
// that it is running. It returns ErrCommandRunNotFound when no run has the id.
func (s *Store) RecordCommandLaunch(
	ctx context.Context, id int64, machine, grant, holder string, at time.Time,
) error {
	return s.RecordCommandSourceLaunch(ctx, id, machine, grant, holder, at, "")
}

// RecordCommandSourceLaunch replaces the observation atomically with each placement, including retries.
func (s *Store) RecordCommandSourceLaunch(
	ctx context.Context,
	id int64,
	machine, grant, holder string,
	at time.Time,
	stamp string,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.RecordCommandLaunch(ctx, sqlcgen.RecordCommandLaunchParams{
			Machine: machine, GrantID: grant, Holder: holder, Launched: unixMilli(at), ID: id, SourceStamp: stamp,
		})
		if err != nil {
			return fmt.Errorf("record launch of command run %d: %w", id, err)
		}
		return commandRunWritten(id, rows)
	})
}

// RecordCommandEnd records how the command run id ended and sets its state to CommandEnded. It returns
// ErrCommandRunNotFound when no run has the id.
func (s *Store) RecordCommandEnd(ctx context.Context, id int64, end CommandEnd) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.RecordCommandEnd(ctx, sqlcgen.RecordCommandEndParams{
			EndState: end.State, Exit: int64(end.Exit), Reason: end.Reason, Stdout: tailColumn(end.Stdout),
			Stderr: tailColumn(end.Stderr), StdoutFrom: end.StdoutFrom, StderrFrom: end.StderrFrom,
			Ended: unixMilli(end.Ended), ID: id,
		})
		if err != nil {
			return fmt.Errorf("record end of command run %d: %w", id, err)
		}
		if writeErr := commandRunWritten(id, rows); writeErr != nil {
			return writeErr
		}
		return endSubscribers(ctx, queries, id, end)
	})
}

// CommandWork identifies scheduled commands in pending_work.
const CommandWork = "command"

// CommandEventID is the stable delivery key for a command.
func CommandEventID(work string) string { return "command:" + work }

// CommandRunByID returns the command run with the id given. It returns ErrCommandRunNotFound when no run has the id.
func (s *Store) CommandRunByID(ctx context.Context, id int64) (CommandRun, error) {
	row, err := sqlcgen.New(s.read).CommandRunByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return CommandRun{}, fmt.Errorf("command run %d: %w", id, ErrCommandRunNotFound)
	}
	if err != nil {
		return CommandRun{}, fmt.Errorf("read command run %d: %w", id, err)
	}
	if row.Producer.Valid && row.EndState != "" && row.Fenced == 0 {
		parent, readErr := sqlcgen.New(s.read).CommandRunByID(ctx, row.Producer.Int64)
		if readErr != nil {
			return CommandRun{}, fmt.Errorf("read physical output: %w", readErr)
		}
		row.Stdout, row.Stderr = parent.Stdout, parent.Stderr
		row.StdoutFrom, row.StderrFrom = parent.StdoutFrom, parent.StderrFrom
	}
	return commandRunOf(row)
}

// OpenCommandRuns returns the command runs that have not ended, the oldest first by when they were queued and then by id.
func (s *Store) OpenCommandRuns(ctx context.Context) ([]CommandRun, error) {
	rows, err := sqlcgen.New(s.read).OpenCommandRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("list open command runs: %w", err)
	}
	runs := make([]CommandRun, 0, len(rows))
	for _, row := range rows {
		run, readErr := commandRunOf(row)
		if readErr != nil {
			return nil, readErr
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// commandRunWritten returns ErrCommandRunNotFound, naming id, when a write that names the command run id changed no row,
// and nil when it changed one.
func commandRunWritten(id, rows int64) error {
	if rows == 0 {
		return fmt.Errorf("command run %d: %w", id, ErrCommandRunNotFound)
	}
	return nil
}

// commandRunOf reads a command_runs row as a CommandRun. A NULL time reads as the zero time and an empty tail as nil.
func commandRunOf(row sqlcgen.CommandRun) (CommandRun, error) {
	argv, err := decodeList[string](row.Argv)
	if err != nil {
		return CommandRun{}, fmt.Errorf("argv of command run %d: %w", row.ID, err)
	}
	run, err := decodeList[string](row.Run)
	if err != nil {
		return CommandRun{}, fmt.Errorf("run of command run %d: %w", row.ID, err)
	}
	return CommandRun{
		LegacyWatch: row.LegacyWatch != 0,
		ID:          row.ID,
		Producer:    row.Producer.Int64,
		Action:      row.Action,
		Fenced:      row.Fenced != 0,
		SourceStamp: row.SourceStamp,
		Caller:      row.Caller,
		Host:        row.Host,
		Dir:         row.Dir,
		Repository:  row.Repository,
		Argv:        argv,
		Run:         run,
		Limit:       time.Duration(row.LimitSeconds) * time.Second,
		State:       row.State,
		Grant:       row.GrantID,
		Holder:      row.Holder,
		Machine:     row.Machine,
		Launched:    timeOfMilli(row.Launched),
		Created:     timeOfMilli(row.Created),
		End: CommandEnd{
			State: row.EndState, Exit: int(row.Exit), Reason: row.Reason,
			Stdout: tailOf(row.Stdout), Stderr: tailOf(row.Stderr),
			StdoutFrom: row.StdoutFrom, StderrFrom: row.StderrFrom, Ended: timeOfMilli(row.Ended),
		},
	}, nil
}

// tailColumn returns a stream tail as its BLOB column's value: an empty blob for a nil tail, since the column is never
// NULL.
func tailColumn(tail []byte) []byte {
	if tail == nil {
		return []byte{}
	}
	return tail
}

// tailOf returns the stream tail a BLOB column holds, nil when it is empty.
func tailOf(column []byte) []byte {
	if len(column) == 0 {
		return nil
	}
	return column
}

// WriterCommands returns only summaries for a verified session. The query
// limits a writer to itself and an orchestrator to writers on its task.
func (s *Store) WriterCommands(ctx context.Context, session string, limit int) ([]CommandRun, error) {
	rows, err := sqlcgen.New(s.read).
		WriterCommands(ctx, sqlcgen.WriterCommandsParams{Session: session, MaxRows: int64(limit)})
	if err != nil {
		return nil, fmt.Errorf("read writer commands: %w", err)
	}
	out := make([]CommandRun, 0, len(rows))
	for _, row := range rows {
		argv, decodeErr := decodeList[string](row.Argv)
		if decodeErr != nil {
			return nil, fmt.Errorf("decode writer argv: %w", decodeErr)
		}
		out = append(
			out,
			CommandRun{ID: row.ID, Argv: argv, State: row.State, Machine: row.Machine, SourceStamp: row.SourceStamp,
				Created: timeOfMilli(row.Created), Launched: timeOfMilli(row.Launched),
				End: CommandEnd{State: row.EndState, Exit: int(row.Exit), Ended: timeOfMilli(row.Ended)}},
		)
	}
	return out, nil
}

// OpenStepCommands reads the clocks of this step's live commands without their inputs or output.
func (s *Store) OpenStepCommands(ctx context.Context, caller string) ([]CommandRun, error) {
	rows, err := sqlcgen.New(s.read).OpenStepCommands(ctx, caller)
	if err != nil {
		return nil, fmt.Errorf("read open step commands: %w", err)
	}
	runs := make([]CommandRun, 0, len(rows))
	for _, row := range rows {
		runs = append(
			runs,
			CommandRun{
				ID: row.ID, Producer: row.Producer.Int64,
				State:    row.State,
				Machine:  row.Machine,
				Created:  timeOfMilli(row.Created),
				Launched: timeOfMilli(row.Launched),
			},
		)
	}
	return runs, nil
}

type commandWaitKey struct{ caller, work string }

// HoldCommandEvent keeps the pending-work pass from sending a second prompt while
// a foreground tool waits. Call release even on disconnect so an owed end is retried.
func (s *Store) HoldCommandEvent(caller, work string) func() {
	key := commandWaitKey{caller, work}
	s.commandWaitMu.Lock()
	if s.commandWaits == nil {
		s.commandWaits = make(map[commandWaitKey]int)
	}
	s.commandWaits[key]++
	s.commandWaitMu.Unlock()
	return func() {
		s.commandWaitMu.Lock()
		s.commandWaits[key]--
		if s.commandWaits[key] == 0 {
			delete(s.commandWaits, key)
		}
		s.commandWaitMu.Unlock()
		s.fireCallerEvent()
	}
}
