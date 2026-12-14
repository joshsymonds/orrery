package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/codex"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/holder"
)

// maxSignal is the highest signal number childStatus looks for. Linux numbers its real-time signals up to 64.
const maxSignal = 64

// maxGateSeconds is the largest --gate-limit, in whole seconds, whose duration fits in a time.Duration.
const maxGateSeconds = math.MaxInt64 / int64(time.Second)

// maxStallPointMicros is the largest --stall-point, in whole microseconds, whose duration fits in a time.Duration.
const maxStallPointMicros = math.MaxInt64 / int64(time.Microsecond)

// runHolder runs `orrery holder --session NAME [--state-dir DIR] [--gate-limit SECONDS [--gate-tail BYTES]] -- PATH
// [ARGS...]`. It runs PATH with ARGS as the session's held child, in the holder's working directory and environment,
// and serves the session's holder socket until the child ends. SIGINT or SIGTERM stops the child first. The session
// lives in the holders directory of the state directory DIR when --state-dir names one, and in the holder package's
// otherwise. A refusal by holder.Run writes its error to stderr and exits 1. When the child ended on its own, the
// holder exits with the child's status, as childStatus gives it. A positive --gate-limit runs the child as a gate with
// that limit in seconds; a gate the limit stopped exits 0, as any child the holder stopped does. --gate-tail BYTES
// keeps that many of the gate's newest output bytes in its exit record, where the default is 8 KiB, and needs
// --gate-limit. --stall-point MICROSECONDS and --stall-point-runs N give the gate's command's stall point and the
// number of passing runs it is read from, which the holder publishes in the gate's pulse, and need --gate-limit too.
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
	if parsed.gateLimit == 0 && getenv(holder.CodexMetadataEnv) == parsed.session &&
		len(parsed.child) >= 3 && parsed.child[1] == "app-server" && parsed.child[2] == "--stdio" {
		metadata = &codex.AccountMetadata{}
	}
	hello, err := holderHello(parsed)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return holdSession(ctx, holder.Config{
		Dir:     dir,
		Session: hello,
		Child: holder.ChildConfig{
			CodexMetadata:   metadata,
			Path:            parsed.child[0],
			Args:            parsed.child[1:],
			GateLimit:       parsed.gateLimit,
			GateTail:        parsed.gateTail,
			GateLimitSignal: parsed.gateLimitSignal,
			StallPoint:      parsed.stallPoint,
			StallPointRuns:  parsed.stallPointRuns,
		},
	}, stderr, holder.Run)
}

// holderHello consumes the private launch marker before the child inherits the environment.
// Only gates can serve a reservation's full holder token instead of the directory session.
func holderHello(parsed holderArgs) (string, error) {
	id, present := os.LookupEnv(enginehost.GateHolderIDEnv)
	if !present {
		return parsed.session, nil
	}
	if err := os.Unsetenv(enginehost.GateHolderIDEnv); err != nil {
		return "", fmt.Errorf("holder: clear gate identity: %w", err)
	}
	if parsed.gateLimit == 0 {
		return parsed.session, nil
	}
	token, err := hex.DecodeString(id)
	if err != nil || len(token) != sha256.Size || hex.EncodeToString(token) != id {
		return "", usagef("holder: invalid %s", enginehost.GateHolderIDEnv)
	}
	return id, nil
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
	session         string
	stateDir        string
	gateLimit       time.Duration
	gateTail        int
	gateLimitSignal string
	stallPoint      time.Duration
	stallPointRuns  int
	// child is PATH followed by its ARGS.
	child []string
}

