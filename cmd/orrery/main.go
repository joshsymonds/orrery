// Command orrery is the orrery CLI. It owns the command line: the global flags before the subcommand, the exit codes,
// and the dispatch of each subcommand. It handles serve, node, desk, mcp, tool, change, contract, run, gate, hold,
// holder, help, blueprint, version and tmux-conf itself, and the tmux commands open, debug, shell and tree, which
// act on the tmux server the global flags name. hook runs internal/hook, and events, notices, session, list, seen and
// send run their handlers in internal/cli. routes imports a routes file through orreryd. release-step is orreryd's,
// not the owner's: it runs internal/releasestep, which carries out a release step of a kind under a holder.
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

	"github.com/joshsymonds/orrery/internal/archive"
	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/conversation"
	"github.com/joshsymonds/orrery/internal/desk"
	"github.com/joshsymonds/orrery/internal/deskstream"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/help"
	"github.com/joshsymonds/orrery/internal/hook"
	"github.com/joshsymonds/orrery/internal/language"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/picker"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/providercli"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/rpcretry"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/shell"
	"github.com/joshsymonds/orrery/internal/stepmcp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/summary"
	"github.com/joshsymonds/orrery/internal/telemetry"
	"github.com/joshsymonds/orrery/internal/tmuxconf"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tui"
	"github.com/joshsymonds/orrery/internal/webui"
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
	serveListeningPrefix        = "orrery serve: listening on "
	serveMetricsListeningPrefix = "orrery serve: metrics listening on "
)

