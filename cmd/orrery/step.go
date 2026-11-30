package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// notLimitedMessage is the message orreryd sends with a failed_precondition refusal of a resume for a step no usage
// limit holds. It is the text of enginehost.ErrStepNotLimited, which orreryd wraps into that message; the CLI does not
// import the enginehost package.
const notLimitedMessage = "step is not limited"

// The verbs of `orrery step`.
const (
	verbResume = "resume"
	verbStatus = "status"
	verbCheck  = "check"
)

// stepCheckForm names the form of `orrery step check`.
const stepCheckForm = "check ID CHECK [--round N] [--lines N] [--before N] [--match TEXT]"

// stepUsage is the argument list of `orrery step`, as a usage error names it.
const stepUsage = "step: want resume ID, status ID or " + stepCheckForm

// stepCommand is a parsed `orrery step` command line.
type stepCommand struct {
	verb  string        // verbResume, verbStatus or verbCheck
	ids   []string      // the step ids the command names
	check stepCheckArgs // the arguments of step_check, for verbCheck
}

// stepCheckArgs is the arguments of step_check as `orrery step check` sends them: the step's id and the check's name,
// and each of round, lines, before and match only when its flag is given.
type stepCheckArgs struct {
	ID     string `json:"id"`
	Check  string `json:"check"`
	Round  uint32 `json:"round,omitempty"`
	Lines  uint32 `json:"lines,omitempty"`
	Before uint32 `json:"before,omitempty"`
	Match  string `json:"match,omitempty"`
}

// runStep runs `orrery step resume ID`, `orrery step status ID` or `orrery step check ID CHECK` through orreryd's Steps
// service on the session socket beside the daemon socket. Resume writes nothing. Status writes the step's state as one
// line of JSON on stdout, the state-only step object step_status returns. Check writes what step_check returns: the
// check's round, verdict and detail, and a slice of its kept output, so a step session, which has no MCP tools, reads a
// check whole by pages. A refusal by orreryd, or orreryd unreachable, writes the reason to stderr and exits 1. Each call
// orreryd answers Unavailable, or a restart cuts, is retried.
func runStep(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	return runStepWith(ctx, rpcretry.SystemClock{}, opts, args, stdout, stderr, getenv)
}

// runStepWith is runStep with the clock its retries wait on supplied.
func runStepWith(
	ctx context.Context,
	clock rpcretry.Clock,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	cmd, err := parseStep(args)
	if err != nil {
		return err
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return refuseStep(stderr, err)
	}
	sessionSocket := protocol.SessionSocketPath(socket)
	steps := enginev1connect.NewStepsClient(cli.SessionHTTPClient(sessionSocket), cli.SessionBaseURL)
	switch cmd.verb {
	case verbResume:
		err = resumeStep(ctx, clock, steps, cmd.ids[0])
	case verbStatus:
		err = statusStep(ctx, clock, steps, cmd.ids[0], stdout)
	case verbCheck:
		err = checkStep(ctx, clock, steps, cmd.check, stdout)
	}
	if err != nil {
		return refuseStep(stderr, err)
	}
	return nil
}

// parseStep parses the arguments after `orrery step`. Resume and status take exactly the one id their usage names, and
// check takes an id and a check name, then its flags. Any other line is a usage error.
func parseStep(args []string) (stepCommand, error) {
	if len(args) == 0 {
		return stepCommand{}, usagef("%s", stepUsage)
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case verbResume, verbStatus:
		if len(rest) != 1 {
			return stepCommand{}, usagef("step: want %s ID", verb)
		}
		return stepCommand{verb: verb, ids: rest}, nil
	case verbCheck:
		check, err := parseStepCheck(rest)
		if err != nil {
			return stepCommand{}, err
		}
		return stepCommand{verb: verb, check: check}, nil
	default:
		return stepCommand{}, usagef("%s", stepUsage)
	}
}

