// Command vada is the Vada CLI. It owns the command line: the global flags before the subcommand, the exit codes,
// and the dispatch of each subcommand. It handles serve, gateway, node, desk, mcp, tool, delivery, roles, routes, holder,
// help, version and tmux-conf itself, and the tmux commands open, debug, shell and tree, which act on the tmux server the
// global flags name. hook runs internal/hook, and events, notices, session, usage, list, seen and send run their
// handlers in internal/cli.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/archive"
	"github.com/joshsymonds/vada/internal/cli"
	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/conversation"
	"github.com/joshsymonds/vada/internal/delivery"
	"github.com/joshsymonds/vada/internal/desk"
	"github.com/joshsymonds/vada/internal/deskstream"
	"github.com/joshsymonds/vada/internal/eval"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/gen/vada/engine/v1/enginev1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/vada/internal/gen/vada/v1/vadav1connect"
	"github.com/joshsymonds/vada/internal/help"
	"github.com/joshsymonds/vada/internal/hook"
	"github.com/joshsymonds/vada/internal/language"
	"github.com/joshsymonds/vada/internal/ledger"
	"github.com/joshsymonds/vada/internal/open"
	"github.com/joshsymonds/vada/internal/picker"
	"github.com/joshsymonds/vada/internal/protocol"
	"github.com/joshsymonds/vada/internal/providercli"
	"github.com/joshsymonds/vada/internal/push"
	"github.com/joshsymonds/vada/internal/rpcretry"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/shell"
	"github.com/joshsymonds/vada/internal/stepmcp"
	"github.com/joshsymonds/vada/internal/store"
	"github.com/joshsymonds/vada/internal/summary"
	"github.com/joshsymonds/vada/internal/telemetry"
	"github.com/joshsymonds/vada/internal/tmuxconf"
	"github.com/joshsymonds/vada/internal/tmuxctl"
	"github.com/joshsymonds/vada/internal/tui"
	"github.com/joshsymonds/vada/internal/webui"
)

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
	exitRefused = 3
)

// anthropicBaseURLEnv names the variable that carries the session's base URL, such as an Anthropic-format proxy's.
const anthropicBaseURLEnv = "ANTHROPIC_BASE_URL"

// Serve timeouts. Request headers must arrive within serveHeaderTimeout, and shutdown waits at most
// serveShutdownTimeout for requests in flight.
const (
	serveHeaderTimeout   = 10 * time.Second
	serveShutdownTimeout = 5 * time.Second
)

// The stderr lines serve writes once its listeners are bound start with these, before the bound address: the metrics
// line, when --metrics-listen is set, comes first, and the API line last.
const (
	serveListeningPrefix        = "vada serve: listening on "
	serveMetricsListeningPrefix = "vada serve: metrics listening on "
)

const usageText = `usage: vada [-L NAME | -S PATH] [--socket PATH] SUBCOMMAND [ARGS]

global flags, before the subcommand:
  -L NAME         tmux server by name (tmux -L)
  -S PATH         tmux server by socket path (tmux -S); not together with -L
  --socket PATH   vadad socket (default VADA_SOCKET, then $XDG_RUNTIME_DIR/vada/vadad.sock)

subcommands:
  eval plan|run|resume|blind|judge|compare --config FILE [--dir DIR]  native evaluation campaigns (docs/eval.md)
  eval scenarios --dir DIR [--paired]          create synthetic evaluation cases
  eval pooled --input FILE                     score one adjudicated specialist pool offline
  eval calibrate --input FILE                  fit and evaluate judge thresholds offline
  eval questions --input FILE --model ID [--live --max-questions N]  preview or grade evidence
  hook                                          no-op kept for one release; use hook cron
  notices                                       print desk notices as JSON lines on stdout; runs until stdin ends
  desk --sound FILE [--host HOST]...            show each notice as a popup and play FILE with it, from this machine
                                                and each HOST's notices, until SIGINT or SIGTERM
  list --json                                   print the panes of the tmux server as a JSON array
  events --url URL [--after N] [--follow]       print the event stream of serve as JSON lines
  usage --url URL [--days N] [--json]           print the LLM requests of serve's ledger over the last N days (7)
                                                by model, session kind and step role, with their list cost
  session [--url URL] VERB ...                  run a session VERB below through serve at URL, not vadad's socket
  goal list|get|set|pause|resume|cancel|extend [SESSION] [--duration 2h] [--deadline RFC3339] [--token-budget N] [--at-limit TEXT] [OBJECTIVE]
                                                inspect or control an execution Goal
  session move ID --host HOST [--harness HARNESS] [--model MODEL]  move or replace a session on the controller socket
  session inspect ID                            show actual and desired session placement
  session start [--host HOST] [--harness claude|codex|antigravity|muse] [--model MODEL] DIR PROMPT
                                                start a headless session in DIR and print its id
                                                local start takes --goal OBJECTIVE and the optional Goal bounds
                                                Without --host, use the hosts.toml default, or the controller
                                                if no default is set. DIR must exist on the selected host.
  session say ID TEXT                           send TEXT to a session
  session answer ID REQUEST_ID ANSWER           answer a session's open question
  session interrupt ID                          stop a session's current turn
  session stop ID                               end a session's process
  session seen ID                               mark a session's conversation as read
  session watch ID                              print a session's events as JSON lines until it ends
  seen --pane ID [--focus]                      mark a pane seen
  send --pane ID [--expect-question H] (--text T | --keys K...)
                                                send text or keys to a pane; --keys must be last
  debug summarize --pane ID --transcript PATH [--claude PATH]
                                                write a pane's summary and label
  debug queue-replay --before TIME [--root DIR]
                                                print the queue replay counts over the transcripts under DIR
  shell --dir DIR --client TTY                  open DIR's shell popup on the client at TTY
  tree --client TTY                             show the pane tree on the client at TTY; N picks a pane
  open [--remote] [--intent TEXT] [ARGS...]     switch to the plan for ARGS, or to the picker; attach outside tmux
  tmux-conf [--binary PATH]                     print the Vada tmux plugin for PATH, or for this binary
  help [--html]                                 print the help card for the tmux server, or the HTML page with --html
  version                                       print the commit of the installed Vada build, or unknown
  mcp [--step]                                  serve the Vada tools over MCP on stdio until stdin closes;
                                                --step serves only the step tools, for a step session
  tool NAME                                     run the tool NAME with its JSON arguments on stdin, and print its
                                                result; tool --help lists the tools and their descriptions, and
                                                tool NAME --help the tool's input schema
  run [--host HOST] [--id ID] [--async] -- ARGV run on the current or named host and print a JSON receipt
                                                add --schedule for .vada.toml defaults or --cpus N --memory-mib N
                                                cite the conversation request with --owner-instruction TEXT on first use
                                                add --reuse to accept equivalent scheduled work
                                                for Director evidence add --design-id ID --generation N --revision ID
  run --id ID [--await] [--cancel]              retrieve or cancel the command
  delivery tell DESIGN GENERATION OPERATION     read an owner message for the Director from stdin
  delivery move DESIGN --host HOST              place future Design work on a configured host
  delivery recover EXECUTION [--restore]        print what this host knows of a guarded command while no controller
                                                answers; --restore puts the earlier state back now
  delivery agree|control|guide|inspect|fleet          run one of the owner's delivery operations with its JSON request on stdin,
                                                and print the JSON response; refused inside a Vada session
  roles [--file PATH]                           print each role of the role file, sorted by name, with its harness,
                                                model, effort, prompt, tools, and the arguments its step runs with
  routes import FILE                            store the routes file FILE as the route registry, replacing
                                                every stored route; print the seat and context counts it stores
  holder --session NAME [--state-dir DIR] -- PATH [ARGS...]
                                                run PATH as one session's held child and serve its holder socket
                                                until the child ends
  serve --listen ADDR --allow-login LOGIN [--allow-login LOGIN]... [--push-host HOST]...
        [--metrics-listen ADDR] [--fleet-secret FILE]
                                                serve the HTTP API on a loopback address until SIGINT or SIGTERM
                                                with --metrics-listen, also /metrics on a second loopback address
                                                with --fleet-secret, the file holding the secret each hosts.toml agent takes
  gateway [--listen ADDR] [--capacity N]        serve the Claude gateway on loopback ADDR until SIGINT or SIGTERM
                                                allow N concurrent upstream requests (default 34), others wait in order
  node --controller NAME --relay HOST:PORT --secret-file PATH [--root DIR]...
        [--holder-scope PATH]
                                                run the host of the controller NAME, which takes its work through the
                                                relay at HOST:PORT with the fleet secret in PATH, until SIGINT or SIGTERM
  node --controller NAME --session-socket PATH [--root DIR]... [--holder-scope PATH]
                                                run the host of the controller NAME on the controller's own machine,
                                                which takes its work through the controller's sessions.sock at PATH,
                                                an absolute path, until SIGINT or SIGTERM
`