const usageText = `usage: orrery [-L NAME | -S PATH] [--socket PATH] SUBCOMMAND [ARGS]

global flags, before the subcommand:
  -L NAME         tmux server by name (tmux -L)
  -S PATH         tmux server by socket path (tmux -S); not together with -L
  --socket PATH   orreryd socket (default ORRERY_SOCKET, then $XDG_RUNTIME_DIR/orrery/orreryd.sock)

subcommands:
  hook                                          no-op kept for one release; use hook cron
  notices                                       print desk notices as JSON lines on stdout; runs until stdin ends
  desk --sound FILE [--host HOST]...            show each notice as a popup and play FILE with it, from this machine
                                                and each HOST's notices, until SIGINT or SIGTERM
  list --json                                   print the panes of the tmux server as a JSON array
  events --url URL [--after N] [--follow]       print the event stream of serve as JSON lines
  fleet exercise SCENARIO EXERCISE_ID          authenticated controller only, outside any work grant
  fleet verify --latest-receipt --allow-absent [--requirement R10|R11]
                                                local redacted proof (default R12); absence is not live proof
  fleet validate --explain .orrery/fleet.toml   inspect a draft offline (no admission or execution)
  fleet validate --explain --code COMMIT --common-dir DIR [--installed COMMIT] [--profile NAME]
      [--origin HOST] [--expect-sha256 HEX] .orrery/fleet.toml   inspect immutable local objects
  usage --url URL [--days N] [--json]           print the LLM requests of serve's ledger over the last N days (7)
                                                by model, session kind and step role, with their list cost
  usage --local [--design ID] [--contract ID] [--change ID] [--task T1] [--requirement ID] [--profile NAME]
      [--store PATH] [--ledger PATH] [--json]
                                                print lifetime outcomes and costs from the local store and ledger
  session [--url URL] VERB ...                  run a session VERB below through serve at URL, not orreryd's socket
  session start [--host HOST] [--harness claude|codex|antigravity|muse] [--model MODEL] DIR PROMPT
                                                start a headless session in DIR and print its id
                                                HOST defaults to the controller. DIR must exist on HOST.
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
  tmux-conf [--binary PATH]                     print the orrery tmux plugin for PATH, or for this binary
  help [--html]                                 print the help card for the tmux server, or the HTML page with --html
  version                                       print the commit this installed orrery was built from, or unknown
  mcp [--step]                                  serve the orrery tools over MCP on stdio until stdin closes;
                                                --step serves only the step tools, for a step session
  tool NAME                                     run the tool NAME with its JSON arguments on stdin, and print its
                                                result; tool --help lists the tools and their descriptions, and
                                                tool NAME --help the tool's input schema
  plan get|proof|history (--design ID | --contract ID | --change ID) [--version N] [--plan N] [--requirement ID] [--snapshot ID]
                                                print the linked agreement and graph, proof, or decisions as JSON;
                                                --snapshot selects the exact judgment from plan history
  plan trace (--design ID | --contract ID [--version N] [--plan N] | --change ID) [--requirement ID]
             [--snapshot ID] [--continuation TOKEN] [--page-size N]
             [--record-id ID | --link-id ID | --links ID [--reverse] | --observation-id ID --run ID --kind log|stderr|artifact [--name NAME]]
                                                read one proof index page or exact detail as JSON
  plan decide [--url URL --device ID] FILE|-    submit DeliveryDecideRequest JSON from FILE or stdin, including
                                                contract, version, plan, pendingSeq, reason and action (plan, begin,
                                                revise, ask, accept, reject or judge). Sessions use the daemon;
                                                owner decisions need --url and a registered --device outside a session
  change lineage [--change ID] [--escalated]    list task ladders, versions and confirmed findings
  change get ID [--part PART] [--task T<n>] [--question Q<n>] [--decision ID] [--turn N] [--requirement ID] [--amendment A<n>] [--offset N] [--limit N]
                                                print the summary, or the part --part names, paged by --offset/--limit
  change list                                   print the stored changes as summaries
  change follow                                 print how often the owner took each label's advice, across changes
  change answer CHANGE --id ID [--question QN] [--choice C] [TEXT]
                                                record a decision on CHANGE; --question names the Q<n> it answers,
                                                --choice the choice it gives
  change pause ID                               pause a change, so the planner starts no turn for it
  change resume ID                              clear a change's pause
  change stop ID                                pause a change and stop the step of its running turn; a change
                                                with no running turn, whose release is releasing or stopped,
                                                records the owner's stop of the release, so no further step
                                                starts, and is not paused
  change steer ID                               move a change's steering to this conversation, which takes it over
  change kick ID TEXT                           record TEXT as your decision on an idle change and wake its planner
                                                with it at the change's next plan run; refused for a paused, parked
                                                or ended change
  change upgrade-proof ID BASE REASON           adopt reviewed proof for future writer gates at the given origin commit
  change take-main ID REASON                    ask a change that is still being built to take origin's default
                                                branch: once no batch is being integrated, merge it into the
                                                change's stored base, check the merge and move the change to it;
                                                refused for a change in release or in a final phase
  change retry ID [NODE]                        end a change's park, or rerun NODE's parked runs or its failed
                                                latest integrate run
  change release ID                             resume a stopped release at its first unfinished step, or
                                                release a change that ended with gaps on your word, logged as your
                                                decision
  change close ID --as superseded|shipped|abandoned [--by CHANGE]
                                                close a change as superseded by CHANGE (required), shipped by hand
                                                or abandoned; its open questions are answered by the close
  change amend ID R<n> --item JSON [--reason TEXT]
                                                amend R<n>'s evidence item to JSON; it applies only once the new
                                                item's red at the change's base is judged not to hold there
  contract list                                 print the stored contracts as summaries
  contract get ID [--newest]                    print a stored contract with its versions and state changes;
                                                with --newest, its newest version or draft as the packet renders it
  contract propose ID FILE WORDS                store the contract in FILE as version 1, proposed, with WORDS
  contract revise ID FILE WORDS                 append the contract in FILE as a new version, with WORDS
  contract set-aside ID WORDS                   set a contract aside, with WORDS
  contract reopen ID [WORDS]                    reopen a set-aside contract, with WORDS
  routes import FILE                            store the routes file FILE as the route registry, replacing
                                                every stored route; print the seat and context counts it stores
  blueprint check FILE                          exit 0 and print nothing for a valid outline; otherwise name each
                                                fault with its line, FILE:LINE: REASON, and exit 1
  roles [--file PATH]                           print each role of the role file, sorted by name, with its harness,
                                                model, effort, prompt, writer guide, tools, and the arguments its
                                                step and Director run with
  run --needs POOL=N [--needs POOL=N]... -- CMD [ARGS]
                                                run CMD under a grant of pool members from orreryd
  run status                                    print the pools orreryd runs
  pools                                         print the pools orreryd runs, their queue and host samples
  gate [--gates FILE] NAME                      run a named gate under a grant from orreryd
  command run --limit S [--] COMMAND ARGS...    run COMMAND from this directory through orreryd, on a machine with
                                                room; print its output, and exit with its status
                                                optional before --: --cores N --memory BYTES --gpus N --vram BYTES
  hold [--off] [--host HOST] MEMBER             place an owner hold on MEMBER of HOST, this host by default, through
                                                orreryd, or free it with --off
  runs [--repository PATH]                      list the process runs, newest first, each under its repository, or only
                                                the runs of the repository PATH
  runs show ID                                  print a process run's fields, then its tests, longest first
  holder --session NAME [--state-dir DIR] -- PATH [ARGS...]
                                                run PATH as one session's held child and serve its holder socket
                                                until the child ends
  holder --session NAME [--state-dir DIR] --gate-limit SECONDS [--gate-tail BYTES] -- PATH [ARGS...]
                                                run PATH as a gate: no stdin, stdout/stderr tails, stopped at SECONDS
  serve --listen ADDR --allow-login LOGIN [--allow-login LOGIN]... [--push-host HOST]...
        [--metrics-listen ADDR] [--fleet-secret FILE]
                                                serve the HTTP API on a loopback address until SIGINT or SIGTERM
                                                with --metrics-listen, also /metrics on a second loopback address
                                                with --fleet-secret, the file holding the secret each hosts.toml agent takes
  gateway [--listen ADDR] [--capacity N]        serve the Claude gateway on loopback ADDR, N requests at once (default
                                                34), until SIGINT or SIGTERM
  node --controller NAME --relay HOST:PORT --secret-file PATH [--root DIR]...
        [--holder-scope PATH]
                                                run the host of the controller NAME, which takes its work through the
                                                relay at HOST:PORT with the fleet secret in PATH, until SIGINT or SIGTERM
  node --controller NAME --session-socket PATH [--root DIR]... [--holder-scope PATH]
                                                run the host of the controller NAME on the controller's own machine,
                                                which takes its work through the controller's sessions.sock at PATH,
                                                an absolute path, until SIGINT or SIGTERM
  release-step KIND -candidate SHA [FLAGS] [-- RUN...]
                                                orreryd's: carry out the release step KIND (push-main, tag or
                                                command) at SHA in this worktree; exits 0 only when its
                                                postcondition holds, with the facts that show it on stdout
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

// orDash returns text, or a dash when text is empty, so that each field a listing prints is one word.
func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

// evidenceName, routesName, stepName and toolName are the names of the evidence, routes, step and tool subcommands.
const (
	evidenceName = "evidence"
	routesName   = "routes"
	stepName     = "step"
	toolName     = "tool"
)

// cronVerb is the name of the subcommand `orrery cron`, a form the tool table replaced.
const cronVerb = "cron"

// globals holds the flags that come before the subcommand, and the clock the retries of the commands that take one wait
// on, which run sets.
type globals struct {
	server       tmuxctl.Server // -L and -S
	daemonSocket string         // --socket
	clock        rpcretry.Clock
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// run executes one orrery command line and returns its exit code. Its retries wait on the clock ORRERY_CLOCK names, or on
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
		fmt.Fprintf(stderr, "orrery: %s\n%s", usage.msg, usageText)
		return exitUsage
	case errors.Is(err, cli.ErrUsage):
		fmt.Fprintf(stderr, "orrery: %v\n%s", err, usageText)
		return exitUsage
	case errors.Is(err, cli.ErrQuestionRefused):
		fmt.Fprintf(stderr, "orrery: %v\n", err)
		return exitRefused
	case errors.As(err, &status):
		return status.code
	default:
		fmt.Fprintf(stderr, "orrery: %v\n", err)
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
		return errors.Join(language.Hook(ctx, getenv("ORRERY_LANGUAGE_ROOT"), stdin, stdout))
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
	case planName, changeName, contractName:
		return runDelivery(ctx, opts, name, args, stdin, stdout, stderr, getenv)
	case "run", "gate", commandName, evidenceName, routesName, "gateway", "node", "pools", runsName, toolName:
		return orreryCommand(ctx, opts, name, args, stdin, stdout, stderr, getenv)
	case "hold", stepName:
		return runOwnerAction(ctx, opts, name, args, stderr, getenv)
	case "holder", releasestep.Command:
		return orrerydCommand(ctx, name, args, stdout, stderr, getenv)
	case "session":
		return runSession(ctx, opts, args, stdout, getenv)
	default:
		return dispatchLocal(ctx, opts, name, args, stdin, stdout, stderr, getenv)
	}
}

// removedFormTools returns the tools that serve the form name, which the tool table replaced, or "" when name is no
// removed form. Each removed form exits 2 with a usage error, whatever its arguments, a help flag included.
func removedFormTools(name string) string {
	switch name {
	case cronVerb:
		return "cron_list and cron_delete"
	case "failures":
		return "failure_list, failure_get and failure_set"
	}
	return ""
}

// isRemovedForm reports whether name is a subcommand whose form the tool table replaced.
func isRemovedForm(name string) bool {
	return removedFormTools(name) != ""
}

// removedFormUsage returns the usage error of the removed form name, which names the tools that serve it.
func removedFormUsage(name string) error {
	return toolUsagef("%s: this form is removed; the tools %s serve it", name, removedFormTools(name))
}

// dispatchLocal runs fleet validation and verification, blueprint, roles, usage and version without a tmux server or
// daemon. Only exercise contacts the controller. Refuse removed forms and pass any other name on to dispatchTmux.
func dispatchLocal(
	ctx context.Context,
	opts globals,
	name string,
	args []string,
	stdin *os.File,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	switch name {
	case "provider-bridge":
		return errors.Join(providercli.Serve(ctx, getenv(providercli.ConfigEnv), stdin, stdout))
	case "blueprint":
		return blueprintCommand(args, stderr)
	case "fleet":
		if len(args) > 0 && args[0] == "exercise" {
			return exerciseFleet(ctx, opts.daemonSocket, args[1:], stdout, getenv)
		}
		return fleetCommand(ctx, args, stdout, getenv)
	case "roles":
		return rolesCommand(args, stdout, getenv)
	case "usage":
		return errors.Join(cli.Usage(ctx, args, stdout, time.Now))
	case "version":
		return versionCommand(args, stdout)
	case cronVerb, "failures":
		return removedFormUsage(name)
	}
	return dispatchTmux(ctx, opts, name, args, stdin, stdout, getenv)
}

// asksHelp reports whether rest, a subcommand and its arguments, asks for the usage: a help flag as the subcommand's
// first argument, or, for a subcommand that takes a verb, as the verb's first argument. A help flag any later is left
// to the command, where it may be text or part of an argv it runs, and commands that parse flags return flag.ErrHelp
// for one among them. hook reads none, since a hook prints nothing, and tool answers its own help flags, since its
// --help lists the tools and its NAME --help describes one. A removed form reads none either, since it is refused with
// any argument, a help flag included. step is no longer a subcommand, so a help flag after it is one of the arguments
// it refuses, and evidence, whose forms are gone, answers every argument with the usage error that names the tools.
func asksHelp(rest []string) bool {
	if len(rest) < 2 || rest[0] == "hook" || rest[0] == toolName || isRemovedForm(rest[0]) || rest[0] == stepName ||
		rest[0] == evidenceName {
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

// takesVerb reports whether subcommand name's first argument names a verb, such as change get, so the verb's first
// argument is an id, a file or a flag, never free text.
func takesVerb(name string) bool {
	switch name {
	case "fleet",
		changeName,
		planName,
		contractName,
		"session",
		routesName,
		runsName,
		"debug",
		"blueprint",
		commandName:
		return true
	}
	return false
}

// orrerydCommand runs a subcommand orreryd runs, not the owner: holder runs a session's held child and serves its
// holder socket, and release-step carries out a built-in release step and exits by its postcondition with the status
// releasestep.Main returns.
func orrerydCommand(ctx context.Context, name string, args []string, stdout, stderr io.Writer,
	getenv func(string) string) error {
	if name == "holder" {
		return runHolder(ctx, args, stderr, getenv)
	}
	if code := releasestep.Main(ctx, args, stdout, stderr); code != exitOK {
		return statusError{code: code}
	}
	return nil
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

// runOwnerAction runs `orrery hold`, the owner's command that orreryd answers over the session socket, and refuses
// `orrery step`: step is no longer a command, and its forms are the step tools, which `orrery tool` runs.
func runOwnerAction(ctx context.Context, opts globals, name string, args []string, stderr io.Writer,
	getenv func(string) string) error {
	if name == stepName {
		return toolUsagef("step is no longer a subcommand; its tools are step_status, step_check and step_resume")
	}
	return runHold(ctx, opts, args, stderr, getenv)
}

// cronWait is how long `orrery hook cron` waits for orreryd's answer before it denies the call.
const cronWait = 5 * time.Second

// runHook runs `orrery hook`, a no-op kept for one release, and `orrery hook cron`, which answers the cron tool call on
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
		fmt.Fprintf(stderr, "orrery: hook cron: %v\n", err)
	}
}

// unreachableCrons is the client of a `orrery hook cron` that cannot name orreryd. Each call fails with err, so the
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

// orreryCommand runs a subcommand that calls one of orreryd's services: run and gate take a grant of pool members,
// pools reads orreryd's pool status, routes imports a routes file, runs reads the process run record, and tool runs a
// tool of the tool table. gateway and node are not among those: gateway serves the Claude traffic gateway itself, and
// node runs the host itself. Both are dispatched here only to keep dispatch under its complexity limit.
func orreryCommand(
	ctx context.Context,
	opts globals,
	name string,
	args []string,
	stdin *os.File,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	switch name {
	case "run":
		return runCommand(ctx, opts, args, stdin, stdout, stderr, getenv)
	case evidenceName:
		return evidenceGone()
	case toolName:
		return runTool(ctx, opts, args, stdin, stdout, stderr, getenv)
	case "gate":
		return runGate(ctx, opts, args, stdin, stdout, stderr, getenv)
	case commandName:
		return runCommandVerb(ctx, opts, args, stdout, stderr, getenv)
	case "pools":
		return runPools(ctx, opts, args, stdout, getenv, time.Now)
	case routesName:
		return runRoutes(ctx, opts, args, stdout, getenv)
	case "gateway":
		return runGateway(ctx, args, stderr, getenv)
	case "node":
		return runNode(ctx, opts, args, stderr, getenv)
	case runsName:
		return runRuns(ctx, opts, args, stdout, stderr, getenv)
	default:
		return fmt.Errorf("orrery: %s is not a command orreryCommand runs", name)
	}
}

// evidenceGone answers `orrery evidence` with any arguments, bare included. Its forms are gone: each of its tools is
// reached as an MCP tool or as `orrery tool NAME` with its arguments as JSON on stdin, and the usage error says where
// the tools are listed.
func evidenceGone() error {
	return toolUsagef("evidence: its forms are gone; its tools are reached as MCP tools or as `orrery tool NAME` " +
		"with JSON on stdin")
}

// evidenceCall calls call and retries it while retryable accepts its error and rpcretry.Window has not passed on
// clock. It returns the response of the call that succeeded. The process run record calls through it as well.
func evidenceCall[Reply any](
	ctx context.Context,
	clock rpcretry.Clock,
	retryable func(error) bool,
	call func(context.Context) (*connect.Response[Reply], error),
) (*connect.Response[Reply], error) {
	var res *connect.Response[Reply]
	err := rpcretry.Do(ctx, clock, retryable, func(callCtx context.Context) error {
		var callErr error
		res, callErr = call(callCtx)
		return callErr
	})
	return res, errors.Join(err)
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
	var pools enginev1connect.PoolsClient
	if socket, sockErr := protocol.SocketPath(opts.daemonSocket, getenv); sockErr == nil {
		pools = enginev1connect.NewPoolsClient(
			cli.SessionHTTPClient(protocol.SessionSocketPath(socket)), cli.SessionBaseURL)
	}
	return runTmux(ctx, client, name, args, stdin, stdout, getenv, seenReporter(opts.daemonSocket, getenv), pools)
}

// runSession runs `orrery session` with the daemon socket, which names the session socket beside it, unless the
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

// runNotices runs `orrery notices` against the notices socket beside the daemon socket.
func runNotices(ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer,
	getenv func(string) string) error {
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return fmt.Errorf("notices: %w", err)
	}
	return errors.Join(cli.Notices(ctx, deskstream.SocketPath(socket), args, stdin, stdout))
}

// runDesk runs `orrery desk`. It keeps this machine's notice stream and each --host's open, shows each notice as a
// popup that plays --sound, and returns nil on SIGINT or SIGTERM once the streams have closed.
func runDesk(ctx context.Context, opts globals, args []string) error {
	flags := flag.NewFlagSet("orrery desk", flag.ContinueOnError)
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
		Orrery: executable,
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

// openServeStores returns the push store that registration writes and the pooled reader of orreryd's store file that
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

// runMCP runs `orrery mcp`. With no argument it serves the step, change, contract, evidence, cron, design, stage and
// failure tools over MCP on stdin and stdout until stdin closes. With --step it serves only the step tools, with the
// step instructions, which is the server a step session launches. Any other argument is a usage error. The tools are
// the ones on the session socket beside the daemon socket, so the command opens no listener and no store.
func runMCP(ctx context.Context, opts globals, args []string, stdin io.Reader, stdout io.Writer,
	getenv func(string) string) error {
	step := false
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--step":
		step = true
	default:
		return usagef("mcp takes no arguments but --step")
	}
	table, err := newToolTable(opts, getenv)
	if err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	server := table.Server()
	if step {
		server = table.StepServer()
	}
	if err := server.Serve(ctx, stdin, stdout); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}

// runDelivery calls the same authenticated services as the MCP tools. Plan reads and task lineage
// use the generated clients directly, so they can return complete historical records.
func runDelivery(
	ctx context.Context,
	opts globals,
	name string,
	args []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
	getenv func(string) string,
) error {
	if name == contractName && len(args) > 0 && args[0] == "accept" {
		return usagef(
			"contract: review the agreement and Plan, then use plan decide --url URL --device ID FILE|- with action begin",
		)
	}
	if name == planName && len(args) > 0 && args[0] == planDecide {
		target, err := planDecisionTarget(opts, args[1:], getenv)
		if err != nil {
			return err
		}
		if target.url != "" {
			delivery := orreryv1connect.NewDeliveryClient(cli.ServeHTTPClient(), target.url)
			return planCommand(ctx, delivery, []string{planDecide, target.file}, stdin, stdout, target.device)
		}
	}
	socket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	client := cli.SessionHTTPClient(protocol.SessionSocketPath(socket))
	caller := connect.WithInterceptors(stepmcp.CallerInterceptor(getenv))
	if name == planName {
		if len(args) > 0 && args[0] == "trace" {
			proofs := orreryv1connect.NewProofsClient(client, cli.SessionBaseURL, caller)
			return proofTrace(ctx, proofs, args[1:], stdout)
		}
		delivery := orreryv1connect.NewDeliveryClient(client, cli.SessionBaseURL, caller)
		return planCommand(ctx, delivery, args, stdin, stdout, "")
	}
	table, err := newToolTable(opts, getenv)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if name == contractName {
		return contractCommand(ctx, table, args, stdout)
	}
	epics := enginev1connect.NewEpicsClient(client, cli.SessionBaseURL, caller)
	return epicCommand(ctx, table, epics, args, stdout, stderr)
}

// serveOptions is the parsed command line of `orrery serve`. controlTimeout is the --control-timeout test seam: the
// bound of each call serve forwards to orreryd, or zero for the server's default.
type serveOptions struct {
	listen         string
	metricsListen  string
	logins         listFlag
	pushHosts      listFlag
	fleetSecret    string
	controlTimeout time.Duration
}

// parseServeFlags parses the arguments of `orrery serve`. --listen and at least one --allow-login are required, and no
// --push-host gives the default push host. --control-timeout is a test seam the usage text does not list: a test that
// runs serve as a binary bounds its forwards to orreryd with a duration no passing run reaches, so that a forward a
// loaded machine carries out slowly is not cut off as late. A negative one is a usage error.
func parseServeFlags(args []string) (serveOptions, error) {
	flags := flag.NewFlagSet("orrery serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var parsed serveOptions
	flags.StringVar(&parsed.listen, "listen", "", "loopback address to serve on")
	flags.StringVar(&parsed.metricsListen, "metrics-listen", "", "loopback address to serve /metrics on")
	flags.Var(&parsed.logins, "allow-login", "Tailscale login the API admits, repeatable")
	flags.Var(&parsed.pushHosts, "push-host", "push relay host a subscription may name, repeatable")
	flags.StringVar(&parsed.fleetSecret, "fleet-secret", "",
		"file that holds the fleet secret of the hosts.toml agents")
	flags.DurationVar(&parsed.controlTimeout, "control-timeout", 0,
		"test seam: bound of each call forwarded to orreryd, in place of the default")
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

// runServe runs `orrery serve`. It serves the HTTP API for the tmux server named by opts on the loopback address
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

// serveSessionConfig returns a server.Config holding only the clients of orreryd's services on the session socket
// beside the daemon socket opts names: Engine, Steps, Pools, Changes, Fleet, the Epics client as
// EpicStore and EpicCommands, Evidence, Proofs, ContractCommands, StageCommands, DeliveryCommands, AccountCommands,
// DeviceCommands and InboxCommands. None carries a caller header, so a command serve forwards is the owner's.
// A daemon socket that does not resolve leaves them all nil, and each service they back answers unavailable.
func serveSessionConfig(opts globals, getenv func(string) string) server.Config {
	daemonSocket, err := protocol.SocketPath(opts.daemonSocket, getenv)
	if err != nil {
		return server.Config{}
	}
	sessionClient := cli.SessionHTTPClient(protocol.SessionSocketPath(daemonSocket))
	epics := enginev1connect.NewEpicsClient(sessionClient, cli.SessionBaseURL)
	return server.Config{
		Engine:           enginev1connect.NewEngineClient(sessionClient, cli.SessionBaseURL),
		Steps:            enginev1connect.NewStepsClient(sessionClient, cli.SessionBaseURL),
		Pools:            enginev1connect.NewPoolsClient(sessionClient, cli.SessionBaseURL),
		Changes:          enginev1connect.NewChangesClient(sessionClient, cli.SessionBaseURL),
		Fleet:            fleetv1connect.NewHostsClient(sessionClient, cli.SessionBaseURL),
		EpicStore:        epics,
		EpicCommands:     epics,
		Evidence:         enginev1connect.NewEvidenceClient(sessionClient, cli.SessionBaseURL),
		ContractCommands: enginev1connect.NewContractsClient(sessionClient, cli.SessionBaseURL),
		StageCommands:    enginev1connect.NewStageClient(sessionClient, cli.SessionBaseURL),
		DeliveryCommands: orreryv1connect.NewDeliveryClient(sessionClient, cli.SessionBaseURL),
		Proofs:           orreryv1connect.NewProofsClient(sessionClient, cli.SessionBaseURL),
		AccountCommands:  enginev1connect.NewAccountsClient(sessionClient, cli.SessionBaseURL),
		DeviceCommands:   enginev1connect.NewDevicesClient(sessionClient, cli.SessionBaseURL),
		InboxCommands:    enginev1connect.NewInboxClient(sessionClient, cli.SessionBaseURL),
	}
}

// serveUsageLedger returns the reader of the LLM ledger file beside orreryd's store, which the Usage API answers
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
		return serveUntilDone(ctx, ln, handler, shutdown)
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
	apiErr := serveUntilDone(runCtx, ln, handler, shutdown)
	cancel()
	return errors.Join(apiErr, <-metricsDone)
}

// net/http gives a preconnected client over five seconds to send its first
// header on Shutdown. Reserve the shutdown window for actual requests instead.
// A nil waiting map means draining has begun, including for an Accept racing it.
type firstRequests struct {
	mu      sync.Mutex
	waiting map[net.Conn]struct{}
}

func (p *firstRequests) observe(conn net.Conn, state http.ConnState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case state != http.StateNew:
		delete(p.waiting, conn)
	case p.waiting == nil:
		_ = conn.Close()
	default:
		p.waiting[conn] = struct{}{}
	}
}

func (p *firstRequests) drain() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for conn := range p.waiting {
		_ = conn.Close()
	}
	p.waiting = nil
}

// serveUntilDone serves handler on ln until ctx is done, then shuts down and returns nil. It stops the server only
// when Shutdown returns, which waits for open streams, so it closes shutdown first to end every open Watch stream.
func serveUntilDone(ctx context.Context, ln net.Listener, handler http.Handler, shutdown chan struct{}) error {
	pending := firstRequests{waiting: make(map[net.Conn]struct{})}
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: serveHeaderTimeout, ConnState: pending.observe}
	serving := make(chan error, 1)
	go func() { serving <- httpServer.Serve(ln) }()
	select {
	case serveErr := <-serving:
		return fmt.Errorf("serve: %w", serveErr)
	case <-ctx.Done():
	}
	close(shutdown)
	pending.drain()
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), serveShutdownTimeout)
	defer cancel()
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
			fmt.Fprintf(errs, "orrery serve: report input: %v\n", err)
		}
	}
}

// runTmux runs a subcommand that works on the tmux server client talks to. report is the seen reporter for seen, and
// pools reads the pools for tree's pools view.
func runTmux(ctx context.Context, client *tmuxctl.Client, name string, args []string, stdin *os.File,
	out io.Writer, getenv func(string) string, report cli.SeenReporter, pools enginev1connect.PoolsClient) error {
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
		return tree(ctx, client, args, stdin, out, getenv, report, pools)
	default:
		return runDebug(ctx, client, args, out, getenv)
	}
}

// shellOpen runs `orrery shell`, which opens the popup shell for one directory on the client at one tty.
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

// tree runs `orrery tree`, which shows the pane tree on the client at --client. N on a row runs the picker for that
// row's directory, and the picker's choice switches the same client.
func tree(ctx context.Context, client *tmuxctl.Client, args []string, stdin *os.File, stdout io.Writer,
	getenv func(string) string, report cli.SeenReporter, pools enginev1connect.PoolsClient) error {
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
		ReportSeen: report, Pools: pools, Panes: panes, Input: stdin, Output: stdout})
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

// openCommand runs `orrery open`. It runs the plan for args, or the picker when args name neither a session nor a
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
	orrery, err := os.Executable()
	if err != nil {
		return fmt.Errorf("open tree: locate orrery binary: %w", err)
	}
	popup := "display-popup -c " + quoteTmux(tty) + " -E " +
		quoteTmux(quoteShell(orrery)+" tree --client "+quoteShell(tty))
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
	orrery, err := os.Executable()
	if err != nil {
		return fmt.Errorf("open tree: locate orrery binary: %w", err)
	}
	command := strings.ReplaceAll(quoteShell(orrery)+" tree --client "+quoteShell(tty), "#", "##")
	popupCtx := context.WithoutCancel(ctx)
	go func() {
		if _, popupErr := client.Run(popupCtx, "display-popup", "-c", tty, "-E", command); popupErr != nil {
			fmt.Fprintf(stderr, "%s%v\n", openTreeErrorPrefix, popupErr)
		}
	}()
	return nil
}

// openTreeErrorPrefix starts the line an attached open writes when its tree's popup command fails.
const openTreeErrorPrefix = "orrery open: tree: "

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

// openConfig returns the picker's configuration: claude as an absolute path found on orrery's PATH, $HOME/Personal as
// the default root of new projects, $HOME as the directory the intent lookup names relative to, the directory trees of
// the roots file, the archive of closed Claude panes, and the reader of orreryd's store.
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

// absLookPath returns the absolute path of the binary name on orrery's PATH.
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

// tmuxConf runs `orrery tmux-conf [--binary PATH]`, which prints the orrery tmux plugin for the orrery binary at PATH,
// or for this binary's own path when PATH is not given. A stable PATH, such as a profile's bin/orrery, keeps a running
// tmux server's bindings and hooks working after the binary they were printed for is replaced. It needs no tmux server.
func tmuxConf(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("tmux-conf", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	binary := flags.String("binary", "", "the orrery binary the plugin runs")
	if err := flags.Parse(args); err != nil {
		return usagef("tmux-conf: %w", err)
	}
	if flags.NArg() > 0 {
		return usagef("tmux-conf: unexpected argument %q", flags.Arg(0))
	}
	orrery := *binary
	if orrery == "" {
		var err error
		if orrery, err = os.Executable(); err != nil {
			return fmt.Errorf("tmux-conf: locate orrery binary: %w", err)
		}
	}
	if err := tmuxconf.Print(stdout, orrery); err != nil {
		return fmt.Errorf("tmux-conf: %w", err)
	}
	return nil
}

// helpCommand runs `orrery help`, which writes the help card for the tmux server's prefix, or the HTML page with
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

// isSendFlag reports whether name is a flag of `orrery send`.
func isSendFlag(name string) bool {
	switch name {
	case "pane", "text", "keys", "expect-question":
		return true
	default:
		return false
	}
}

// runDebug runs `orrery debug`, whose subcommands are summarize and queue-replay.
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
