package enginehost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandRunTail is the number of newest bytes of each output stream a command run keeps: 1 MiB.
const commandRunTail = 1 << 20

// The states a command run ends in, as its end records them. commandStopped is also the state of a run that a ruling ended.
const (
	commandExited  = "exited"
	commandLimit   = "limit"
	commandStopped = "stopped"
	commandNotRun  = "not run"
	commandLost    = "lost"
)

// commandLimitReason is the reason a command run that ran past its limit ends with.
const commandLimitReason = "killed at its limit"

// commandStopError is the cause a run's context is canceled with when Stop ends the run: the reason Stop was given.
type commandStopError struct {
	reason string
}

// Error describes the stop as the cause of a canceled context.
func (s *commandStopError) Error() string {
	return "command run stopped: " + s.reason
}

// commandRunning is a command run that launch is running: cancel ends it with a commandStopError, and done closes once its
// end is recorded and it is no longer registered.
type commandRunning struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// commandRunID returns the id of the command run with row id: "c" and the id.
func commandRunID(row int64) string {
	return "c" + strconv.FormatInt(row, 10)
}

// commandRunRow returns the row id the command run id names. An id that names no row is ErrCommandNotFound.
func commandRunRow(id string) (int64, error) {
	digits, ok := strings.CutPrefix(id, "c")
	row, err := strconv.ParseInt(digits, 10, 64)
	if !ok || err != nil || strconv.FormatInt(row, 10) != digits || row < 1 {
		return 0, fmt.Errorf("%w: %q", ErrCommandNotFound, id)
	}
	return row, nil
}

// now returns the time now, read from the run's clock when it has one.
func (c *CommandRuns) now() time.Time {
	if c.cfg.Now == nil {
		return time.Now()
	}
	return c.cfg.Now()
}

// emit publishes ev of the command run with row id, after the observe seam, when it is set, has seen it.
func (c *CommandRuns) emit(id int64, ev CommandEvent) {
	if c.cfg.observe != nil {
		c.cfg.observe(id, ev)
	}
	c.publish(id, ev)
}

// launch runs the command run run: it queues the run's gate on the pools, places it, launches it and records how it ends.
// The run is registered while it runs, so Stop can end it. A run the store records as ended, by a Stop that came before it,
// is not run. launch returns when the run's end is recorded, and an error when the store cannot record its launch or its end.
func (c *CommandRuns) launch(ctx context.Context, run store.CommandRun) error {
	return c.settle(ctx, run, func(runCtx context.Context) (store.CommandEnd, bool) {
		return c.execute(runCtx, run)
	})
}

// settle runs a command run under exec, which returns how the run ended, and whether its gate detached instead. The run is
// registered while exec runs, so Stop can end it; then its end is recorded and published. A detached gate keeps running under
// its holder, so its end is recorded by no one: the run stays open for a restart to re-adopt (see Resume), and settle returns
// nil. A run the store records as ended is not run. settle returns an error when the store cannot register the run or record
// its end.
func (c *CommandRuns) settle(
	ctx context.Context,
	run store.CommandRun,
	exec func(runCtx context.Context) (store.CommandEnd, bool),
) error {
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	entry := &commandRunning{cancel: cancel, done: make(chan struct{})}
	open, err := c.register(ctx, run.ID, entry)
	if err != nil || !open {
		return err
	}
	defer c.unregister(run.ID, entry)
	end, detached := exec(runCtx)
	if detached {
		return nil
	}
	end.Ended = c.now()
	if end.State == commandLost || end.State == commandStopped {
		if feedbackErr := finishAbandoned(
			ctx,
			c.cfg.Store,
			commandRunID(run.ID),
			end.Ended,
			end.State == commandStopped,
		); feedbackErr != nil {
			c.cfg.Logger.ErrorContext(ctx, "close command attempt", "id", run.ID, "err", feedbackErr)
		}
	}
	if endErr := c.cfg.Store.RecordCommandEnd(context.WithoutCancel(ctx), run.ID, end); endErr != nil {
		return fmt.Errorf("record end of %s: %w", commandRunID(run.ID), endErr)
	}
	c.emit(run.ID, CommandEvent{Ended: &CommandEnded{State: end.State, Exit: end.Exit, Reason: end.Reason}})
	return nil
}

