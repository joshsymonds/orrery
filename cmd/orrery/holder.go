package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/holder"
)

// maxSignal is the highest signal number childStatus looks for. Linux numbers its real-time signals up to 64.
const maxSignal = 64

// runHolder runs `orrery holder --session NAME [--state-dir DIR] -- PATH [ARGS...]`. It runs PATH with ARGS as the
// session's held child, in the holder's working directory and environment, and serves the session's holder socket until
// the child ends. SIGINT or SIGTERM stops the child first. The session lives in the holders directory of the state
// directory DIR when --state-dir names one, and in the holder package's otherwise. A refusal by holder.Run writes its
// error to stderr and exits 1. When the child ended on its own, the holder exits with the child's status, as childStatus
// gives it.
func runHolder(ctx context.Context, args []string, stderr io.Writer, getenv func(string) string) error {
	parsed, err := parseHolder(args)
	if err != nil {
		return err
	}
	holders := filepath.Join(parsed.stateDir, "holders")
	if parsed.stateDir == "" {
		holders, err = holder.HoldersDir(getenv)
		if err != nil {
			return fmt.Errorf("holder: %w", err)
		}
	}
	dir, err := holder.SessionDir(holders, parsed.session)
	if err != nil {
		return usagef("holder: %v", err)
	}
	var metadata holder.CodexMetadata
	if getenv(holder.CodexMetadataEnv) == parsed.session &&
		len(parsed.child) >= 3 && parsed.child[1] == "app-server" && parsed.child[2] == "--stdio" {
		metadata = &codex.AccountMetadata{}
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return holdSession(ctx, holder.Config{
		Dir:     dir,
		Session: parsed.session,
		Child: holder.ChildConfig{
			CodexMetadata: metadata,
			Path:          parsed.child[0],
			Args:          parsed.child[1:],
		},
	}, stderr, holder.Run)
}

// holdSession serves the session that cfg names with run, which is holder.Run outside tests, and gives the exit status
// that runHolder documents. The child's status comes from the exit record run returns: once run has released the
// session lock, a stopper waiting on that lock may already have removed the session's directory with its exit file.
func holdSession(
	ctx context.Context,
	cfg holder.Config,
	stderr io.Writer,
	run func(context.Context, holder.Config) (holder.Exit, error),
) error {
	exit, err := run(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "orrery holder: %v\n", err)
		return statusError{code: exitFailure}
	}
	status, err := childStatus(exit)
	if err != nil {
		fmt.Fprintf(stderr, "orrery holder: %v\n", err)
		return statusError{code: exitFailure}
	}
	if status != exitOK {
		return statusError{code: status}
	}
	return nil
}

// holderArgs is the command line of orrery holder, as parseHolder reads it.
type holderArgs struct {
	session  string
	stateDir string
	// child is PATH followed by its ARGS.
	child []string
}

// parseHolder reads the flags before the separator of orrery holder and takes the child's argv after it. Each refusal
// is a usage error.
func parseHolder(args []string) (holderArgs, error) {
	separator := slices.Index(args, "--")
	if separator < 0 || separator == len(args)-1 {
		return holderArgs{}, usagef("holder: want --session NAME [--state-dir DIR] -- PATH [ARGS...]")
	}
	flags := flag.NewFlagSet("orrery holder", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	session := flags.String("session", "", "session the holder serves")
	stateDir := flags.String("state-dir", "", "state directory whose holders subdirectory holds the session")
	if err := flags.Parse(args[:separator]); err != nil {
		return holderArgs{}, usagef("holder: %w", err)
	}
	if flags.NArg() > 0 {
		return holderArgs{}, usagef("holder: unexpected argument %q before --", flags.Arg(0))
	}
	if *session == "" {
		return holderArgs{}, usagef("holder: --session is required")
	}
	return holderArgs{session: *session, stateDir: *stateDir, child: args[separator+1:]}, nil
}

// childStatus returns the status the holder exits with, from the exit record exit. A child the holder stopped
// exits 0. A child that ended on its own exits with its exit code, or with 128 plus the number of the signal that ended
// it.
func childStatus(exit holder.Exit) (int, error) {
	switch {
	case exit.Reason != holder.ReasonExited:
		return exitOK, nil
	case exit.Signal != "":
		num, sigErr := signalNumber(exit.Signal)
		if sigErr != nil {
			return 0, sigErr
		}
		return 128 + num, nil
	case exit.Code < 0:
		return 0, errors.New("child ended with no exit status")
	default:
		return exit.Code, nil
	}
}

// signalNumber returns the number of the signal that syscall.Signal.String names name.
func signalNumber(name string) (int, error) {
	for sig := syscall.Signal(1); sig <= maxSignal; sig++ {
		if sig.String() == name {
			return int(sig), nil
		}
	}
	return 0, fmt.Errorf("unknown signal %q", name)
}