// usageError is a command line refused before any work. It exits 2 and prints the usage text.
type usageError struct {
	msg string
	// cause is the error the message wraps with %w, such as flag.ErrHelp, or nil.
	cause error
}

func (e usageError) Error() string {
	return e.msg
}

// Unwrap returns the error the message wraps, so a help flag's flag.ErrHelp is found through it.
func (e usageError) Unwrap() error {
	return e.cause
}

// usagef returns a usageError with the formatted message.
func usagef(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	return usageError{msg: err.Error(), cause: errors.Unwrap(err)}
}

// statusError is a command that ended with a status of its own. What it wanted said is already written, so report
// returns the status without a message.
type statusError struct {
	code int
}

func (e statusError) Error() string {
	return fmt.Sprintf("exit status %d", e.code)
}

// toolName is the name of the subcommand that runs one tool of the tool table.
const toolName = "tool"

// routesName is the name of the subcommand that imports a routes file as the route registry.
const routesName = "routes"

// globals holds the flags that come before the subcommand, and the clock the retries of the commands that take one wait
// on, which run sets.
type globals struct {
	server       tmuxctl.Server // -L and -S
	daemonSocket string         // --socket
	clock        rpcretry.Clock
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == delivery.WorkerFlag {
		if delivery.Worker() != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run executes one vada command line and returns its exit code. Its retries wait on the clock VADA_CLOCK names, or on
// the wall clock when it is unset.
func run(args []string, stdin *os.File, stdout, stderr io.Writer, getenv func(string) string) int {
	retryClock, err := clock.FromEnv(getenv)
	if err != nil {
		return report(stdout, stderr, err)
	}
	return runWithClock(args, stdin, stdout, stderr, getenv, retryClock)
}

// runWithClock is run with the clock its retries wait on supplied.
func runWithClock(
	args []string,
	stdin *os.File,
	stdout, stderr io.Writer,
	getenv func(string) string,
	clock rpcretry.Clock,
) int {
	opts, rest, err := parseGlobal(args)
	opts.clock = clock
	if err == nil && asksHelp(rest) {
		return report(stdout, stderr, flag.ErrHelp)
	}
	if err == nil && len(rest) > 0 {
		return report(stdout, stderr, dispatch(context.Background(), opts, rest, stdin, stdout, stderr, getenv))
	}
	// A hook must never fail a Claude Code turn. A refused command line that names hook exits 0 silently
	// and forwards nothing, except that a refused `hook cron` still answers its call with a deny.
	if slices.Contains(args, "hook") {
		if err != nil && namesHookCron(args) {
			hookCron(stdin, stdout, stderr, unreachableCrons{err: err})
		}
		return exitOK
	}
	if err != nil {
		return report(stdout, stderr, err)
	}
	return report(stdout, stderr, usagef("no subcommand"))
}

// report prints err to stderr and returns the exit code it maps to. A nil err exits 0 silently. A help flag is a
// request for the usage, which goes to stdout, and exits 0.
func report(stdout, stderr io.Writer, err error) int {
	var usage usageError
	var status statusError
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usageText)
		return exitOK
	case errors.As(err, &usage):
		fmt.Fprintf(stderr, "vada: %s\n%s", usage.msg, usageText)
		return exitUsage
	case errors.Is(err, cli.ErrUsage):
		fmt.Fprintf(stderr, "vada: %v\n%s", err, usageText)
		return exitUsage
	case errors.Is(err, cli.ErrQuestionRefused):
		fmt.Fprintf(stderr, "vada: %v\n", err)
		return exitRefused
	case errors.As(err, &status):
		return status.code
	default:
		fmt.Fprintf(stderr, "vada: %v\n", err)
		return exitFailure
	}
}

// parseGlobal reads the flags before the subcommand and returns them with the remaining arguments.
func parseGlobal(args []string) (globals, []string, error) {
	cmd, err := protocol.ParseCommand(args)
	if err != nil {
		return globals{}, nil, usagef("%w", err)
	}
	g := globals{server: tmuxctl.Server{Name: cmd.Name, Socket: cmd.Socket}, daemonSocket: cmd.DaemonSocket}
	return g, cmd.Args, nil
}

// dispatch runs the subcommand named by rest[0] with the arguments after it.
func dispatch(ctx context.Context, opts globals, rest []string, stdin *os.File, stdout, stderr io.Writer,
	getenv func(string) string) error {
	name, args := rest[0], rest[1:]
	switch name {
	case "language-hook":
		return errors.Join(language.Hook(ctx, getenv("VADA_LANGUAGE_ROOT"), stdin, stdout))
	case "hook":
		runHook(opts, args, stdin, stdout, stderr, getenv)
		return nil
	case "tmux-conf":
		return tmuxConf(args, stdout)
	case "help":
		return helpCommand(ctx, opts.server, args, stdout, getenv)
	case "serve":
		return runServe(ctx, opts, args, getenv, stderr)
	case "events":
		return errors.Join(cli.Events(ctx, args, stdout))
	case "notices":
		return runNotices(ctx, opts, args, stdin, stdout, getenv)
	case "desk":
		return runDesk(ctx, opts, args)
	case "mcp":
		return runMCP(ctx, opts, args, stdin, stdout, getenv)
	case routesName, "gateway", "node", toolName, deliveryName, "run":
		return serviceCommand(ctx, opts, name, args, stdin, stdout, stderr, getenv)
	case "holder":
		return runHolder(ctx, args, stderr, getenv)
	case "goal":
		return runGoal(ctx, opts, args, stdout, stderr, getenv)
	case "session":
		return runSession(ctx, opts, args, stdout, getenv)
	default:
		return dispatchLocal(ctx, opts, name, args, stdin, stdout, getenv)
	}
}

// dispatchLocal runs provider-bridge, usage, roles and version, which need no tmux server and no daemon, and passes any
// other name on to dispatchTmux.
func dispatchLocal(
	ctx context.Context,
	opts globals,
	name string,
	args []string,
	stdin *os.File,
	stdout io.Writer,
	getenv func(string) string,
) error {
	switch name {
	case "provider-bridge":
		return errors.Join(providercli.Serve(ctx, getenv(providercli.ConfigEnv), stdin, stdout))
	case "eval":
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		return errors.Join(eval.Command(ctx, args, stdout, getenv))
	case "usage":
		return errors.Join(cli.Usage(ctx, args, stdout, time.Now))
	case "roles":
		return rolesCommand(args, stdout, getenv)
	case "version":
		return versionCommand(args, stdout)
	}
	return dispatchTmux(ctx, opts, name, args, stdin, stdout, getenv)
}