// register registers entry as the running command run of row when the store holds the run open. It reads the row under the
// lock Stop takes, so a run a Stop has ended before it registered is not registered, and false is returned.
func (c *CommandRuns) register(ctx context.Context, row int64, entry *commandRunning) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored, err := c.cfg.Store.CommandRunByID(ctx, row)
	if err != nil {
		return false, fmt.Errorf("launch %s: %w", commandRunID(row), err)
	}
	if stored.State == store.CommandEnded {
		return false, nil
	}
	if c.running == nil {
		c.running = map[int64]*commandRunning{}
	}
	c.running[row] = entry
	return true, nil
}

// unregister removes entry from the running command runs and closes its done channel, so a Stop waiting on the run returns.
func (c *CommandRuns) unregister(row int64, entry *commandRunning) {
	c.mu.Lock()
	delete(c.running, row)
	c.mu.Unlock()
	close(entry.done)
}

// execute runs the gate of run under the grant its request queues for, and returns how the run ended, with the stream tails
// it kept, and false. ctx is the run's context: Stop ends it with a commandStopError, which ends the gate as a stop of its
// holder does. When the gate detaches, execute returns no end and true (see settle).
func (c *CommandRuns) execute(ctx context.Context, run store.CommandRun) (store.CommandEnd, bool) {
	host, err := c.cfg.Hosts.Host(run.Host)
	if err != nil {
		return commandEndOf(gateResult{}, err, false, commandStopOf(ctx)), false
	}
	req, err := c.request(ctx, run, host)
	if err != nil {
		return commandEndOf(gateResult{}, err, false, commandStopOf(ctx)), false
	}
	launched := false
	queue := c.queueOf(run.ID, req)
	if run.Action != "" {
		queue.admit = func(place grants.Candidate) error {
			if place.Runner != "" || (place.Machine != "" && place.Machine != run.Host) {
				return errors.New("shared command requires origin placement")
			}
			return c.cfg.Store.AdmitCommand(ctx, run.ID)
		}
	}
	started := c.startOf(run, queue)
	gate := c.gateOf(run, host, func(ctx context.Context, grant, holder string) error {
		if startErr := started(ctx, grant, holder); startErr != nil {
			return startErr
		}
		launched = true
		return nil
	})
	result, err := runGrantedGate(ctx, queue, req, gate)
	if errors.Is(err, errGateDetach) {
		return store.CommandEnd{}, true
	}
	return commandEndOf(result, err, launched, commandStopOf(ctx)), false
}

// queueOf returns the PoolCommands the gate of the command run row queues req with: the pools, whose queued events are
// published as the run's (see commandQueue).
func (c *CommandRuns) queueOf(row int64, req grants.Request) *commandQueue {
	return &commandQueue{
		PoolCommands: c.cfg.Pools,
		queued: func(position int, again bool) {
			c.emit(row, CommandEvent{Queued: c.queuedEvent(req, position, again)})
		},
	}
}

// startOf returns the Started callback of the gate of run, whose grants are placed through queue: it records the run as
// launched under the grant and holder the gate's attempt holds, on the place the grant holds, and publishes it as running.
func (c *CommandRuns) startOf(
	run store.CommandRun,
	queue *commandQueue,
) func(ctx context.Context, grant, holder string) error {
	return func(ctx context.Context, grant, holder string) error {
		machine, runner := run.Host, ""
		placed := queue.placedOf(grant)
		if placed.Runner != "" && originExecutable(run) {
			return errors.New("runner may use a different checkout and cannot rely on the origin path in argv[0]. " +
				"This attempt did not launch. For a project tool, submit from the checkout root with an authorized " +
				"relative path such as ./tools/build. For host-specific work, verify placement first")
		}
		if placed.Machine != "" {
			machine, runner = placed.Machine, placed.Runner
		}
		stamp := c.launchSource(ctx, run)
		if launchErr := c.cfg.Store.RecordCommandSourceLaunch(
			ctx,
			run.ID,
			machine,
			grant,
			holder,
			c.now(),
			stamp,
		); launchErr != nil {
			return fmt.Errorf("record launch of %s: %w", commandRunID(run.ID), launchErr)
		}
		c.emit(run.ID, CommandEvent{Running: &CommandRunning{Machine: machine, Runner: runner}})
		return nil
	}
}

