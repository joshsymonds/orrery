package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// commandName is the subcommand `orrery command` runs, and commandVerbRun the one verb it takes.
const (
	commandName    = "command"
	commandVerbRun = "run"
)

// commandForm is the form `orrery command` takes, as its usage errors name it.
const commandForm = "run --limit S [--cores N] [--memory BYTES] [--gpus N] [--vram BYTES] [--] COMMAND ARGS..."

// signalExitBase is added to a signal's number to make the status of a process that a signal stopped, as the shell
// reports it.
const signalExitBase = 128

// commandRetryBackoff is the wait before a broken watch is taken up again. Each later wait is commandRetryGrowth times
// the one before, up to commandRetryMax.
const (
	commandRetryBackoff = 100 * time.Millisecond
	commandRetryGrowth  = 2
	commandRetryMax     = 5 * time.Second
)

// commandSignalSlots is how many signals the verb holds before it reads them.
const commandSignalSlots = 3

// errWatchClosed is why a watch is broken when its stream closes with neither an end event nor an error.
var errWatchClosed = errors.New("the watch closed before the run ended")

// commandRun is a parsed `orrery command run` command line: the seconds the command may run and its argv.
type commandRun struct {
	estimate *fleetv1.FleetDimensions
	limit    int64
	argv     []string
}

// commandOffsets are the bytes of each output stream a watcher has received, which a watch taken up again starts from.
type commandOffsets struct {
	stdout int64
	stderr int64
}

// commandMsg is what the watch reader hands the verb: an event of the watch, or, when broke is set, why the watch broke
// before the run's end and that it is taken up again.
type commandMsg struct {
	event *v1.WatchCommandResponse
	broke error
}

// commandVerb is the verb's side of one command run: the run's id, where its states and output are written, whether
// the last thing its watch sent was a break, and the first signal the verb stopped the run for.
type commandVerb struct {
	commands enginev1connect.CommandsClient
	clock    rpcretry.Clock
	runID    string
	stdout   io.Writer
	stderr   io.Writer
	broken   bool
	stopped  syscall.Signal
}

// runCommandVerb runs `orrery command run --limit S [--] COMMAND ARGS...`. See runCommandVerbWith.
func runCommandVerb(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	return runCommandVerbWith(ctx, opts.clock, opts, args, stdout, stderr, getenv)
}

// runCommandVerbWith is runCommandVerb with the clock its retries and the waits of a broken watch run on supplied. It
// queues COMMAND ARGS... through orreryd's Commands service on the session socket, as the caller session the
// environment names, to run from the working directory with a limit of S seconds. It then follows the run to its end:
// the run's queueing and start go to stderr, one line each, and its output goes to stdout and stderr as it comes. The
// end exits with the command's status, or with cli.ExitLimit, cli.ExitNoGrant or a signal's status. A refusal by
// orreryd, or orreryd unreachable, writes the reason to stderr and exits 1. A line without a command or a limit is a
// usage error.
func runCommandVerbWith(
	ctx context.Context,
	clock rpcretry.Clock,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	if len(args) == 0 || args[0] != commandVerbRun {
		return usagef("command: want %s", commandForm)
	}
	run, err := parseCommandRun(args[1:])
	if err != nil {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return refuseCommand(stderr, err)
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return refuseCommand(stderr, err)
	}
	commands := enginev1connect.NewCommandsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CommandCallerInterceptor(getenv)))
	code, err := queueAndFollow(ctx, clock, commands, run, dir, stdout, stderr)
	if err != nil {
		return refuseCommand(stderr, err)
	}
	return statusError{code: code}
}

