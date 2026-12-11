package store

import (
	"context"
	"errors"
	"fmt"
	"time"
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
	// ID is the run's row id, set by AddCommandRun.
	ID int64
	// Caller is the orrery name of the caller that asked for the run, and Host is the engine host it was asked of.
	Caller string
	Host   string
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

// commandRunError is the error each command run method returns until its behavior lands.
func commandRunError(op string) error {
	return fmt.Errorf("%s: %w", op, errors.ErrUnsupported)
}

// commandRunUnsupported returns the zero value of T and commandRunError(op), for a method that returns a value too.
func commandRunUnsupported[T any](op string) (T, error) {
	var zero T
	return zero, commandRunError(op)
}

// AddCommandRun records a queued command run and returns its row id. It is not implemented yet.
func (*Store) AddCommandRun(context.Context, CommandRun) (int64, error) {
	return commandRunUnsupported[int64]("add command run")
}

// RecordCommandLaunch records that the command run id was launched on machine under grant, by holder, at a time. It is
// not implemented yet.
func (*Store) RecordCommandLaunch(context.Context, int64, string, string, string, time.Time) error {
	return commandRunError("record command launch")
}

// RecordCommandEnd records how the command run id ended. It is not implemented yet.
func (*Store) RecordCommandEnd(context.Context, int64, CommandEnd) error {
	return commandRunError("record command end")
}

// CommandRunByID returns the command run id. It is not implemented yet.
func (*Store) CommandRunByID(context.Context, int64) (CommandRun, error) {
	return commandRunUnsupported[CommandRun]("command run by id")
}

// OpenCommandRuns returns the command runs that have not ended, oldest first. It is not implemented yet.
func (*Store) OpenCommandRuns(context.Context) ([]CommandRun, error) {
	return commandRunUnsupported[[]CommandRun]("open command runs")
}
