package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// The kinds a process run is recorded as: a step's gate, a node's check, a capture, a release step and an implementer's
// command.
const (
	ProcessRunStepGate           = "step gate"
	ProcessRunNodeCheck          = "node check"
	ProcessRunCapture            = "capture"
	ProcessRunReleaseStep        = "release step"
	ProcessRunImplementerCommand = "implementer command"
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
	// RunUsec is how long the run took, in microseconds.
	RunUsec int64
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
	// MachineLoadStart and MachineLoadEnd are the machine's one-minute load, as a percent of its CPUs, at the start and
	// at the end of the run, as the run reported it.
	MachineLoadStart *float64
	MachineLoadEnd   *float64
	// Output is where the run's output is kept.
	Output string
}

// ProcessRunTest is one test a process run ran, as its report named it. Outcome is TestPassed, TestFailed or
// TestSkipped.
type ProcessRunTest struct {
	Name     string
	Package  string
	Duration time.Duration
	Outcome  string
}

// CommandKey returns the key a run's command is grouped by in its workspace: the hex SHA-256 of the workspace and each
// element of command, each quoted, so the same argv in the same workspace has the same key and no other command does.
func CommandKey(command []string, workspace string) string {
	parts := append([]string{workspace}, command...)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%q", parts)))
	return hex.EncodeToString(sum[:])
}

// RecordProcessRun records a finite process run and returns its id. It sets the run's CommandKey from Argv and Workspace.
// The run's kind, host and times are kept as given.
func (s *Store) RecordProcessRun(_ context.Context, _ ProcessRun) (int64, error) {
	return 0, errors.New("store: process runs are not built yet")
}

// RecordProcessRunTests records the tests a process run ran, for the run with the id given. The tests are kept in the
// order given.
func (s *Store) RecordProcessRunTests(_ context.Context, _ int64, _ []ProcessRunTest) error {
	return errors.New("store: process runs are not built yet")
}

// ProcessRuns returns the process runs of a repository, newest first, or of every repository's when repository is
// empty.
func (s *Store) ProcessRuns(_ context.Context, _ string) ([]ProcessRun, error) {
	return nil, errors.New("store: process runs are not built yet")
}

// ProcessRun returns the process run with the id given and the tests it ran, longest first. It returns
// ErrProcessRunNotFound when no run has the id.
func (s *Store) ProcessRun(_ context.Context, _ int64) (ProcessRun, []ProcessRunTest, error) {
	return ProcessRun{}, nil, errors.New("store: process runs are not built yet")
}