// A runner receives the submitted argv after the project environment. Detect
// an explicit dependency on the origin checkout, including a caller's spelling
// of a symlinked working directory. Never resolve links on the controller,
// fold away traversal, or substitute a different program under this grant.
func originExecutable(run store.CommandRun) bool {
	if run.Repository == "" || len(run.Argv) == 0 || !filepath.IsAbs(run.Argv[0]) {
		return false
	}
	for _, root := range []string{run.Repository, run.Dir} {
		if root != "" && strings.HasPrefix(run.Argv[0], strings.TrimRight(root, "/")+"/") {
			return true
		}
	}
	return false
}

// gateOf returns the gate of run on host, whose Started callback is started. launch and the re-adoption of a launched run both
// build their gate here, so a re-adopted gate runs exactly as a launched one does.
func (c *CommandRuns) gateOf(
	run store.CommandRun,
	host hostexec.Host,
	started func(ctx context.Context, grant, holder string) error,
) gateRun {
	id := commandRunID(run.ID)
	return gateRun{
		work:        managedWork{command: &run},
		Argv:        run.Run,
		Dir:         run.Dir,
		Limit:       run.Limit,
		Environ:     c.cfg.Environ,
		Host:        host,
		Name:        "command-" + id,
		StateDir:    c.cfg.GateStateDir,
		Scope:       c.cfg.GateScope,
		Started:     started,
		Tail:        c.tail,
		placement:   c.cfg.Store,
		Ledger:      gateLedger{ledger: c.cfg.Store, logger: c.cfg.Logger, now: c.cfg.Now},
		Live:        c.cfg.Live,
		Lost:        c.cfg.Lost,
		Run:         store.ProcessRun{Output: "command " + id},
		limitSignal: c.cfg.limitSignal,
	}
}

// request returns the grant request of run: one member of the gate pool of the directory's pool files, for the run's own argv,
// named by its id and repository, with the routes commandRoutes gives it. Its host is the one run names.
func (c *CommandRuns) request(ctx context.Context, run store.CommandRun, host hostexec.Host) (grants.Request, error) {
	needs := []grants.Need{{Pool: gates.DefaultPool, Count: 1}}
	id := commandRunID(run.ID)
	req, err := gateGrant(
		ctx, grants.KindCommand, run.Host, host, run.Dir, id, run.Argv, needs, stepGetenv(c.cfg.Environ),
	)
	if err != nil {
		return grants.Request{}, err
	}
	var routes []grants.Route
	if !FleetRuled(c.cfg.Pools) && run.Action == "" {
		routes, err = commandRoutes(ctx, host, run.Repository)
	}
	if err != nil {
		return grants.Request{}, err
	}
	req.Ref, req.Repository, req.Routes = id, run.Repository, routes
	if run.Caller != "" && c.cfg.Store != nil {
		step, lookupErr := c.cfg.Store.Step(ctx, run.Caller)
		if lookupErr != nil && !errors.Is(lookupErr, store.ErrNoStep) {
			return grants.Request{}, fmt.Errorf("placement of command %s: %w", id, lookupErr)
		}
		req.Epic = step.Epic
		c.attachPlan(ctx, step, run, &req)
		if run.Action != "" {
			if checkErr := c.checkCommandAction(ctx, run); checkErr != nil {
				return grants.Request{}, checkErr
			}
		}
	}
	return req, nil
}

func (c *CommandRuns) attachPlan(ctx context.Context, step store.StepRow, run store.CommandRun, req *grants.Request) {
	plan, ok := ctx.Value(commandPlanKey{}).(commandPlan)
	if ok && plan.writer == step.CommandWriter() && run.Action == "" && !releaseStepArgv(run.Argv) &&
		!FleetRuled(c.cfg.Pools) {
		req.Writer, req.Related = plan.writer, plan.related
	}
}