// asksHelp reports whether rest, a subcommand and its arguments, asks for the usage: a help flag as the subcommand's
// first argument, or, for a subcommand that takes a verb, as the verb's first argument. A help flag any later is left
// to the command, where it may be text or part of an argv it runs, and commands that parse flags return flag.ErrHelp
// for one among them. hook reads none, since a hook prints nothing, and tool answers its own help flags, since its
// --help lists the tools and its NAME --help describes one.
func asksHelp(rest []string) bool {
	if len(rest) < 2 || rest[0] == "hook" || rest[0] == toolName {
		return false
	}
	return isHelpFlag(rest[1]) || len(rest) > 2 && takesVerb(rest[0]) && isHelpFlag(rest[2])
}

// isHelpFlag reports whether arg asks for the usage, as the flag package reads -h, -help and --help.
func isHelpFlag(arg string) bool {
	switch arg {
	case "-h", "-help", "--help":
		return true
	}
	return false
}

// takesVerb reports whether subcommand name's first argument names a verb, such as session start, so the verb's first
// argument is an id, a file or a flag, never free text.
func takesVerb(name string) bool {
	switch name {
	case "session", routesName, "debug", deliveryName, "eval":
		return true
	}
	return false
}

// dispatchTmux runs the subcommand named name when it works on the tmux server named by opts, and refuses any other
// name as unknown.
func dispatchTmux(ctx context.Context, opts globals, name string, args []string, stdin *os.File, stdout io.Writer,
	getenv func(string) string) error {
	switch name {
	case "open", "list", "seen", "send", "debug", "shell", "tree":
		return tmuxCommand(ctx, opts, name, args, stdin, stdout, getenv)
	default:
		return usagef("unknown subcommand %q", name)
	}
}

// cronWait is how long `vada hook cron` waits for vadad's answer before it denies the call.
const cronWait = 5 * time.Second

// runHook runs `vada hook`, a no-op kept for one release, and `vada hook cron`, which answers the cron tool call on
// stdin. Plain hook reads its stdin to the end and prints nothing, and exits 0 whatever happens.
func runHook(opts globals, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) {
	if len(args) == 0 || args[0] != "cron" {
		// A read that fails has nowhere to report, since the hook prints nothing and never fails a turn.
		_, _ = io.Copy(io.Discard, stdin)
		return
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		hookCron(stdin, stdout, stderr, unreachableCrons{err: err})
		return
	}
	hookCron(stdin, stdout, stderr, enginev1connect.NewCronsClient(
		cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL,
		connect.WithInterceptors(stepmcp.CallerInterceptor(getenv))))
}

// namesHookCron reports whether args name the `hook cron` subcommand.
func namesHookCron(args []string) bool {
	i := slices.Index(args, "hook")
	return i >= 0 && i+1 < len(args) && args[i+1] == "cron"
}

// hookCron has client take the cron call on stdin and writes the hook's decision to stdout. A decision that cannot be
// written is reported on stderr, and the command still exits 0, since a hook never fails a turn.
func hookCron(stdin io.Reader, stdout, stderr io.Writer, client enginev1connect.CronsClient) {
	if err := hook.Cron(context.Background(), stdin, stdout, client, cronWait); err != nil {
		fmt.Fprintf(stderr, "vada: hook cron: %v\n", err)
	}
}

// unreachableCrons is the client of a `vada hook cron` that cannot name vadad. Each call fails with err, so the
// hook denies it and names err.
type unreachableCrons struct {
	err error
}

// CronCall fails with the cause the client was built with.
func (c unreachableCrons) CronCall(
	context.Context, *connect.Request[v1.CronCallRequest],
) (*connect.Response[v1.CronCallResponse], error) {
	return nil, c.err
}

// serviceCommand runs routes, which imports a routes file through vadad, tool, which runs a tool of the tool table,
// delivery, which carries the owner's delivery operations, gateway, which serves the Claude traffic gateway, and node,
// which runs a host. They are dispatched here only to keep
// dispatch under its complexity limit.
func serviceCommand(
	ctx context.Context,
	opts globals,
	name string,
	args []string,
	stdin *os.File,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	switch name {
	case toolName:
		return runTool(ctx, opts, args, stdin, stdout, stderr, getenv)
	case "run":
		return placedRun(ctx, opts, args, stdout, stderr, getenv)
	case deliveryName:
		return runDelivery(ctx, opts, args, stdin, stdout, getenv)
	case routesName:
		return runRoutes(ctx, opts, args, stdout, getenv)
	case "gateway":
		return runGateway(ctx, args, stderr, getenv)
	case "node":
		return runNode(ctx, opts, args, stderr, getenv)
	default:
		return fmt.Errorf("vada: %s is not a command serviceCommand runs", name)
	}
}

// tmuxCommand runs a subcommand that talks to the tmux server named by opts: open, or one of runTmux's commands.
func tmuxCommand(ctx context.Context, opts globals, name string, args []string, stdin *os.File, stdout io.Writer,
	getenv func(string) string) error {
	client, err := tmuxctl.New(opts.server)
	if err != nil {
		return fmt.Errorf("tmux server: %w", err)
	}
	if name == "open" {
		return openCommand(ctx, client, opts.server, args, stdin, stdout, getenv)
	}
	return runTmux(ctx, client, name, args, stdin, stdout, getenv, seenReporter(opts.daemonSocket, getenv))
}

// runSession runs `vada session` with the daemon socket, which names the session socket beside it, unless the
// command names serve with --url.
func runSession(ctx context.Context, opts globals, args []string, stdout io.Writer, getenv func(string) string) error {
	daemonSocket := ""
	if !viaServeURL(args) {
		socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
		if err != nil {
			return fmt.Errorf("session: %w", err)
		}
		daemonSocket = socket
	}
	return errors.Join(cli.SessionWithClock(ctx, opts.clock, daemonSocket, args, stdout, getenv))
}

// runNotices runs `vada notices` against the notices socket beside the daemon socket.
func runNotices(ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer,
	getenv func(string) string) error {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return fmt.Errorf("notices: %w", err)
	}
	return errors.Join(cli.Notices(ctx, deskstream.SocketPath(socket), args, stdin, stdout))
}

