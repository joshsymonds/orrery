package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/cli"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/stepmcp"
)

// runsName is the name of the subcommand, as its refusals name it.
const runsName = "runs"

// runsVerbShow is the verb of `orrery runs show`, which prints one run with its tests.
const runsVerbShow = "show"

// runsCommand is a parsed `orrery runs` command line.
type runsCommand struct {
	verb       string // "" for the listing, runsVerbShow for one run
	repository string // the absolute path the listing is limited to, or "" for every repository
	id         int64  // the run a show names
}

// runRuns runs `orrery runs [--repository PATH]` or `orrery runs show ID` through orreryd's Runs service on the session
// socket beside the daemon socket. The listing prints each run on one line, newest first, and when --repository does
// not limit it, under its repository's path. show prints the run's fields, one per line, then its tests, longest first.
// A read is sent again when orreryd answers Unavailable or a restart cuts the call. A refusal by orreryd, or orreryd
// unreachable, writes the reason to stderr and exits 1. A wrong argument exits 2.
func runRuns(
	ctx context.Context,
	opts globals,
	args []string,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	cmd, err := parseRuns(args)
	if err != nil {
		return err
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return refuseRuns(stderr, cmd.verb, err)
	}
	runs := enginev1connect.NewRunsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv)))
	if cmd.verb == runsVerbShow {
		err = showRun(ctx, runs, stdout, cmd.id)
	} else {
		err = listRuns(ctx, runs, stdout, cmd.repository)
	}
	if err != nil {
		return refuseRuns(stderr, cmd.verb, err)
	}
	return nil
}

// parseRuns reads the arguments of `orrery runs`: show ID, or, for the listing, none or --repository PATH.
func parseRuns(args []string) (runsCommand, error) {
	if len(args) > 0 && args[0] == runsVerbShow {
		return parseRunsShow(args[1:])
	}
	return parseRunsList(args)
}

// parseRunsList reads the arguments of the listing: none, or --repository PATH once. The path is made absolute, since
// orreryd resolves no path a caller gives relative to the caller's directory.
func parseRunsList(args []string) (runsCommand, error) {
	flags := flag.NewFlagSet("orrery runs", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	repository := flags.String("repository", "", "the repository whose runs are listed")
	if err := flags.Parse(args); err != nil {
		return runsCommand{}, usagef("runs: %w", err)
	}
	if flags.NArg() != 0 {
		return runsCommand{}, usagef("runs: want [--repository PATH]")
	}
	cmd := runsCommand{}
	if *repository != "" {
		abs, err := filepath.Abs(*repository)
		if err != nil {
			return runsCommand{}, fmt.Errorf("runs: %w", err)
		}
		cmd.repository = abs
	}
	return cmd, nil
}

// parseRunsShow reads the arguments of `orrery runs show`: exactly one ID, which is a number.
func parseRunsShow(args []string) (runsCommand, error) {
	if len(args) != 1 {
		return runsCommand{}, usagef("runs show: want ID")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return runsCommand{}, usagef("runs show: ID is a number, not %q", args[0])
	}
	return runsCommand{verb: runsVerbShow, id: id}, nil
}

// listRuns calls ListRuns for repository, or for every repository when it is empty, and writes the runs. A read is sent
// again when orreryd answers Unavailable or a restart cuts the call.
func listRuns(ctx context.Context, runs enginev1connect.RunsClient, stdout io.Writer, repository string) error {
	listed, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.Unavailable,
		func(callCtx context.Context) (*connect.Response[v1.ListRunsResponse], error) {
			return runs.ListRuns(callCtx, connect.NewRequest(&v1.ListRunsRequest{Repository: repository}))
		})
	if err != nil {
		return err
	}
	return writeRunList(stdout, listed.Msg.GetRuns(), repository == "")
}