// parseCommandRun reads the arguments after `command run`: --limit S, then an optional -- and the command with its
// arguments, which are everything after the flags. A missing limit or one below 1 names --limit, and a command is
// required.
func parseCommandRun(args []string) (commandRun, error) {
	flags := flag.NewFlagSet("orrery command run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	limit := flags.Int64("limit", 0, "the seconds the command may run")
	var estimate fleet.Dimensions
	flags.Func("cores", "estimated CPU cores", func(text string) error {
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || estimate.CPUCores != nil ||
			!fleet.ValidSubmission(&fleetv1.FleetDimensions{CpuCores: &value}) {
			return errors.New("want one finite nonnegative core estimate")
		}
		estimate.CPUCores = &value
		return nil
	})
	for name, dest := range map[string]**int64{"memory": &estimate.RAMBytes, "gpus": &estimate.GPUCount, "vram": &estimate.VRAMBytes} {
		flags.Func(name, "estimated bytes or whole devices", func(text string) error {
			value, err := strconv.ParseInt(text, 10, 64)
			if err != nil || value < 0 || *dest != nil {
				return errors.New("want one nonnegative integer")
			}
			*dest = &value
			return nil
		})
	}
	if err := flags.Parse(args); err != nil {
		return commandRun{}, usagef("command run: %w", err)
	}
	if *limit < 1 {
		return commandRun{}, usagef("command run: --limit wants the seconds the command may run, 1 or more")
	}
	if flags.NArg() == 0 {
		return commandRun{}, usagef("command run: want --limit S [--] COMMAND ARGS...")
	}
	run := commandRun{limit: *limit, argv: flags.Args()}
	if estimate != (fleet.Dimensions{}) {
		run.estimate = estimate.Wire()
	}
	return run, nil
}

// queueAndFollow queues run to run from dir and follows it to its end, and returns the status the verb exits with.
// Signals are held from before the run is queued, so one that arrives while RunCommand is in flight stops the run as
// soon as it is queued. RunCommand is sent again only when it never connected, since a queued run is not queued twice.
func queueAndFollow(
	ctx context.Context,
	clock rpcretry.Clock,
	commands enginev1connect.CommandsClient,
	run commandRun,
	dir string,
	stdout, stderr io.Writer,
) (int, error) {
	signals := make(chan os.Signal, commandSignalSlots)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	var queued *connect.Response[v1.RunCommandResponse]
	err := rpcretry.Do(ctx, clock, rpcretry.NeverConnected, func(callCtx context.Context) error {
		var callErr error
		req := connect.NewRequest(&v1.RunCommandRequest{
			Argv: run.argv, Limit: run.limit, Dir: dir, Estimate: run.estimate,
		})
		req.Header().Set(protocol.HeaderCommandWatch, protocol.HeaderSession)
		queued, callErr = commands.RunCommand(callCtx, req)
		return errors.Join(callErr)
	})
	if err != nil {
		return 0, errors.Join(err)
	}
	verb := &commandVerb{
		commands: commands, clock: clock, runID: queued.Msg.GetId(), stdout: stdout, stderr: stderr,
	}
	for _, pair := range queued.Msg.GetPrior() {
		if printErr := verb.printf("orrery: prior %s\n", fleet.PairText(pair)); printErr != nil {
			return 0, printErr
		}
	}
	return verb.follow(ctx, signals)
}

// follow watches the run to its end and writes each event as it comes. Each signal stops the run, and the watch goes on
// to the end. It returns the status the verb exits with.
func (v *commandVerb) follow(ctx context.Context, signals <-chan os.Signal) (int, error) {
	done := make(chan struct{})
	defer close(done)
	events := make(chan commandMsg)
	go watchCommand(ctx, v.clock, v.commands, v.runID, events, done)
	for {
		select {
		case sig := <-signals:
			if err := v.stop(ctx, stopSignal(sig)); err != nil {
				return 0, err
			}
		case msg := <-events:
			status, ended, err := v.receive(msg)
			if err != nil || ended {
				return status, err
			}
		}
	}
}

// receive writes one message of the watch. It returns the status and true when the message is the run's end.
func (v *commandVerb) receive(msg commandMsg) (int, bool, error) {
	if msg.broke != nil {
		if v.broken {
			return 0, false, nil
		}
		v.broken = true
		return 0, false, v.printf("orrery: command %s watch broke: %v; watching again\n", v.runID, msg.broke)
	}
	v.broken = false
	switch event := msg.event.GetEvent().(type) {
	case *v1.WatchCommandResponse_Queued:
		return 0, false, v.queued(event.Queued)
	case *v1.WatchCommandResponse_Running:
		return 0, false, v.running(event.Running)
	case *v1.WatchCommandResponse_Output:
		return 0, false, v.output(event.Output)
	case *v1.WatchCommandResponse_Ended:
		status, err := v.end(event.Ended)
		return status, true, err
	}
	return 0, false, nil
}

// queued writes the line of a queued event: the run is queued, or queued again after a grant it did not start on.
func (v *commandVerb) queued(queue *v1.CommandQueued) error {
	word := "queued"
	if queue.GetAgain() {
		word = "queued again"
	}
	return v.printf("orrery: command %s %s: %d cores, waits on %s (%s)\n",
		v.runID, word, queue.GetCpus(), queue.GetMachine(), queue.GetReason())
}

// running writes the line of a running event, with the runner the machine is reached through when there is one.
func (v *commandVerb) running(r *v1.CommandRunning) error {
	through := ""
	if r.GetRunner() != "" {
		through = " through runner " + r.GetRunner()
	}
	return v.printf("orrery: command %s running on %s%s\n", v.runID, r.GetMachine(), through)
}

// output writes a piece of the run's output to the stream it was written to, in the order it arrives.
func (v *commandVerb) output(piece *v1.CommandOutput) error {
	var err error
	switch piece.GetStream() {
	case v1.CommandStream_COMMAND_STREAM_STDOUT:
		_, err = v.stdout.Write(piece.GetData())
	case v1.CommandStream_COMMAND_STREAM_STDERR:
		_, err = v.stderr.Write(piece.GetData())
	case v1.CommandStream_COMMAND_STREAM_UNSPECIFIED:
		err = fmt.Errorf("command %s: output of no known stream", v.runID)
	}
	return errors.Join(err)
}

// end writes why a run that did not exit ended, and returns the status the verb exits with. A run that exited writes
// nothing and exits with the command's status.
func (v *commandVerb) end(ended *v1.CommandEnded) (int, error) {
	if pair := ended.GetFeedback(); pair != nil {
		if err := v.printf("orrery: command %s %s\n", v.runID, fleet.PairText(pair)); err != nil {
			return 0, err
		}
	}
	state := ended.GetState()
	if state == v1.CommandEndState_COMMAND_END_STATE_EXITED {
		return int(ended.GetExit()), nil
	}
	reason := ended.GetReason()
	if reason == "" {
		reason = "no reason recorded"
	}
	if err := v.printf("orrery: command %s %s: %s\n", v.runID, endWord(state), reason); err != nil {
		return 0, err
	}
	return v.exitStatus(state), nil
}

// endWord names how a run that did not exit ended, as its end line says it.
func endWord(state v1.CommandEndState) string {
	switch state {
	case v1.CommandEndState_COMMAND_END_STATE_LIMIT:
		return "limit"
	case v1.CommandEndState_COMMAND_END_STATE_STOPPED:
		return "stopped"
	case v1.CommandEndState_COMMAND_END_STATE_NOT_RUN:
		return "not run"
	case v1.CommandEndState_COMMAND_END_STATE_LOST:
		return "lost"
	case v1.CommandEndState_COMMAND_END_STATE_UNSPECIFIED, v1.CommandEndState_COMMAND_END_STATE_EXITED:
		return "ended"
	}
	return "ended"
}

// exitStatus returns the status a run that did not exit ends the verb with: cli.ExitLimit for a run that ran past its
// limit, cli.ExitNoGrant for a run that never started or was lost, 128 plus the number of the signal the verb stopped
// it for, and 1 for any other end.
func (v *commandVerb) exitStatus(state v1.CommandEndState) int {
	switch state {
	case v1.CommandEndState_COMMAND_END_STATE_LIMIT:
		return cli.ExitLimit
	case v1.CommandEndState_COMMAND_END_STATE_NOT_RUN, v1.CommandEndState_COMMAND_END_STATE_LOST:
		return cli.ExitNoGrant
	case v1.CommandEndState_COMMAND_END_STATE_STOPPED:
		if v.stopped != 0 {
			return signalExitBase + int(v.stopped)
		}
		return exitFailure
	case v1.CommandEndState_COMMAND_END_STATE_UNSPECIFIED, v1.CommandEndState_COMMAND_END_STATE_EXITED:
		return exitFailure
	}
	return exitFailure
}

// stop asks orreryd to stop the run for sig, with a reason that names the signal, and then the watch goes on. The first
// signal is recorded before the request, so the run's end that the request causes exits with it. A stop that fails is
// written to stderr; only a write that fails is returned.
func (v *commandVerb) stop(ctx context.Context, sig syscall.Signal) error {
	if v.stopped == 0 {
		v.stopped = sig
	}
	reason := signalName(sig) + " received by orrery command run"
	err := rpcretry.Do(ctx, v.clock, rpcretry.Unavailable, func(callCtx context.Context) error {
		_, callErr := v.commands.StopCommand(callCtx, connect.NewRequest(&v1.StopCommandRequest{
			Id: v.runID, Reason: reason,
		}))
		return errors.Join(callErr)
	})
	if err != nil {
		return v.printf("orrery: command %s stop: %v\n", v.runID, err)
	}
	return nil
}

// printf writes a formatted line to stderr and returns the error of the write.
func (v *commandVerb) printf(format string, args ...any) error {
	_, err := fmt.Fprintf(v.stderr, format, args...)
	return errors.Join(err)
}

// stopSignal returns sig as the signal it is. signal.Notify delivers the signals the verb holds as syscall.Signal
// values.
func stopSignal(sig os.Signal) syscall.Signal {
	num, _ := sig.(syscall.Signal)
	return num
}

// signalName returns the name of a signal the verb stops a run for.
func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGHUP:
		return "SIGHUP"
	default:
		return sig.String()
	}
}