// parseStepCheck parses the arguments after `orrery step check`: an id and a check name, neither starting with '-',
// then the flags --round, --lines and --before, each a whole number of at most 32 bits, and --match. A flag given is
// sent; one left out takes step_check's default. Any other line is a usage error naming the form.
func parseStepCheck(rest []string) (stepCheckArgs, error) {
	if len(rest) < 2 || strings.HasPrefix(rest[0], "-") || strings.HasPrefix(rest[1], "-") {
		return stepCheckArgs{}, usagef("step: want %s", stepCheckForm)
	}
	flags := flag.NewFlagSet("step check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	args := stepCheckArgs{ID: rest[0], Check: rest[1]}
	flags.Func("round", "the round to read the check in; 0 reads its last round", uint32Flag(&args.Round))
	flags.Func("lines", "the most lines the slice holds; 0 means 40, and above 80 reads 80", uint32Flag(&args.Lines))
	flags.Func("before", "the slice holds the lines numbered below this; 0 means the end", uint32Flag(&args.Before))
	flags.StringVar(&args.Match, "match", "", "keep only the lines that hold this text")
	if err := flags.Parse(rest[2:]); err != nil || flags.NArg() != 0 {
		return stepCheckArgs{}, usagef("step: want %s", stepCheckForm)
	}
	return args, nil
}

// uint32Flag returns the parser of a flag whose value is a whole number that fits in 32 bits, as step_check's numbers
// are, and stores it in dst.
func uint32Flag(dst *uint32) func(string) error {
	return func(value string) error {
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return fmt.Errorf("%q is not a whole number of at most 32 bits: %w", value, err)
		}
		*dst = uint32(n)
		return nil
	}
}

// resumeStep calls Steps.ResumeStep for id and retries as placeHold does. A cut attempt may have resumed the step before
// the connection dropped, so when a later attempt hears that the step is not limited, the step counts as resumed. An
// attempt that never connected sent nothing, so its later "not limited" is the answer and fails as it would at once.
func resumeStep(ctx context.Context, clock rpcretry.Clock, steps enginev1connect.StepsClient, id string) error {
	cut := false
	err := rpcretry.Do(ctx, clock, rpcretry.Unavailable, func(callCtx context.Context) error {
		_, callErr := steps.ResumeStep(callCtx, connect.NewRequest(&v1.ResumeStepRequest{Id: id}))
		if rpcretry.Unavailable(callErr) && !rpcretry.NeverConnected(callErr) {
			cut = true
		}
		return errors.Join(callErr)
	})
	if cut && err != nil && isNotLimited(err) {
		return nil
	}
	return errors.Join(err)
}

// isNotLimited reports whether err is orreryd's failed_precondition refusal that the step is not limited.
func isNotLimited(err error) bool {
	return connect.CodeOf(err) == connect.CodeFailedPrecondition && strings.Contains(err.Error(), notLimitedMessage)
}

// statusStep calls Steps.StepStatus for id, retries an Unavailable answer as step_status does, and writes the step to
// stdout as its step object.
func statusStep(
	ctx context.Context,
	clock rpcretry.Clock,
	steps enginev1connect.StepsClient,
	id string,
	stdout io.Writer,
) error {
	var status *connect.Response[v1.StepStatusResponse]
	err := rpcretry.Do(ctx, clock, rpcretry.Unavailable, func(callCtx context.Context) error {
		var callErr error
		status, callErr = steps.StepStatus(callCtx, connect.NewRequest(&v1.StepStatusRequest{Id: id}))
		return errors.Join(callErr)
	})
	if err != nil {
		return errors.Join(err)
	}
	return writeStep(stdout, status.Msg.GetStep())
}

// checkStep calls step_check with args through stepmcp.CallStepTool, as the MCP server runs it, so its read of
// ReadStepCheck is retried as the tool retries it, and writes the tool's text to stdout. A refusal returns an error
// carrying the tool's text and writes nothing.
func checkStep(
	ctx context.Context,
	clock rpcretry.Clock,
	steps enginev1connect.StepsClient,
	args stepCheckArgs,
	stdout io.Writer,
) error {
	arguments, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("encode step_check arguments: %w", err)
	}
	result, err := stepmcp.CallStepTool(ctx, steps, clock, "step_check", arguments)
	if err != nil {
		return errors.Join(err)
	}
	text := epicText(result)
	if result.IsError {
		return errors.New(text)
	}
	_, err = fmt.Fprintln(stdout, text)
	return errors.Join(err)
}

// writeStep writes step to stdout as its state-only step object, as step_status reports it, on one line.
func writeStep(stdout io.Writer, step *v1.Step) error {
	text, err := stepmcp.StepObject(step)
	if err != nil {
		return errors.Join(err)
	}
	_, err = stdout.Write(append(text, '\n'))
	return errors.Join(err)
}

// refuseStep writes why the command did not finish and returns the error that exits 1.
func refuseStep(stderr io.Writer, err error) error {
	fmt.Fprintf(stderr, "orrery step: %v\n", err)
	return statusError{code: exitFailure}
}