// parseHolder reads the flags before the separator of orrery holder and takes the child's argv after it. Each refusal
// is a usage error.
func parseHolder(args []string) (holderArgs, error) {
	flagArgs, argv, found := cutCommand(args)
	if !found || len(argv) == 0 {
		return holderArgs{}, usagef(
			"holder: want --session NAME [--state-dir DIR] [--gate-limit SECONDS [--gate-tail BYTES]] -- PATH [ARGS...]",
		)
	}
	flags := flag.NewFlagSet("orrery holder", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	session := flags.String("session", "", "session the holder serves")
	stateDir := flags.String("state-dir", "", "state directory whose holders subdirectory holds the session")
	var gateLimit time.Duration
	flags.Func("gate-limit", "run the child as a gate limited to SECONDS", func(value string) error {
		seconds, err := strconv.ParseInt(value, 10, 64)
		if err != nil || seconds <= 0 || seconds > maxGateSeconds {
			return errors.New("want a positive whole number of seconds")
		}
		gateLimit = time.Duration(seconds) * time.Second
		return nil
	})
	var gateTail int
	flags.Func("gate-tail", "keep the gate's newest BYTES of output, from 1 to the maximum", func(value string) error {
		count, err := strconv.ParseInt(value, 10, 64)
		if err != nil || count <= 0 || count > holder.MaxGateTail {
			return fmt.Errorf("want a whole number of bytes from 1 to %d", holder.MaxGateTail)
		}
		gateTail = int(count)
		return nil
	})
	// --gate-limit-signal is a test seam, hidden from the usage text: the gate's limit is reached when a process opens
	// the FIFO at PATH for writing, in place of the clock.
	var gateLimitSignal string
	flags.Func("gate-limit-signal", "reach the gate's limit when a process opens the FIFO at PATH for writing",
		func(value string) error {
			if value == "" {
				return errors.New("want the path of a FIFO")
			}
			gateLimitSignal = value
			return nil
		})
	stall := stallPointFlags(flags)
	if err := flags.Parse(flagArgs); err != nil {
		return holderArgs{}, usagef("holder: %w", err)
	}
	if flags.NArg() > 0 {
		return holderArgs{}, usagef("holder: unexpected argument %q before --", flags.Arg(0))
	}
	if err := gateFlagNeedsLimit(gateLimit, gateTail, gateLimitSignal, stall.point, stall.runs); err != nil {
		return holderArgs{}, usagef("holder: %v", err)
	}
	if *session == "" {
		return holderArgs{}, usagef("holder: --session is required")
	}
	return holderArgs{
		session:         *session,
		stateDir:        *stateDir,
		gateLimit:       gateLimit,
		gateTail:        gateTail,
		gateLimitSignal: gateLimitSignal,
		stallPoint:      stall.point,
		stallPointRuns:  stall.runs,
		child:           argv,
	}, nil
}

// stallPointArgs is what --stall-point and --stall-point-runs give: the gate's stall point, and the number of passing
// runs it is read from. Each is zero when its flag is not given.
type stallPointArgs struct {
	point time.Duration
	runs  int
}

// stallPointFlags registers --stall-point and --stall-point-runs on flags, which publish the gate's stall point in its
// pulse. The values it returns are set as flags parse.
func stallPointFlags(flags *flag.FlagSet) *stallPointArgs {
	var stall stallPointArgs
	flags.Func("stall-point", "publish the gate's stall point of MICROSECONDS in its pulse", func(value string) error {
		micros, err := strconv.ParseInt(value, 10, 64)
		if err != nil || micros <= 0 || micros > maxStallPointMicros {
			return errors.New("want a positive whole number of microseconds")
		}
		stall.point = time.Duration(micros) * time.Microsecond
		return nil
	})
	flags.Func("stall-point-runs", "the number of passing runs the stall point is read from", func(value string) error {
		runs, err := strconv.Atoi(value)
		if err != nil || runs <= 0 {
			return errors.New("want a positive whole number of runs")
		}
		stall.runs = runs
		return nil
	})
	return &stall
}

// gateFlagNeedsLimit returns the error for a gate flag given without --gate-limit, or nil when every gate flag given
// has its limit.
func gateFlagNeedsLimit(
	gateLimit time.Duration,
	gateTail int,
	gateLimitSignal string,
	stallPoint time.Duration,
	stallPointRuns int,
) error {
	if gateLimit > 0 {
		return nil
	}
	if gateTail > 0 {
		return errors.New("--gate-tail needs --gate-limit")
	}
	if gateLimitSignal != "" {
		return errors.New("--gate-limit-signal needs --gate-limit")
	}
	if stallPoint > 0 {
		return errors.New("--stall-point needs --gate-limit")
	}
	if stallPointRuns > 0 {
		return errors.New("--stall-point-runs needs --gate-limit")
	}
	return nil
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