// commandRoutes returns the routes a command run of repository carries: one for each runner the project file at HEAD of
// repository names with machines, read as captureRoutes reads a capture's runner. A run outside a git work tree, or in one
// with no commit yet, has none, and runs on its own host.
func commandRoutes(ctx context.Context, host hostexec.Host, repository string) ([]grants.Route, error) {
	if repository == "" {
		return nil, nil
	}
	head, err := stepGitResolve(ctx, host, repository, "HEAD")
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("resolve HEAD of %s: %w", repository, err)
	}
	runners, err := ReadProjectRunners(ctx, host, repository, head)
	if err != nil {
		return nil, fmt.Errorf("runners at HEAD of %s: %w", repository, err)
	}
	var routes []grants.Route
	for _, runner := range runners {
		if len(runner.Machines) > 0 {
			routes = append(routes, runnerRoute(runner))
		}
	}
	return routes, nil
}

// commandStopOf returns the stop ctx was canceled with, or nil when it was not canceled by a Stop.
func commandStopOf(ctx context.Context) *commandStopError {
	var stop *commandStopError
	if errors.As(context.Cause(ctx), &stop) {
		return stop
	}
	return nil
}

// commandEndOf returns how a command run ended, from the result of its gate and the error that gate returned, as the store
// records it. A gate that ended on its own gives its exit and the tails it kept: stopped with the ruling's reason when a
// ruling ended it, limit when it was killed at its limit, and otherwise exited. A run a Stop ended is stopped with the
// reason Stop gave. A run whose gate never launched is not run, and a launched run whose outcome cannot be read is lost.
// Each stream's tail is stored with the offset of its first byte, from the stream's total bytes (see streamFrom).
func commandEndOf(result gateResult, err error, launched bool, stop *commandStopError) store.CommandEnd {
	if err == nil {
		end := store.CommandEnd{
			Exit:       result.Exit,
			Stdout:     []byte(result.Stdout),
			StdoutFrom: streamFrom(result.StdoutBytes, len(result.Stdout)),
			Stderr:     []byte(result.Stderr),
			StderrFrom: streamFrom(result.StderrBytes, len(result.Stderr)),
		}
		switch {
		case result.Reason != "":
			end.State, end.Reason = commandStopped, result.Reason
		case result.TimedOut:
			end.State, end.Reason = commandLimit, commandLimitReason
		default:
			end.State = commandExited
		}
		return end
	}
	end := store.CommandEnd{Exit: -1}
	switch {
	case stop != nil:
		end.State, end.Reason = commandStopped, stop.reason
	case !launched:
		end.State, end.Reason = commandNotRun, err.Error()
	default:
		end.State, end.Reason = commandLost, err.Error()
	}
	return end
}

// streamFrom returns the offset of the first byte of a stream's stored tail, which is the stream's total bytes less the tail's
// length. A stream whose total is zero has no offset, as a record that counts none, an older holder's, gives.
func streamFrom(total int64, tail int) int64 {
	if total == 0 {
		return 0
	}
	return max(total-int64(tail), 0)
}

// commandQueue is the PoolCommands a command run's gate queues with: the pools, which see each event of an Acquire before it
// is sent. A queued event reports the place the request queues at, and an Acquire after the first is a requeue. A grant
// event records the place the grant holds, for the launch to read (see placedOf).
type commandQueue struct {
	PoolCommands
	// queued is called with the place each Acquire queues the request at, and again is set for an Acquire after the first.
	admit    func(grants.Candidate) error
	queued   func(position int, again bool)
	acquires atomic.Int64

	mu     sync.Mutex
	placed map[string]grants.Candidate
}

// Acquire queues req on the pools, seeing each of its events as commandQueue describes.
func (q *commandQueue) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	again := q.acquires.Add(1) > 1
	err := q.PoolCommands.Acquire(ctx, req, func(ev grants.Event) error {
		switch {
		case ev.Grant != nil:
			if q.admit != nil {
				if err := q.admit(ev.Grant.Placed); err != nil {
					return err
				}
			}
			q.mu.Lock()
			if q.placed == nil {
				q.placed = map[string]grants.Candidate{}
			}
			q.placed[ev.Grant.ID] = ev.Grant.Placed
			q.mu.Unlock()
		case ev.Position > 0:
			q.queued(ev.Position, again)
		}
		return send(ev)
	})
	if err != nil {
		return fmt.Errorf("queue the gate of a command run: %w", err)
	}
	return nil
}