// watchCommand follows the watch of the run runID and sends each event on out, in order, until the run's end is sent or
// done closes. A watch that breaks before its end event is sent on out as a break, and is taken up again from the
// bytes of each stream already received. The wait before each try is on clock and doubles up to commandRetryMax. Tries
// go on until a watch answers and the run ends, with no count of tries.
func watchCommand(
	ctx context.Context,
	clock rpcretry.Clock,
	commands enginev1connect.CommandsClient,
	runID string,
	out chan<- commandMsg,
	done <-chan struct{},
) {
	var got commandOffsets
	backoff := commandRetryBackoff
	for {
		finished, cause := watchOnce(ctx, commands, runID, &got, out, done)
		if finished {
			return
		}
		if !sendCommandMsg(out, done, commandMsg{broke: cause}) {
			return
		}
		select {
		case <-done:
			return
		case <-clock.After(backoff):
		}
		backoff = min(commandRetryGrowth*backoff, commandRetryMax)
	}
}

// watchOnce follows one watch of the run from the offsets got holds, and sends its events on out. It reports whether
// the run's end was sent or done closed, and otherwise why the watch broke.
func watchOnce(
	ctx context.Context,
	commands enginev1connect.CommandsClient,
	runID string,
	got *commandOffsets,
	out chan<- commandMsg,
	done <-chan struct{},
) (bool, error) {
	stream, err := commands.WatchCommand(ctx, connect.NewRequest(&v1.WatchCommandRequest{
		Id: runID, StdoutOffset: got.stdout, StderrOffset: got.stderr,
	}))
	if err != nil {
		return false, errors.Join(err)
	}
	ended, cancelled := false, false
	for !ended && !cancelled && stream.Receive() {
		msg := stream.Msg()
		got.add(msg)
		cancelled = !sendCommandMsg(out, done, commandMsg{event: msg})
		ended = msg.GetEnded() != nil
	}
	cause := errors.Join(stream.Err(), stream.Close())
	if ended || cancelled {
		return true, nil
	}
	if cause == nil {
		cause = errWatchClosed
	}
	return false, cause
}

// add counts the bytes of msg's output into the offset of the stream they were written to. A piece of no known stream
// is not counted, and the verb refuses it as it is written.
func (o *commandOffsets) add(msg *v1.WatchCommandResponse) {
	out := msg.GetOutput()
	switch out.GetStream() {
	case v1.CommandStream_COMMAND_STREAM_STDOUT:
		o.stdout += int64(len(out.GetData()))
	case v1.CommandStream_COMMAND_STREAM_STDERR:
		o.stderr += int64(len(out.GetData()))
	case v1.CommandStream_COMMAND_STREAM_UNSPECIFIED:
	}
}

// sendCommandMsg sends msg on out, and reports false when done closes first.
func sendCommandMsg(out chan<- commandMsg, done <-chan struct{}, msg commandMsg) bool {
	select {
	case out <- msg:
		return true
	case <-done:
		return false
	}
}

// refuseCommand writes why `orrery command run` did not run and returns the error that exits 1.
func refuseCommand(stderr io.Writer, err error) error {
	fmt.Fprintf(stderr, "orrery command run: %v\n", err)
	return statusError{code: exitFailure}
}