// runDesk runs `vada desk`. It keeps this machine's notice stream and each --host's open, shows each notice as a
// popup that plays --sound, and returns nil on SIGINT or SIGTERM once the streams have closed.
func runDesk(ctx context.Context, opts globals, args []string) error {
	flags := flag.NewFlagSet("vada desk", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sound := flags.String("sound", "", "sound file played with each popup")
	var hosts listFlag
	flags.Var(&hosts, "host", "host whose notice stream the desk keeps, repeatable")
	if err := flags.Parse(args); err != nil {
		return usagef("desk: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("desk: unexpected argument %q", flags.Arg(0))
	}
	if *sound == "" {
		return usagef("desk: --sound is required")
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("desk: %w", err)
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err = desk.Run(ctx, desk.Config{
		Binary: executable,
		Socket: opts.daemonSocket,
		Hosts:  hosts,
		Sound:  *sound,
		Clock:  desk.SystemClock{},
		Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	if err != nil {
		return fmt.Errorf("desk: %w", err)
	}
	return nil
}

// viaServeURL reports whether a command line names serve with --url, which needs no daemon socket.
func viaServeURL(args []string) bool {
	return len(args) > 0 && args[0] == "--url"
}

// listFlag is a repeatable string flag. It collects the values in the order given.
type listFlag []string

// String implements flag.Value.
func (l *listFlag) String() string {
	return strings.Join(*l, ",")
}

// Set implements flag.Value.
func (l *listFlag) Set(value string) error {
	*l = append(*l, value)
	return nil
}

// openServeStores returns the push store that registration writes and the pooled reader of vadad's store file that
// List reads. Both resolve their paths from getenv. The caller closes the reader.
func openServeStores(getenv func(string) string, pushHosts []string) (*push.Store, *store.Reader, error) {
	storePath, err := push.DefaultStorePath(getenv)
	if err != nil {
		return nil, nil, fmt.Errorf("push store: %w", err)
	}
	pushStore, err := push.NewStore(storePath, pushHosts)
	if err != nil {
		return nil, nil, fmt.Errorf("push store: %w", err)
	}
	dbPath, err := store.Path(getenv)
	if err != nil {
		return nil, nil, fmt.Errorf("store: %w", err)
	}
	return pushStore, store.NewPooledReader(dbPath), nil
}

// runMCP runs `vada mcp`, which serves the tools of the tool table over MCP on stdin and stdout until stdin closes.
// With --step it serves only the table's step tools, for a step session. A delivery session's table holds the delivery
// tools alone, with --step or without. Any other argument is a usage error. The tools
// call the services on the session socket beside the daemon socket, so the command opens no listener and no store.
func runMCP(ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer,
	getenv func(string) string) error {
	stepOnly := len(args) == 1 && args[0] == "--step"
	if len(args) > 0 && !stepOnly {
		return usagef("mcp takes no arguments but --step")
	}
	table, err := newToolTable(opts, getenv)
	if err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	toolServer := table.Server()
	if stepOnly {
		toolServer = table.StepServer()
	}
	if err := toolServer.Serve(ctx, stdin, stdout); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}

// serveOptions is the parsed command line of `vada serve`. controlTimeout is the --control-timeout test seam: the
// bound of each call serve forwards to vadad, or zero for the server's default.
type serveOptions struct {
	listen         string
	metricsListen  string
	logins         listFlag
	pushHosts      listFlag
	fleetSecret    string
	controlTimeout time.Duration
}

// parseServeFlags parses the arguments of `vada serve`. --listen and at least one --allow-login are required, and no
// --push-host gives the default push host. --control-timeout is a test seam the usage text does not list: a test that
// runs serve as a binary bounds its forwards to vadad with a duration no passing run reaches, so that a forward a
// loaded machine carries out slowly is not cut off as late. A negative one is a usage error.
func parseServeFlags(args []string) (serveOptions, error) {
	flags := flag.NewFlagSet("vada serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var parsed serveOptions
	flags.StringVar(&parsed.listen, "listen", "", "loopback address to serve on")
	flags.StringVar(&parsed.metricsListen, "metrics-listen", "", "loopback address to serve /metrics on")
	flags.Var(&parsed.logins, "allow-login", "Tailscale login the API admits, repeatable")
	flags.Var(&parsed.pushHosts, "push-host", "push relay host a subscription may name, repeatable")
	flags.StringVar(&parsed.fleetSecret, "fleet-secret", "",
		"file that holds the fleet secret of the hosts.toml agents")
	flags.DurationVar(&parsed.controlTimeout, "control-timeout", 0,
		"test seam: bound of each call forwarded to vadad, in place of the default")
	if err := flags.Parse(args); err != nil {
		return serveOptions{}, usagef("serve: %w", err)
	}
	switch {
	case flags.NArg() > 0:
		return serveOptions{}, usagef("serve: unexpected argument %q", flags.Arg(0))
	case parsed.listen == "":
		return serveOptions{}, usagef("serve: --listen is required")
	case len(parsed.logins) == 0:
		return serveOptions{}, usagef("serve: at least one --allow-login is required")
	case parsed.controlTimeout < 0:
		return serveOptions{}, usagef("serve: --control-timeout must not be negative")
	}
	if len(parsed.pushHosts) == 0 {
		parsed.pushHosts = listFlag{push.DefaultPushHost}
	}
	return parsed, nil
}

// runServe runs `vada serve`. It serves the HTTP API for the tmux server named by opts on the loopback address
// --listen until SIGINT or SIGTERM, then shuts down and returns nil. With --metrics-listen it also serves /metrics on
// that loopback address.
func runServe(ctx context.Context, opts globals, args []string, getenv func(string) string,
	stderr io.Writer) (err error) {
	parsed, err := parseServeFlags(args)
	if err != nil {
		return err
	}
	tmux, err := tmuxctl.New(opts.server)
	if err != nil {
		return fmt.Errorf("tmux server: %w", err)
	}
	pushStore, sessions, err := openServeStores(getenv, parsed.pushHosts)
	if err != nil {
		return err
	}
	// The reader holds connections to the store until it is closed, so it closes once serve has stopped. The close runs
	// on every return below, so a serve that fails before it listens closes it too, and its error joins the result.
	defer func() { err = errors.Join(err, sessions.Close()) }()
	cfg := serveSessionConfig(opts, getenv)
	home := getenv("HOME")
	metrics, handlerOptions, err := serveMetrics(parsed.metricsListen)
	if err != nil {
		return err
	}
	shutdown := make(chan struct{})
	cfg.HandlerOptions, cfg.Logins, cfg.Tmux, cfg.Push = handlerOptions, parsed.logins, tmux, pushStore
	cfg.Sessions, cfg.Shutdown, cfg.Home = sessions, shutdown, home
	cfg.ControlTimeout = parsed.controlTimeout
	cfg.Devices = sessions
	if err := setServeHosts(&cfg, getenv, parsed.fleetSecret); err != nil {
		return err
	}
	cfg.Picker = servePickerConfig(tmux, getenv)
	cfg.ReportInput = inputReporter(opts.daemonSocket, getenv)
	cfg.Web = webui.FS()
	statePath, _ := store.Path(getenv) // Already resolved by openServeStores.
	cfg.TabDir = filepath.Join(filepath.Dir(statePath), "tabs")
	cfg.Ledger = serveUsageLedger(getenv)
	cfg.Logger = slog.New(slog.NewTextHandler(stderr, nil))
	handler, err := server.New(cfg)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return serveListening(ctx, parsed.listen, parsed.metricsListen, handler, shutdown, metrics, stderr)
}

// serveSessionConfig returns a server.Config holding only the clients of vadad's services on the session socket
// beside the daemon socket opts names: Engine, Steps, Changes, Fleet, Schedules, AccountCommands, DeviceCommands and
// InboxCommands. None carries a caller header, so a command serve forwards is the owner's. A daemon socket that does not
// resolve leaves them all nil, and each service they back answers unavailable.
func serveSessionConfig(opts globals, getenv func(string) string) server.Config {
	daemonSocket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return server.Config{}
	}
	sessionClient := cli.SessionHTTPClient(protocol.SessionSocketPath(daemonSocket))
	return server.Config{
		Threads:         enginev1connect.NewServiceThreadsClient(sessionClient, cli.SessionBaseURL),
		Engine:          enginev1connect.NewEngineClient(sessionClient, cli.SessionBaseURL),
		Steps:           enginev1connect.NewStepsClient(sessionClient, cli.SessionBaseURL),
		Changes:         enginev1connect.NewChangesClient(sessionClient, cli.SessionBaseURL),
		Fleet:           fleetv1connect.NewHostsClient(sessionClient, cli.SessionBaseURL),
		Schedules:       vadav1connect.NewSchedulesClient(sessionClient, cli.SessionBaseURL),
		AccountCommands: enginev1connect.NewAccountsClient(sessionClient, cli.SessionBaseURL),
		DeviceCommands:  enginev1connect.NewDevicesClient(sessionClient, cli.SessionBaseURL),
		InboxCommands:   enginev1connect.NewInboxClient(sessionClient, cli.SessionBaseURL),
	}
}

// serveUsageLedger returns the reader of the LLM ledger file beside vadad's store, which the Usage API answers
// from. A store path that does not resolve leaves it nil, so every Usage read answers unavailable, as
// server.Config.Ledger documents. That is safe because openServeStores has already refused an unresolved store path
// before serve reads this, and serveSessionConfig leaves its clients nil the same way when the daemon socket does not
// resolve.
func serveUsageLedger(getenv func(string) string) *ledger.Reader {
	storePath, err := store.Path(getenv)
	if err != nil {
		return nil
	}
	return ledger.NewReader(ledger.Path(storePath))
}

// serveMetrics returns the metrics provider and the handler options that record to it when metricsListen is set.
// Without --metrics-listen nothing reads the metrics, so it returns neither and none are recorded.
func serveMetrics(metricsListen string) (*telemetry.Provider, []connect.HandlerOption, error) {
	if metricsListen == "" {
		return nil, nil, nil
	}
	metrics, err := telemetry.New()
	if err != nil {
		return nil, nil, fmt.Errorf("serve: metrics: %w", err)
	}
	options := metrics.HandlerOptions()
	return metrics, options, nil
}

// serveListening binds listen and, when metricsListen is set, the metrics address, then serves handler until SIGINT
// or SIGTERM. With metricsListen it also serves metrics from provider on that address.
func serveListening(ctx context.Context, listen, metricsListen string, handler http.Handler, shutdown chan struct{},
	metrics *telemetry.Provider, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ln, metricsLn, err := serveListeners(ctx, listen, metricsListen)
	if err != nil {
		return err
	}
	// The bound addresses, which a port of 0 leaves to the kernel, are written once the listeners are bound, so a caller
	// that started serve knows each address is serve's own.
	if metricsLn != nil {
		fmt.Fprintf(stderr, "%s%s\n", serveMetricsListeningPrefix, metricsLn.Addr())
	}
	fmt.Fprintf(stderr, "%s%s\n", serveListeningPrefix, ln.Addr())
	if metricsLn == nil {
		return serveUntilDone(ctx, ln, handler, shutdown, clock.System{})
	}
	return serveWithMetrics(ctx, ln, handler, shutdown, metrics, metricsLn)
}

// serveListeners binds the API address listen and, when metricsListen is set, the metrics address. It binds the
// metrics address first, so a refused metrics address binds nothing. A failed API bind closes the metrics listener.
func serveListeners(ctx context.Context, listen, metricsListen string) (net.Listener, net.Listener, error) {
	var metricsLn net.Listener
	if metricsListen != "" {
		var err error
		metricsLn, err = server.Listen(ctx, metricsListen)
		if err != nil {
			return nil, nil, fmt.Errorf("serve: metrics: %w", err)
		}
	}
	ln, err := server.Listen(ctx, listen)
	if err != nil {
		err = fmt.Errorf("serve: %w", err)
		if metricsLn != nil {
			if closeErr := metricsLn.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("serve: close metrics listener: %w", closeErr))
			}
		}
		return nil, nil, err
	}
	return ln, metricsLn, nil
}

// serveWithMetrics serves handler on ln and metrics on metricsLn until ctx is done. A failure of either server ends
// the other, and the errors of both are returned.
func serveWithMetrics(ctx context.Context, ln net.Listener, handler http.Handler, shutdown chan struct{},
	metrics *telemetry.Provider, metricsLn net.Listener) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	metricsDone := make(chan error, 1)
	go func() {
		err := metrics.Serve(runCtx, metricsLn)
		if err != nil {
			cancel()
		}
		metricsDone <- err
	}()
	apiErr := serveUntilDone(runCtx, ln, handler, shutdown, clock.System{})
	cancel()
	return errors.Join(apiErr, <-metricsDone)
}

// Give active requests three of the five seconds. The remainder is for upstream cancellation,
// the handlers' deferred writes (including gateway accounting) and net/http's shutdown checks.
const requestDrainTime = serveShutdownTimeout - 2*time.Second

// Track preconnects separately from active requests. net/http otherwise waits more than five
// seconds for a first header and cannot interrupt a handler blocked in a socket read or write.
type httpConnections struct {
	mu       sync.Mutex
	states   map[net.Conn]http.ConnState
	draining bool
}

func (p *httpConnections) observe(conn net.Conn, state http.ConnState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch state {
	case http.StateNew, http.StateActive:
		if p.draining && state == http.StateNew {
			_ = conn.Close()
			return
		}
		p.states[conn] = state
	default:
		delete(p.states, conn)
	}
}

func (p *httpConnections) drain() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.draining = true
	for conn, state := range p.states {
		if state == http.StateNew {
			_ = conn.Close()
		}
	}
}

// Expire I/O before canceling the upstreams. A partial model stream must not acquire a successful
// HTTP end marker. Server.Close would return without waiting for the ledger writes to finish.
func (p *httpConnections) interrupt() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for conn := range p.states {
		_ = conn.SetDeadline(time.Unix(1, 0))
	}
}