// writeRunList writes each run on one line. When headers is set, the runs are grouped under their repository's path,
// which is written on a line of its own: the repositories come in the order their first runs come, and each
// repository's runs keep the order orreryd gives.
func writeRunList(stdout io.Writer, runs []*v1.ProcessRun, headers bool) error {
	repositories := make([]string, 0, len(runs))
	byRepository := make(map[string][]*v1.ProcessRun, len(runs))
	for _, run := range runs {
		repository := run.GetRepository()
		if _, seen := byRepository[repository]; !seen {
			repositories = append(repositories, repository)
		}
		byRepository[repository] = append(byRepository[repository], run)
	}
	var text strings.Builder
	for _, repository := range repositories {
		if headers {
			fmt.Fprintln(&text, orDash(repository))
		}
		for _, run := range byRepository[repository] {
			fmt.Fprintln(&text, runLine(run))
		}
	}
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// runLine returns the line the listing prints for run: its id, kind, end time, duration, exit and machine, then the
// epic, task and step it belongs to, each when set, and its command.
func runLine(run *v1.ProcessRun) string {
	fields := []string{
		strconv.FormatInt(run.GetId(), 10),
		orDash(run.GetKind()),
		runTime(run.GetEndedMs()),
		runDuration(run.GetRunUsec()),
		optionalText(run.Exit),
		orDash(run.GetMachine()),
	}
	if run.GetEpic() != "" {
		fields = append(fields, "change="+run.GetEpic())
	}
	if run.GetTask() != "" {
		fields = append(fields, "task="+run.GetTask())
	}
	if run.GetStep() != "" {
		fields = append(fields, "step="+run.GetStep())
	}
	return strings.Join(append(fields, runCommandText(run)), " ")
}

// showRun calls GetRun for id and writes the run with its tests. A read is sent again when orreryd answers Unavailable
// or a restart cuts the call.
func showRun(ctx context.Context, runs enginev1connect.RunsClient, stdout io.Writer, id int64) error {
	got, err := evidenceCall(ctx, rpcretry.SystemClock{}, rpcretry.Unavailable,
		func(callCtx context.Context) (*connect.Response[v1.GetRunResponse], error) {
			return runs.GetRun(callCtx, connect.NewRequest(&v1.GetRunRequest{Id: id}))
		})
	if err != nil {
		return err
	}
	if got.Msg.GetRun() == nil {
		return fmt.Errorf("orreryd sent no run for id %d", id)
	}
	return writeRun(stdout, got.Msg.GetRun(), got.Msg.GetTests())
}

// writeRun writes run as `orrery runs show` prints it: its id, then each field on a line of its own, a dash for a field
// the run does not have. Then the tests, longest first, one line each: duration, outcome, package and name.
func writeRun(stdout io.Writer, run *v1.ProcessRun, tests []*v1.ProcessRunTest) error {
	var text strings.Builder
	fmt.Fprintf(&text, "run %d\n", run.GetId())
	fmt.Fprintf(&text, "kind %s\n", orDash(run.GetKind()))
	fmt.Fprintf(&text, "repository %s\n", orDash(run.GetRepository()))
	fmt.Fprintf(&text, "change %s\n", orDash(run.GetEpic()))
	fmt.Fprintf(&text, "task %s\n", orDash(run.GetTask()))
	fmt.Fprintf(&text, "step %s\n", orDash(run.GetStep()))
	fmt.Fprintf(&text, "gate %s\n", orDash(run.GetGate()))
	fmt.Fprintf(&text, "round %d\n", run.GetRound())
	fmt.Fprintf(&text, "host %s\n", orDash(run.GetHost()))
	fmt.Fprintf(&text, "command %s\n", runCommandText(run))
	fmt.Fprintf(&text, "command key %s\n", orDash(run.GetCommandKey()))
	fmt.Fprintf(&text, "workspace %s\n", orDash(run.GetWorkspace()))
	fmt.Fprintf(&text, "revision %s\n", orDash(run.GetRevision()))
	fmt.Fprintf(&text, "started %s\n", runTime(run.GetStartedMs()))
	fmt.Fprintf(&text, "ended %s\n", runTime(run.GetEndedMs()))
	fmt.Fprintf(&text, "duration %s\n", runDuration(run.GetRunUsec()))
	fmt.Fprintf(&text, "exit %s\n", optionalText(run.Exit))
	fmt.Fprintf(&text, "killed %s\n", optionalText(run.Killed))
	fmt.Fprintf(&text, "cpu usec %s\n", optionalText(run.CpuUsec))
	fmt.Fprintf(&text, "peak bytes %s\n", optionalText(run.PeakBytes))
	fmt.Fprintf(&text, "host load start %s\n", optionalText(run.HostLoadStart))
	fmt.Fprintf(&text, "host load end %s\n", optionalText(run.HostLoadEnd))
	fmt.Fprintf(&text, "machine %s\n", orDash(run.GetMachine()))
	fmt.Fprintf(&text, "machine instance %s\n", orDash(run.GetMachineInstance()))
	fmt.Fprintf(&text, "machine load start %s\n", optionalText(run.MachineLoadStart))
	fmt.Fprintf(&text, "machine load end %s\n", optionalText(run.MachineLoadEnd))
	fmt.Fprintf(&text, "output %s\n", orDash(run.GetOutput()))
	fmt.Fprintf(&text, "tests %d\n", len(tests))
	longest := slices.Clone(tests)
	slices.SortStableFunc(longest, longestTestFirst)
	for _, test := range longest {
		fmt.Fprintf(&text, "%s %s %s %s\n", usecDuration(test.GetDurationUsec()), orDash(test.GetOutcome()),
			orDash(test.GetPackage()), orDash(test.GetName()))
	}
	_, err := io.WriteString(stdout, text.String())
	return errors.Join(err)
}

// longestTestFirst orders tests from the longest to the shortest. Tests that take as long keep the order they came in.
func longestTestFirst(a, b *v1.ProcessRunTest) int {
	return cmp.Compare(b.GetDurationUsec(), a.GetDurationUsec())
}

// runCommandText returns the command run was, as the listing and show print it: its argv joined by spaces, or else its
// command text. Each newline in it is written as \n, so the command stays on one line.
func runCommandText(run *v1.ProcessRun) string {
	text := run.GetCommand()
	if argv := run.GetArgv(); len(argv) > 0 {
		text = strings.Join(argv, " ")
	}
	return orDash(strings.NewReplacer("\n", `\n`, "\r", `\r`).Replace(text))
}

// runTime returns unix milliseconds as the UTC time, in RFC 3339, that the listing and show print. It returns a dash
// for zero, which is a time not known.
func runTime(unixMilli int64) string {
	if unixMilli == 0 {
		return "-"
	}
	return time.UnixMilli(unixMilli).UTC().Format(time.RFC3339)
}

// runDuration returns the run's duration in microseconds, as the listing and show print it. It returns a dash for zero,
// which is a duration not known.
func runDuration(usec int64) string {
	if usec == 0 {
		return "-"
	}
	return usecDuration(usec)
}

// usecDuration returns usec microseconds as a duration, such as 1.5s.
func usecDuration(usec int64) string {
	return (time.Duration(usec) * time.Microsecond).String()
}

// optionalText returns the value v points to as text, or a dash when v is nil, a value the run does not have.
func optionalText[T any](v *T) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprint(*v)
}

// refuseRuns writes why the verb of `orrery runs` did not happen and returns the error that exits 1. verb is "" for the
// listing.
func refuseRuns(stderr io.Writer, verb string, err error) error {
	what := runsName
	if verb != "" {
		what += " " + verb
	}
	fmt.Fprintf(stderr, "orrery %s: %v\n", what, err)
	return statusError{code: exitFailure}
}
