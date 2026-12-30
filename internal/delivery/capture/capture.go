// Package capture runs one command in a worktree and returns what happened in a form that can be retained: bounded,
// with credentials redacted and any gap marked. The caller decides whether the command may run and what it shows.
package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joshsymonds/vada/internal/childproc"
	"github.com/joshsymonds/vada/internal/clock"
)

const (
	// settle is how long a run waits, once its command has exited, for the last output of processes it left behind.
	settle = 2 * time.Second
	// NoExit is the exit code of a command that did not run or whose end was not seen.
	NoExit = -1
	// signalExit plus a signal's number is the exit code of a command that signal ended, as a shell reports it.
	signalExit = 128
)

// Result is what one command did, or, from Sanitize, a text made fit to retain.
type Result struct {
	// Text is the command's standard output and standard error in the order it wrote them, after redaction.
	Text string
	// ExitCode is the command's exit code, or 128 plus the number of the signal that ended it.
	ExitCode int32
	// Truncated is set when Text is not everything the command wrote.
	Truncated bool
	// Redacted is set when a credential was removed from Text.
	Redacted bool
	// Host is the machine the command ran on.
	Host string
}

// Run runs argv, without a shell of its own, in the worktree dir, an absolute path. The command gets no input and a
// reduced environment. A nonzero exit is a result, not an error. Run has no time limit but ctx. When ctx ends first,
// Run stops the command and returns the cause of that end with what the command had written.
//
// Processes the command started are stopped before Run returns. One escapes only by leaving the command's session,
// dropping its environment and losing the parent it came from, all before Run looks. An error with a result says that
// the observation is incomplete or that a process could not be stopped. ExitCode is -1 when there was no exit to see.
func Run(ctx context.Context, dir string, argv []string) (Result, error) {
	return run(ctx, clock.System{}, dir, argv)
}

func run(ctx context.Context, clk clock.Clock, dir string, argv []string) (Result, error) {
	return execute(ctx, clk, dir, argv, Environment{})
}

// Environment supplies the approved overrides after reduction. Private values
// are removed before truncation and before any bytes leave the worker.
type Environment struct {
	// Execution lets a surviving node reap children if their supervisor dies.
	Execution string
	Values    []string
	Private   []string
	Progress  func(Result)
}

// Run applies this checkout's environment to a command.
func (e Environment) Run(ctx context.Context, dir string, argv []string) (Result, error) {
	return execute(ctx, clock.System{}, dir, argv, e)
}

func execute(ctx context.Context, clk clock.Clock, dir string, argv []string, e Environment) (Result, error) {
	unseen := Result{ExitCode: NoExit}
	if err := checkRequest(ctx, dir, argv); err != nil {
		return unseen, err
	}
	host, err := os.Hostname()
	if err != nil {
		return unseen, fmt.Errorf("capture: name this host: %w", err)
	}
	unseen.Host = host
	mark := newMark()
	if e.Execution != "" {
		mark = scheduledMark(e.Execution)
	}
	cmd, err := command(dir, argv, mark, e.Values...)
	if err != nil {
		return unseen, err
	}
	out, childEnd, err := os.Pipe()
	if err != nil {
		return unseen, fmt.Errorf("capture: make the output pipe: %w", err)
	}
	defer out.Close()
	cmd.Stdout, cmd.Stderr = childEnd, childEnd
	var report *os.File
	if e.Execution != "" {
		report, err = wrapLaunch(cmd, e.Execution)
		if err != nil {
			return unseen, errors.Join(err, childEnd.Close())
		}
		defer report.Close()
	}
	waited, err := childproc.Start(cmd)
	// The output ends only once no process holds the pipe's write end, this one included.
	closeErr := childEnd.Close()
	for _, file := range cmd.ExtraFiles {
		closeErr = errors.Join(closeErr, file.Close())
	}
	if err != nil {
		return unseen, fmt.Errorf("capture: start the command: %w", err)
	}

	written := followOutput(out, e)
	tree := processTree{root: cmd.Process.Pid, mark: mark}
	if report != nil {
		tree = scheduledTree(e.Execution)
	}
	seen, runErr := await(ctx, clk, waited, written, tree)
	outErr := written.finish()
	if failure := launchError(report, seen.exit); failure != nil {
		return unseen, errors.Join(failure, runErr, outErr, closeErr)
	}
	got := written.text.result(e.Private...)
	got.Truncated = got.Truncated || !seen.output
	got.Host = host
	got.ExitCode = NoExit
	if seen.exit {
		got.ExitCode = exitCode(cmd.ProcessState)
	}
	return got, errors.Join(runErr, outErr, closeErr)
}

// sight is what a run saw of its command before it stopped the command's processes.
type sight struct {
	// exit is set once the command has been waited for.
	exit bool
	// output is set when every process writing the output had closed it.
	output bool
}

// await waits for the command to exit and for its output to end, and leaves no process of tree running.
func await(
	ctx context.Context, clk clock.Clock, waited <-chan error, written *output, tree processTree,
) (sight, error) {
	var seen sight
	select {
	case err := <-waited:
		if err = waitError(err); err != nil {
			return seen, errors.Join(err, tree.stop())
		}
		seen.exit = true
		select {
		case <-written.ended:
			seen.output = true
		case <-clk.After(settle):
			seen.output = written.writersClosed()
		case <-ctx.Done():
			seen.output = written.writersClosed()
		}
		return seen, tree.stop()
	case <-ctx.Done():
		canceled := fmt.Errorf("capture: the command was stopped: %w", context.Cause(ctx))
		if err := tree.stop(); err != nil {
			// The command itself may be what did not stop, so its exit is not waited for.
			return seen, errors.Join(canceled, err)
		}
		if err := waitError(<-waited); err != nil {
			return seen, errors.Join(canceled, err)
		}
		seen.exit = true
		return seen, canceled
	}
}

// waitError returns err unless it only says that the command exited with a nonzero status or by a signal.
func waitError(err error) error {
	var exit *exec.ExitError
	if err == nil || errors.As(err, &exit) {
		return nil
	}
	return fmt.Errorf("capture: wait for the command: %w", err)
}

// checkRequest refuses a request that would run nothing, or run somewhere the caller did not name.
func checkRequest(ctx context.Context, dir string, argv []string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("capture: the command was not started: %w", context.Cause(ctx))
	}
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("capture: no command was given")
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("capture: worktree %q is not an absolute path", dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("capture: find the worktree: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("capture: worktree %s is not a directory", dir)
	}
	return nil
}

// exitCode returns the exit code of a command that has been waited for.
func exitCode(state *os.ProcessState) int32 {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return signalExit + int32(status.Signal()) //nolint:gosec // a signal's number is below 128
	}
	return int32(state.ExitCode()) //nolint:gosec // an exit status is one byte
}