// serveUntilDone stops admission, lets protocol streams end, then interrupts any remaining requests.
func serveUntilDone(
	ctx context.Context,
	ln net.Listener,
	handler http.Handler,
	shutdown chan struct{},
	c clock.Clock,
) error {
	conns := httpConnections{states: make(map[net.Conn]http.ConnState)}
	requests, interrupt := context.WithCancel(context.WithoutCancel(ctx))
	defer interrupt()
	httpServer := &http.Server{
		Handler: handler, ReadHeaderTimeout: serveHeaderTimeout, ConnState: conns.observe,
		BaseContext: func(net.Listener) context.Context { return requests },
	}
	serving := make(chan error, 1)
	go func() { serving <- httpServer.Serve(ln) }()
	select {
	case serveErr := <-serving:
		return fmt.Errorf("serve: %w", serveErr)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), serveShutdownTimeout)
	defer cancel()
	httpServer.SetKeepAlivesEnabled(false)
	conns.drain()
	if shutdown != nil {
		close(shutdown)
	}
	stop := c.AfterFunc(requestDrainTime, func() {
		conns.interrupt()
		interrupt()
	})
	defer stop()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("serve: shutdown: %w", err)
	}
	return nil
}

// seenReporter returns the reporter that tells the daemon socket protocol.SocketPath resolves about a pane's seen
// time. It returns nil when no socket resolves, so `seen` still marks the pane.
func seenReporter(flagSocket string, getenv func(string) string) cli.SeenReporter {
	socket, err := protocol.SocketPath(flagSocket, getenv)
	if err != nil {
		return nil
	}
	return func(pane string, seen int64) error {
		return hook.ReportSeen(socket, pane, seen)
	}
}

// inputReporter returns the reporter that tells the daemon socket protocol.SocketPath resolves that the web view had
// input at a time and views a key. It returns nil when no socket resolves, so the input still answers. A failed report
// is written to standard error and never fails the input.
func inputReporter(flagSocket string, getenv func(string) string) server.InputReporter {
	return inputReporterTo(flagSocket, getenv, os.Stderr)
}

