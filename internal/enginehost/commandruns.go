package enginehost

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// ErrCommandRefused is returned when a command run is refused.
var ErrCommandRefused = errors.New("command run refused")

// ErrCommandNotFound is returned when no command run has the id asked for.
var ErrCommandNotFound = errors.New("command run not found")

// CommandRunsConfig is what NewCommandRuns runs command runs with: the store that records them, the pools and hosts
// they are placed and run on, the live run registry and machine-loss record they are tracked in, the gate state
// directory and scope their holders use, the environment their commands run with, and the logger and clock.
type CommandRunsConfig struct {
	TaskStages   func(context.Context) (ProofStages, error)
	Wake         func(context.Context, grants.WardenWake)
	Store        *store.Store
	Pools        PoolCommands
	Hosts        hostexec.Hosts
	Live         *LiveRuns
	Lost         *MachineLoss
	GateStateDir string
	GateScope    string
	Environ      []string
	Logger       *slog.Logger
	Now          func() time.Time
	// observe, when set, is called with each event a command run publishes, before it is published. It is a test seam, and
	// production leaves it nil.
	observe func(id int64, ev CommandEvent)
	// waitReady signals tests after subscription and the last open-state read.
	waitReady func()
	// limitSignal, when set, is the FIFO whose opening for writing reaches the limit of each command run's gate (see
	// gateRun.limitSignal). It is a test seam, and production leaves it empty.
	limitSignal string
}

// CommandRuns runs the command runs of orrery command run: it queues each, places it on a machine, records it and
// serves its events to watchers.
type CommandRuns struct {
	checks map[*liveCheck]struct{}
	// tail is the stream limit for this runner. Tests can exercise truncation with short streams.
	tail int
	cfg  CommandRunsConfig
	// launchRun is what Start launches a stored run with. NewCommandRuns sets it to launch, and a test replaces it to
	// watch the launch without running a gate.
	launchRun func(context.Context, store.CommandRun) error
	// mu guards running, the command runs launch is running now, by row id; latest, the latest queued or running event of
	// each command run, by row id; and watchers, the watches open on each command run, by row id.
	mu       sync.Mutex
	running  map[int64]*commandRunning
	latest   map[int64]CommandEvent
	watchers map[int64]map[*commandWatcher]struct{}
}

// NewCommandRuns returns the command runs cfg describes. A nil Now is time.Now, and a nil Logger discards.
func NewCommandRuns(cfg CommandRunsConfig) *CommandRuns {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	c := &CommandRuns{cfg: cfg, tail: commandRunTail}
	c.launchRun = c.launch
	return c
}

// CommandOffsets are the bytes of each output stream of a command run that a watcher already has.
type CommandOffsets struct {
	Stdout int64
	Stderr int64
}

// CommandEvent is one event of a command run's watch: a Go mirror of the four events of WatchCommandResponse. Exactly
// one of its fields is set.
type CommandEvent struct {
	Queued  *CommandQueued
	Running *CommandRunning
	Output  *CommandOutput
	Ended   *CommandEnded
}

// CommandQueued is a queued event: the run waits for a machine with these needs, and Again is set when it is queued
// again.
type CommandQueued struct {
	CPUs        int32
	MemoryBytes int64
	Machine     string
	Reason      string
	Again       bool
}

// CommandRunning is a running event: the run has started on Machine, which is reached through Runner.
type CommandRunning struct {
	Machine string
	Runner  string
}

// CommandOutput is an output event: Data is a piece of Stream, whose first byte is at Offset. Stream is "stdout" or
// "stderr".
type CommandOutput struct {
	Stream string
	Offset int64
	Data   []byte
}

// CommandEnded is an ended event: the run ended in State, and Exit and Reason say how.
type CommandEnded struct {
	Feedback *fleetv1.FleetFeedback
	State    string
	Exit     int
	Reason   string
}

// CommandRunner is the set of command run operations the Commands service answers with. *CommandRuns satisfies it.
type CommandRunner interface {
	// Start queues a command run for caller that runs argv, from dir, for at most limit, and returns its id.
	Start(ctx context.Context, caller string, argv []string, limit time.Duration, dir string) (string, error)
	// Stop stops the command run id, recording reason.
	Stop(ctx context.Context, id, reason string) error
	// Watch sends the events of the command run id that follow the offsets from, until the run ends.
	Watch(ctx context.Context, id string, from CommandOffsets, send func(CommandEvent) error) error
}

var _ CommandRunner = (*CommandRuns)(nil)

// commandRunParts is the set of command run methods that commandrun.go and commandwatch.go implement and that Start,
// launch and Resume call. The assertion below fixes their signatures until those callers land.
type commandRunParts interface {
	launch(ctx context.Context, run store.CommandRun) error
	publish(id int64, ev CommandEvent)
}

var _ commandRunParts = (*CommandRuns)(nil)