// placedOf returns the place the grant id held, which the broker sent before the gate launched, and the zero candidate when
// it sent none.
func (q *commandQueue) placedOf(id string) grants.Candidate {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.placed[id]
}

// queuedEvent returns the CommandQueued event of request req waiting at position in the queue. The pools' status is the
// board: the waiter at that position, of req's project and argv, gives the reason it waits, the machine it is judged on and
// the cores and memory it was sized at. A request the board does not show yet has no reason and no size.
func (c *CommandRuns) queuedEvent(req grants.Request, position int, again bool) *CommandQueued {
	event := &CommandQueued{Again: again}
	status := c.cfg.Pools.Status()
	for _, pool := range status.Pools {
		for _, waiter := range pool.Waiters {
			if waiter.Position != position || waiter.Project != req.Project ||
				!slices.Equal(waiter.Command, req.Command) {
				continue
			}
			event.CPUs = int32(math.Ceil(waiter.Expected.Cores()))
			event.MemoryBytes = waiter.Expected.PeakBytes
			event.Machine = waiter.Expected.Machine
			event.Reason = waiter.ReasonText()
			return event
		}
	}
	return event
}

// Stop ends the command run id as stopped with reason. A run that is running is canceled, so its holder stops its child as a
// held stop does, and Stop returns once the run's end is recorded. A run no launch has registered is ended here, unless the
// store holds it ended already, and a run that has ended is left as it is. An id that names no command run is
// ErrCommandNotFound.
func (c *CommandRuns) Stop(ctx context.Context, id, reason string) error {
	row, err := commandRunRow(id)
	if err != nil {
		return err
	}
	if fenceErr := c.cfg.Store.FenceCommand(ctx, row); fenceErr != nil {
		return fmt.Errorf("fence command: %w", fenceErr)
	}
	c.mu.Lock()
	entry := c.running[row]
	if entry != nil {
		c.mu.Unlock()
		entry.cancel(&commandStopError{reason: reason})
		select {
		case <-entry.done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("wait for command run %s to stop: %w", id, ctx.Err())
		}
	}
	end, ended, err := c.stopUnlaunched(ctx, row, reason)
	c.mu.Unlock()
	if err != nil || !ended {
		return err
	}
	c.emit(row, CommandEvent{Ended: &CommandEnded{State: end.State, Exit: end.Exit, Reason: end.Reason}})
	return nil
}

// stopUnlaunched ends the command run of row as stopped with reason when the store holds it open and no launch runs it. It
// returns the end it recorded and true, or false when the run has ended already. It returns ErrCommandNotFound when the store
// holds no run of row. Its caller holds c.mu, so launch cannot register the run meanwhile.
func (c *CommandRuns) stopUnlaunched(ctx context.Context, row int64, reason string) (store.CommandEnd, bool, error) {
	stored, err := c.cfg.Store.CommandRunByID(ctx, row)
	if errors.Is(err, store.ErrCommandRunNotFound) {
		return store.CommandEnd{}, false, fmt.Errorf("%w: %s", ErrCommandNotFound, commandRunID(row))
	}
	if err != nil {
		return store.CommandEnd{}, false, fmt.Errorf("stop %s: %w", commandRunID(row), err)
	}
	if stored.State == store.CommandEnded {
		return store.CommandEnd{}, false, nil
	}
	end := store.CommandEnd{State: commandStopped, Exit: -1, Reason: reason, Ended: c.now()}
	if endErr := c.cfg.Store.RecordCommandEnd(context.WithoutCancel(ctx), row, end); endErr != nil {
		return store.CommandEnd{}, false, fmt.Errorf("record stop of %s: %w", commandRunID(row), endErr)
	}
	return end, true, nil
}