// inputReporterTo is inputReporter with the writer that receives each failed report.
func inputReporterTo(flagSocket string, getenv func(string) string, errs io.Writer) server.InputReporter {
	socket, err := protocol.SocketPath(flagSocket, getenv)
	if err != nil {
		return nil
	}
	return func(input int64, view protocol.ViewKey) {
		if err := hook.ReportInput(socket, input, view); err != nil {
			fmt.Fprintf(errs, "vada serve: report input: %v\n", err)
		}
	}
}

// runTmux runs a subcommand that works on the tmux server client talks to. report is the seen reporter for seen and
// tree.
func runTmux(ctx context.Context, client *tmuxctl.Client, name string, args []string, stdin *os.File,
	out io.Writer, getenv func(string) string, report cli.SeenReporter) error {
	// The cli errors already name their subcommand, so errors.Join passes them through unchanged while
	// keeping errors.Is working for cli.ErrQuestionRefused.
	switch name {
	case "list":
		return errors.Join(cli.List(ctx, client, args, out))
	case "seen":
		return errors.Join(cli.Seen(ctx, client, report, args, out))
	case "send":
		if err := refuseSendFlagsAfterKeys(args); err != nil {
			return err
		}
		return errors.Join(cli.Send(ctx, client, args, out))
	case "shell":
		return shellOpen(ctx, client, args)
	case "tree":
		return tree(ctx, client, args, stdin, out, getenv, report)
	default:
		return runDebug(ctx, client, args, out, getenv)
	}
}

// shellOpen runs `vada shell`, which opens the popup shell for one directory on the client at one tty.
func shellOpen(ctx context.Context, client *tmuxctl.Client, args []string) error {
	flags := flag.NewFlagSet("shell", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("dir", "", "directory the shell session starts in")
	clientTTY := flags.String("client", "", "tty of the client that shows the popup")
	if err := flags.Parse(args); err != nil {
		return usagef("shell: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("shell: unexpected argument %q", flags.Arg(0))
	}
	if *dir == "" || *clientTTY == "" {
		return usagef("shell: --dir and --client are required")
	}
	return errors.Join(shell.Open(ctx, client, *dir, *clientTTY))
}

// tree runs `vada tree`, which shows the pane tree on the client at --client. N on a row runs the picker for that
// row's directory, and the picker's choice switches the same client.
func tree(ctx context.Context, client *tmuxctl.Client, args []string, stdin *os.File, stdout io.Writer,
	getenv func(string) string, report cli.SeenReporter) error {
	flags := flag.NewFlagSet("tree", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	clientTTY := flags.String("client", "", "tty of the client that shows the tree")
	if err := flags.Parse(args); err != nil {
		return usagef("tree: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("tree: unexpected argument %q", flags.Arg(0))
	}
	if *clientTTY == "" {
		return usagef("tree: --client is required")
	}
	archivePath, err := archive.Path(getenv)
	if err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("tree: hostname: %w", err)
	}
	panes := func(ctx context.Context) ([]protocol.Pane, error) {
		all, listErr := client.ListPanes(ctx)
		if listErr != nil {
			return nil, fmt.Errorf("list panes: %w", listErr)
		}
		for i := range all {
			all[i].Host = host
		}
		return all, nil
	}

	result, err := tui.Run(ctx, tui.Options{Client: client, ClientTTY: *clientTTY, ArchivePath: archivePath,
		ReportSeen: report, Panes: panes, Input: stdin, Output: stdout})
	if err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	if result.Action != tui.ActionIntent {
		return nil
	}
	cfg, err := openConfig(client, getenv)
	if err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	target, chosen, err := picker.Run(ctx, picker.Options{Config: cfg, Dir: result.Dir, Input: stdin, Output: stdout})
	if err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	if !chosen {
		return nil
	}
	if err = switchClient(ctx, client, *clientTTY, target); err != nil {
		return fmt.Errorf("tree: %w", err)
	}
	return nil
}

// openCommand runs `vada open`. It runs the plan for args, or the picker when args name neither a session nor a
// directory, or when --intent TEXT is set. The chosen target is then shown on the invoking client.
func openCommand(ctx context.Context, client *tmuxctl.Client, server tmuxctl.Server, args []string, stdin *os.File,
	stdout io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("open", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	remote := flags.Bool("remote", false, "the current directory is on another host")
	intent := flags.String("intent", "", "text the picker ranks actions for, in place of ARGS")
	if err := flags.Parse(args); err != nil {
		return usagef("open: %w", err)
	}
	intentSet := false
	flags.Visit(func(f *flag.Flag) {
		intentSet = intentSet || f.Name == "intent"
	})
	if intentSet && flags.NArg() > 0 {
		return usagef("open: --intent takes no ARGS")
	}
	cfg, err := openConfig(client, getenv)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("open: working directory: %w", err)
	}
	req := open.Request{Args: flags.Args(), Cwd: cwd, Remote: *remote}
	target, chosen, err := openChoice(ctx, cfg, req, *intent, intentSet, stdin, stdout)
	if err != nil {
		return err
	}
	if !chosen {
		return nil
	}
	return showTarget(ctx, client, server, stdin, getenv, target)
}

// openChoice returns the target for req and whether one was chosen. With --intent, and with a plan that is text,
// the picker runs for the text. A plan of several known directories shows a pane action for each in the picker. A
// plan for an existing directory with no session shows its resume actions in the picker. Otherwise the plan runs and
// its target is chosen.
func openChoice(ctx context.Context, cfg open.Config, req open.Request, intent string, intentSet bool,
	stdin *os.File, stdout io.Writer) (open.Target, bool, error) {
	if intentSet {
		return pick(ctx, cfg, intent, stdin, stdout)
	}
	plan, err := open.Resolve(ctx, cfg, req)
	if err != nil {
		return open.Target{}, false, fmt.Errorf("plan: %w", err)
	}
	switch {
	case plan.Text != "":
		return pick(ctx, cfg, plan.Text, stdin, stdout)
	case len(plan.Dirs) > 0:
		return choose(ctx, cfg, open.PaneActions(plan.Dirs), stdin, stdout)
	case plan.Dir != "" && !plan.MakeDir:
		return resume(ctx, cfg, plan.Dir, stdin, stdout)
	}
	target, err := open.Execute(ctx, cfg, plan)
	if err != nil {
		return open.Target{}, false, fmt.Errorf("plan: %w", err)
	}
	return target, true, nil
}

// resume shows the resume actions for dir in the picker and returns the target it chose, if any.
func resume(ctx context.Context, cfg open.Config, dir string, stdin *os.File,
	stdout io.Writer) (open.Target, bool, error) {
	actions, err := open.ResumeActions(cfg, dir)
	if err != nil {
		return open.Target{}, false, fmt.Errorf("plan: %w", err)
	}
	return choose(ctx, cfg, actions, stdin, stdout)
}

// choose shows actions in the picker and returns the target it chose, if any.
func choose(ctx context.Context, cfg open.Config, actions []open.Action, stdin *os.File,
	stdout io.Writer) (open.Target, bool, error) {
	target, chosen, err := picker.Choose(ctx, picker.Options{Config: cfg, Input: stdin, Output: stdout}, actions)
	if err != nil {
		return open.Target{}, false, fmt.Errorf("open: %w", err)
	}
	return target, chosen, nil
}

// pick runs the picker for text and returns the target it chose, if any.
func pick(ctx context.Context, cfg open.Config, text string, stdin *os.File,
	stdout io.Writer) (open.Target, bool, error) {
	target, chosen, err := picker.Run(ctx, picker.Options{Config: cfg, Text: text, Input: stdin, Output: stdout})
	if err != nil {
		return open.Target{}, false, fmt.Errorf("open: %w", err)
	}
	return target, chosen, nil
}

// showTarget puts the invoking client on target. Inside tmux that client is the one whose tty tmux reports, and it
// is switched. Outside tmux the process's terminal is attached to target. When target sets Tree, the tree opens on
// that client.
func showTarget(ctx context.Context, client *tmuxctl.Client, server tmuxctl.Server, stdin *os.File,
	getenv func(string) string, target open.Target) error {
	if getenv("TMUX") == "" {
		return attachTarget(ctx, client, server, stdin, target)
	}
	tty, err := client.Run(ctx, "display-message", "-p", "#{client_tty}")
	if err != nil {
		return fmt.Errorf("open: client tty: %w", err)
	}
	clientTTY := strings.TrimSpace(tty)
	if clientTTY == "" {
		return errors.New("open: tmux reports no client tty")
	}
	if err = switchClient(ctx, client, clientTTY, target); err != nil {
		return fmt.Errorf("open: %w", err)
	}
	if target.Tree {
		return openTree(ctx, client, clientTTY)
	}
	return nil
}

// attachTarget attaches the process's terminal to target on server. tmux needs the terminal's own descriptors,
// so the standard streams are the process's. When target sets Tree, the tree opens on the attached client.
func attachTarget(ctx context.Context, client *tmuxctl.Client, server tmuxctl.Server, stdin *os.File,
	target open.Target) error {
	argv := append(serverFlags(server), "attach-session", "-t", targetRef(target))
	if target.Tree {
		return attachWithTree(ctx, client, argv, stdin)
	}
	if err := attachCommand(ctx, argv, stdin).Run(); err != nil {
		return fmt.Errorf("open: attach: %w", err)
	}
	return nil
}

// attachCommand returns the tmux command that runs argv on the process's terminal.
func attachCommand(ctx context.Context, argv []string, stdin *os.File) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tmux", argv...)
	cmd.Stdin = stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd
}

// attachWithTree runs the tmux command argv on the process's terminal. tmux lists the attached client only once the
// attach runs, so the tree opens on that client while the attach is still running. The function returns when the
// attach ends.
func attachWithTree(ctx context.Context, client *tmuxctl.Client, argv []string, stdin *os.File) error {
	tty, err := terminalTTY(ctx, stdin)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	attachCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := attachCommand(attachCtx, argv, stdin)
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("open: attach: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(attachPoll)
	defer ticker.Stop()
	for listed := false; !listed; {
		select {
		case err = <-done:
			if err == nil {
				return errors.New("open: attach ended before tmux listed the client")
			}
			return fmt.Errorf("open: attach: %w", err)
		case <-ticker.C:
			if listed, err = clientListed(attachCtx, client, tty); err != nil {
				return fmt.Errorf("open: %w", err)
			}
		}
	}
	if treeErr := openAttachedTree(attachCtx, client, tty, os.Stderr); treeErr != nil {
		return treeErr
	}
	if attachErr := <-done; attachErr != nil {
		return fmt.Errorf("open: attach: %w", attachErr)
	}
	return nil
}

// attachPoll is how often attachWithTree asks tmux for the attached client.
const attachPoll = 20 * time.Millisecond

// terminalTTY returns the tty of the terminal stdin is.
func terminalTTY(ctx context.Context, stdin *os.File) (string, error) {
	cmd := exec.CommandContext(ctx, "tty")
	cmd.Stdin = stdin
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("terminal tty: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// clientListed reports whether tmux lists the client at tty.
func clientListed(ctx context.Context, client *tmuxctl.Client, tty string) (bool, error) {
	out, err := client.Run(ctx, "list-clients", "-F", "#{client_tty}")
	if err != nil {
		return false, fmt.Errorf("list clients: %w", err)
	}
	return slices.Contains(strings.Fields(out), tty), nil
}

// openTree shows the tree in a popup on the client at tty, as the plugin's Space binding does. run-shell -b returns
// at once, so the open command does not wait for the popup. The popup runs this binary. Its command is one shell word,
// quoted for the shell and then for tmux, so that no path or tty is split or expanded.
func openTree(ctx context.Context, client *tmuxctl.Client, tty string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("open tree: locate vada binary: %w", err)
	}
	popup := "display-popup -c " + quoteTmux(tty) + " -E " +
		quoteTmux(quoteShell(executable)+" tree --client "+quoteShell(tty))
	if _, err = client.Run(ctx, "run-shell", "-b", "-C", popup); err != nil {
		return fmt.Errorf("open tree: %w", err)
	}
	return nil
}

// openAttachedTree shows the tree in a popup on the client at tty that this open has attached, and returns at once.
// The open runs until the attach ends, so it runs display-popup itself, on a goroutine, and writes any error the popup
// command returns to stderr, the attached terminal. A popup that never came would otherwise show nothing at all. The
// popup's command is one shell word, its "#" doubled because display-popup format-expands it.
func openAttachedTree(ctx context.Context, client *tmuxctl.Client, tty string, stderr io.Writer) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("open tree: locate vada binary: %w", err)
	}
	command := strings.ReplaceAll(quoteShell(executable)+" tree --client "+quoteShell(tty), "#", "##")
	popupCtx := context.WithoutCancel(ctx)
	go func() {
		if _, popupErr := client.Run(popupCtx, "display-popup", "-c", tty, "-E", command); popupErr != nil {
			fmt.Fprintf(stderr, "%s%v\n", openTreeErrorPrefix, popupErr)
		}
	}()
	return nil
}

// openTreeErrorPrefix starts the line an attached open writes when its tree's popup command fails.
const openTreeErrorPrefix = "vada open: tree: "

// quoteShell returns value as one single-quoted shell word.
func quoteShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// quoteTmux returns value as one single-quoted tmux word. Single quotes are literal in tmux, so a single quote in
// value is written as '"'"'. Every "#" is doubled, because run-shell -C format-expands its command.
func quoteTmux(value string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(value, "#", "##"), "'", `'"'"'`) + "'"
}

// serverFlags returns the tmux flags that select server.
func serverFlags(server tmuxctl.Server) []string {
	switch {
	case server.Name != "":
		return []string{"-L", server.Name}
	case server.Socket != "":
		return []string{"-S", server.Socket}
	default:
		return nil
	}
}

// servePickerConfig returns the Picker serve's server uses: each ask resolves the picker's configuration with openConfig
// for client and getenv, so a missing claude fails that ask, not serve's start.
func servePickerConfig(client *tmuxctl.Client, getenv func(string) string) func() (open.Config, error) {
	return func() (open.Config, error) { return openConfig(client, getenv) }
}

// openConfig returns the picker's configuration: claude as an absolute path found on vada's PATH, $HOME/Personal as
// the default root of new projects, $HOME as the directory the intent lookup names relative to, the directory trees of
// the roots file, the archive of closed Claude panes, and the reader of vadad's store.
func openConfig(client *tmuxctl.Client, getenv func(string) string) (open.Config, error) {
	claude, err := absLookPath("claude")
	if err != nil {
		return open.Config{}, err
	}
	archivePath, err := archive.Path(getenv)
	if err != nil {
		return open.Config{}, fmt.Errorf("archive path: %w", err)
	}
	storePath, err := store.Path(getenv)
	if err != nil {
		return open.Config{}, fmt.Errorf("store path: %w", err)
	}
	home := getenv("HOME")
	roots, err := open.ReadRoots(open.RootsPath(getenv), home)
	if err != nil {
		return open.Config{}, fmt.Errorf("roots: %w", err)
	}
	return open.Config{
		Tmux:    client,
		Claude:  claude,
		Root:    filepath.Join(home, "Personal"),
		Home:    home,
		Roots:   roots,
		Archive: archivePath,
		Store:   store.NewReader(storePath),
	}, nil
}

// absLookPath returns the absolute path of the binary name on vada's PATH.
func absLookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("find %s: %w", name, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("absolute path of %s: %w", name, err)
	}
	return abs, nil
}

// switchClient switches the client at tty to target.
func switchClient(ctx context.Context, client *tmuxctl.Client, tty string, target open.Target) error {
	if _, err := client.Run(ctx, "switch-client", "-c", tty, "-t", targetRef(target)); err != nil {
		return fmt.Errorf("switch client: %w", err)
	}
	return nil
}

// targetRef returns the tmux target that selects target: its pane when it names one, else its session's current pane.
func targetRef(target open.Target) string {
	if target.Pane != "" {
		return target.Pane
	}
	return "=" + target.Session + ":"
}

// tmuxConf runs `vada tmux-conf [--binary PATH]`, which prints the Vada tmux plugin for the vada binary at PATH,
// or for this binary's own path when PATH is not given. A stable PATH, such as a profile's bin/vada, keeps a running
// tmux server's bindings and hooks working after the binary they were printed for is replaced. It needs no tmux server.
func tmuxConf(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("tmux-conf", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	binary := flags.String("binary", "", "the vada binary the plugin runs")
	if err := flags.Parse(args); err != nil {
		return usagef("tmux-conf: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("tmux-conf: unexpected argument %q", flags.Arg(0))
	}
	executable := *binary
	if executable == "" {
		var err error
		if executable, err = os.Executable(); err != nil {
			return fmt.Errorf("tmux-conf: locate vada binary: %w", err)
		}
	}
	if err := tmuxconf.Print(stdout, executable); err != nil {
		return fmt.Errorf("tmux-conf: %w", err)
	}
	return nil
}

// helpCommand runs `vada help`, which writes the help card for the tmux server's prefix, or the HTML page with
// --html. The card is colored only when stdout is a terminal and NO_COLOR is unset or empty. It reads the server and
// never starts one, so an unstarted server gives an empty prefix.
func helpCommand(ctx context.Context, server tmuxctl.Server, args []string, stdout io.Writer,
	getenv func(string) string) error {
	flags := flag.NewFlagSet("help", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	html := flags.Bool("html", false, "write the HTML page instead of the card")
	if err := flags.Parse(args); err != nil {
		return usagef("help: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("help: unexpected argument %q", flags.Arg(0))
	}
	client, err := tmuxctl.New(server)
	if err != nil {
		return fmt.Errorf("tmux server: %w", err)
	}
	prefix := help.Prefix(ctx, client)
	if *html {
		if err = help.Page(stdout, prefix); err != nil {
			return fmt.Errorf("help: %w", err)
		}
		return nil
	}
	card := help.Card
	if getenv("NO_COLOR") == "" && isTerminal(stdout) {
		card = help.ColorCard
	}
	if err = card(stdout, prefix); err != nil {
		return fmt.Errorf("help: %w", err)
	}
	return nil
}

// isTerminal reports whether out is a character device, such as a terminal. Anything that is not an *os.File, or
// whose Stat fails, is not a terminal.
func isTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// refuseSendFlagsAfterKeys refuses a send that names a send flag after --keys. Go flag parsing stops at the
// first key, so such a flag would be typed into the pane instead of applied.
func refuseSendFlagsAfterKeys(args []string) error {
	keysAt := -1
	for i, arg := range args {
		if name, isFlag := flagName(arg); isFlag && name == "keys" {
			keysAt = i
			break
		}
	}
	if keysAt < 0 {
		return nil
	}
	for _, arg := range args[keysAt+1:] {
		if name, isFlag := flagName(arg); isFlag && isSendFlag(name) {
			return usagef("send: %s after --keys; --keys must be last", arg)
		}
	}
	return nil
}

// flagName returns the name of arg when it spells a flag with one or two leading dashes, with or without =value.
func flagName(arg string) (string, bool) {
	trimmed, isFlag := strings.CutPrefix(arg, "-")
	if !isFlag {
		return "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "-")
	name, _, _ := strings.Cut(trimmed, "=")
	return name, true
}

// isSendFlag reports whether name is a flag of `vada send`.
func isSendFlag(name string) bool {
	switch name {
	case "pane", "text", "keys", "expect-question":
		return true
	default:
		return false
	}
}

// runDebug runs `vada debug`, whose subcommands are summarize and queue-replay.
func runDebug(ctx context.Context, client *tmuxctl.Client, args []string, out io.Writer,
	getenv func(string) string) error {
	if len(args) == 0 {
		return usagef("debug: want subcommand summarize or queue-replay")
	}
	switch args[0] {
	case "summarize":
		return debugSummarize(ctx, client, args[1:], getenv)
	case "queue-replay":
		return debugQueueReplay(args[1:], out, getenv)
	default:
		return usagef("debug: want subcommand summarize or queue-replay")
	}
}

// debugQueueReplay writes the queue replay counts over the transcripts under --root, and nothing else. The counts hold
// no message text.
func debugQueueReplay(args []string, out io.Writer, getenv func(string) string) error {
	flags := flag.NewFlagSet("debug queue-replay", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	before := flags.String("before", "", "RFC 3339 time that splits never taken rows into before and after")
	root := flags.String("root", "", "directory of Claude projects (default $HOME/.claude/projects)")
	if err := flags.Parse(args); err != nil {
		return usagef("debug queue-replay: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("debug queue-replay: unexpected argument %q", flags.Arg(0))
	}
	if *before == "" {
		return usagef("debug queue-replay: --before is required")
	}
	cutoff, err := time.Parse(time.RFC3339, *before)
	if err != nil {
		return usagef("debug queue-replay: --before is not an RFC 3339 time")
	}
	dir := *root
	if dir == "" {
		home := getenv("HOME")
		if home == "" {
			return usagef("debug queue-replay: --root is required when HOME is empty")
		}
		dir = filepath.Join(home, ".claude", "projects")
	}
	replay, err := conversation.ReplayQueues(dir, cutoff)
	if err != nil {
		return fmt.Errorf("debug queue-replay: %w", err)
	}
	if err = replay.Write(out); err != nil {
		return fmt.Errorf("debug queue-replay: %w", err)
	}
	return nil
}

// debugSummarize writes the pane's summary and label from one transcript, running the claude binary once.
func debugSummarize(ctx context.Context, client *tmuxctl.Client, args []string, getenv func(string) string) error {
	flags := flag.NewFlagSet("debug summarize", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	pane := flags.String("pane", "", "pane ID to summarize")
	transcript := flags.String("transcript", "", "session transcript path")
	claude := flags.String("claude", "claude", "claude binary to run")
	if err := flags.Parse(args); err != nil {
		return usagef("debug summarize: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("debug summarize: unexpected argument %q", flags.Arg(0))
	}
	if *pane == "" || *transcript == "" {
		return usagef("debug summarize: --pane and --transcript are required")
	}

	excerpt, err := summary.ReadExcerpt(*transcript, "")
	if err != nil {
		return fmt.Errorf("debug summarize: %w", err)
	}
	summarizer, err := summary.New(summary.Config{Claude: *claude, Tmux: client})
	if err != nil {
		return fmt.Errorf("debug summarize: %w", err)
	}
	job := summary.Job{
		PaneID:    *pane,
		BaseURL:   getenv(anthropicBaseURLEnv),
		Input:     excerpt.Text,
		WantLabel: true,
	}
	if err = summarizer.Summarize(ctx, job); err != nil {
		return fmt.Errorf("debug summarize: %w", err)
	}
	return nil
}
