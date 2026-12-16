// Command orreryd is the orrery daemon. It routes each host's waiting and done pane notifications to the desk stream and
// Web Push, from the pane reports each host's node sends its Keeper. With --sessions it also serves the engine session
// socket: the enginehost Manager, Steps, Writer, pools and evidence, and the planner and build runners. The controller's
// own machine reaches it through its node, which binds the daemon socket and the notices socket. With --metrics-listen
// it serves /metrics and POST /alerts on that address.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/alertinbox"
	"github.com/joshsymonds/orrery/internal/alerts"
	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/clientsend"
	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/designnotice"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/gates"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/sdnotify"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/startctx"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/telemetry"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// envAnthropicBaseURL is the settings env key that sets claude's API base URL.
const envAnthropicBaseURL = "ANTHROPIC_BASE_URL"

// envNotifySocket is the variable systemd sets to the socket that takes READY=1 for a Type=notify unit.
const envNotifySocket = "NOTIFY_SOCKET"

const (
	defaultClaude = "claude"
	// notifyTimeout bounds each notification request.
	notifyTimeout = 10 * time.Second
	// flightThreshold is how long a start to READY or a sessions reconcile may take before the flight recorder writes
	// a trace, and how long a start may run before the start watch writes its goroutine stacks.
	flightThreshold = 10 * time.Second
	// flightDirName is the directory beside the store that holds the flight traces.
	flightDirName = "traces"
	// noticeLogName is the notice log's file name, beside the push store.
	noticeLogName = "notices.jsonl"
	// readWindow is how long after a read report its pane still counts as read, so a waiting notice for it is held.
	readWindow = 30 * time.Second
	// storeOpenRetry is how long openStore waits before it tries a busy store open again.
	storeOpenRetry = 2 * time.Second
	// waitingBody and doneBody stand in for an empty question or summary.
	waitingBody = "waiting for input"
	doneBody    = "done"
)

const usageText = `usage: orreryd [-L NAME | -S PATH] [--socket PATH] [--claude PATH] [--summary-model CONTEXT=MODEL]...
               [--push-host HOST]... [--sessions] [--session-shell PATH]
               [--holder-scope PATH] [--metrics-listen ADDR] [--relay-listen ADDR] [--fleet-secret FILE]
               [--gateway URL]

flags:
  -L NAME           tmux server by name (tmux -L)
  -S PATH           tmux server by socket path (tmux -S); not together with -L
  --socket PATH     daemon socket (default ORRERY_SOCKET, then $XDG_RUNTIME_DIR/orrery/orreryd.sock)
  --claude PATH     claude binary the summarizer runs (default claude)
  --summary-model CONTEXT=MODEL
                    summary model for a proxy context; repeat for each context
  --push-host HOST  push relay host a Web Push subscription may name; repeat for each host
                    (default ntfy.sh)
  --sessions        serve the engine session service on sessions.sock beside the daemon socket
  --session-shell PATH
                    absolute login shell that starts each session (default $SHELL)
  --holder-scope PATH
                    systemd-run binary that runs each session's holder in its own user scope, and each
                    agent gate's test run in its sandbox (default: none, the holder starts plainly and
                    no test run runs)
  --metrics-listen ADDR
                    serve /metrics on ADDR, a loopback IP literal with a port (default: none)
  --relay-listen ADDR
                    serve the relay that admits the hosts.toml agents on ADDR, host:port (default: none)
  --fleet-secret FILE
                    file that holds the fleet secret the relay of --relay-listen admits calls by, and that the
                    hosts.toml agents are called with (default: none)
  --gateway URL     probe each idle account's usage limits through the gateway at URL, an absolute http or
                    https URL (default: none, no limit probes)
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

// options holds the parsed command line.
type options struct {
	server          tmuxctl.Server
	defaultServer   tmuxctl.Server // the default socket, set only when server is zero
	socket          string
	claude          string
	models          map[string]string
	pushHosts       []string
	sessions        bool
	sessionShell    string
	holderScope     string
	judgeDelay      time.Duration           // the --judge-delay test seam's wait, route.JudgeDelay by default
	judgeTimeout    time.Duration           // the --judge-timeout test seam's bound, route.JudgeTimeout by default
	storeBusy       time.Duration           // the --store-busy-timeout test seam's wait, store.BusyTimeout by default
	metricsListen   string                  // the --metrics-listen address, "" when unset
	relayListen     string                  // the --relay-listen address, "" when unset
	fleetSecret     string                  // the --fleet-secret file that holds the fleet secret, "" when unset
	gateway         string                  // the --gateway URL every limit probe is sent to, "" when unset
	metrics         *telemetry.Daemon       // set by startMetrics when metricsListen is set, nil otherwise
	metricsHandlers []connect.HandlerOption // set by startMetrics when metricsListen is set, nil otherwise
	webhook         *alerts.Webhook         // the POST /alerts intake, set by startMetrics when metricsListen is set
	metricsStop     func()                  // stops and waits for the metrics listener; set by startMetrics, nil otherwise
	inboxStore      *store.Reader           // the store the host inbox gauge reads per scrape; set by run, nil when unnamed
	notifySocket    string                  // the NOTIFY_SOCKET value orreryd started with, "" when unset
	// holdReconcile is a test seam: reconcile calls it before it starts, and production leaves it nil.
	holdReconcile func(ctx context.Context)
	// clock is a test seam: the clock the flight recorder times the start and reconcile phases on. Production leaves
	// it nil, which is time.Now.
	clock func() time.Time
	// startStacksTimer is a test seam: the timer the start watch arms in place of time.AfterFunc. It is given the delay
	// and the function to call once the delay has passed, and returns the timer's stop. Production leaves it nil.
	startStacksTimer func(delay time.Duration, fire func()) func() bool
	// startAwait is a test seam: when set, the Keeper calls it with the host and the kind of each host work the start
	// refuses to wait on (see newHostKeeperOn). Production leaves it nil.
	startAwait func(host, kind string)
	// grantAfter is a test seam: the timer the grants broker arms in place of time.AfterFunc, for its watches and its
	// other delays (see grants.Config.AfterFunc). Production leaves it nil.
	grantAfter func(d time.Duration, f func()) func() bool
	// attentionTicks is a test seam: when set, the attention loop passes at each value it delivers in place of every
	// five seconds, and production leaves it nil.
	attentionTicks <-chan time.Time
	// epicWrites is a test seam: when set, the store's epics-changed hook calls it with the epics a write moved, after
	// the flow's wake and the due pass's wake. Production leaves it nil.
	epicWrites func(epics []string)
	// driveListener is a test seam: when set, the flow calls it with each host drive's start and end, as Config.Drives
	// is told. Production leaves it nil.
	driveListener func(interpret.DriveEvent)
	// owned is the relay of the Results that settle a drive's Work, which startFlow sets the flow to. serve sets it to
	// the hub's relay, and a test that starts sessions without one leaves it nil.
	owned *ownedRelay
	// clientSettled is the relay of the Results that settle a pane message's Work, which startClientSender sets to the
	// client sender's Settled. serve sets it to the hub's relay, and a test that starts sessions without one leaves it
	// nil.
	clientSettled *clientSettledRelay
	// clients and clientQueue are the device registry and item queue of the client inbox, which startSessions uses in
	// place of the empty ones newSessionHost makes. Production leaves them nil.
	clients     clientinbox.Registry
	clientQueue clientinbox.Queue
	// clientParts is the client inbox serve builds over the store, which startSessions gives the host. It is the zero
	// clientInbox without a store, and in a start that does not come through serve.
	clientParts clientInbox
	// hostFiles is the relay's routed hosts, which startSessions sets to the Hosts it routes work through. serve sets it
	// to the relay's own (see remoteFiles).
	hostFiles *remoteFiles
	// storeRetryAfter is a test seam: openStore waits on the channel it returns for a busy store open to be tried again,
	// in place of time.After. Production leaves it nil.
	storeRetryAfter func(time.Duration) <-chan time.Time
	// tidyTicks is a test seam: the tidy runs its store prune at each value it delivers, in place of every tidyInterval.
	// Production leaves it nil.
	tidyTicks <-chan time.Time
	// dueNow is a test seam: the clock the due pass reads to decide which limited steps are due. Production leaves it
	// nil, which is time.Now. A test whose steps carry fixed reset dates sets it, so the real date never makes them due.
	dueNow func() time.Time
	// wardenSteps is a test seam: the warden is given the Steps this returns for the daemon's own, so a test is told of
	// each step the warden starts. Production leaves it nil, which gives the warden the daemon's Steps as they are.
	wardenSteps func(enginehost.EvidenceSteps) enginehost.EvidenceSteps
	// rehomeNow is a test seam: the clock the park-question rehome at start stamps its closes and parks with. Production
	// leaves it nil, which is time.Now.
	rehomeNow func() time.Time
	// relayNow is a test seam: the clock the notice relay's watching and viewing checks read as now (relay.now).
	// Production leaves it nil, which is time.Now. A test that reports a read sets it to the read's second, so a loaded
	// machine never ages the read out of readWindow before the test ends.
	relayNow func() time.Time
	// cronNow is a test seam: the clock the cron answers and the cron scheduler read as now. Production leaves it nil,
	// which is time.Now.
	cronNow func() time.Time
	// cronTimers is a test seam: the timers the cron scheduler arms in place of time.NewTimer. Production leaves it nil.
	cronTimers func(time.Duration) enginehost.CronTimer
	// cronDeliver is a test seam: the delivery the cron scheduler calls in place of Manager.DeliverCron. Production
	// leaves it nil.
	cronDeliver func(context.Context, enginehost.DeliverRequest) error
	// host is a test seam: the host name the desk stream, the notices and the grants broker use in place of
	// os.Hostname. Production leaves it "".
	host string
	// orrery is the controller's one name, which controllerHost gives: the top-level name of hosts.toml when it is set,
	// else the machine's host name. serve sets it, and the components the pane and relay wiring build take it from here.
	// A test that calls startSessions directly leaves it "", which names no host.
	orrery string
	// fleet is the Fleet service's router and desk. serve sets it to the notice router and desk hub it builds, and
	// startSessionSocket serves it on the relay and the session socket. A test that calls startSessions directly
	// leaves it nil.
	fleet *enginehost.Fleet
	// flowTicks is a test seam: the path the flow appends a line to after each pass, and each SIGUSR1 starts a pass in
	// place of the flow's five-second ticks. Production leaves it "".
	flowTicks string
	flight    *telemetry.Flight // the flight recorder run starts, nil when it could not start
	started   time.Time         // when run began, the start of the start phase
	// callerEventPassed is a test seam: the function the caller-event delivery calls after each of its passes returns, so
	// a test counts the passes. Production leaves it nil.
	callerEventPassed func()
	// callerEventTimer is a test seam: the timer the caller-event delivery arms for its retry in place of time.NewTimer.
	// Production leaves it nil.
	callerEventTimer func(time.Duration) (<-chan time.Time, func() bool)
	// callerWakePane is a test seam: the function the caller-event delivery calls in place of the controller's node's pane
	// wake to send text to a pane caller on the controller's machine. Production leaves it nil.
	callerWakePane func(ctx context.Context, server, pane, text string) (bool, error)
	// paneAgents are the agents of the hosts file, by host name, through which the caller-event delivery wakes a pane
	// caller on a remote host (see newCallerEvents). startSessions loads them from the hosts file; a test that calls
	// newCallerEvents directly leaves them nil.
	paneAgents map[string]enginehost.PaneWaker
	// relayWhoIs is a test seam: the WhoIs the relay of --relay-listen admits its connections by, in place of
	// node.Tailnet(). Production leaves it nil.
	relayWhoIs node.WhoIs
	// fleetRuntime is a test seam: the installed runtime the activated fleet verifies, the executable its controller
	// derives the running output from and the release it accepts, in place of the running binary and the installed
	// profile (see controllerOpenerOf). Production leaves it nil.
	fleetRuntime *fleetRuntimeSeam
	// intervals is the clock orreryd reads its intervals from, which run builds with clock.FromEnv: the wall clock unless
	// ORRERY_CLOCK names a driven clock. startSessions hands it to the sessionHost, and the grants broker reads it there.
	intervals clock.Clock
	// environ is a test seam: the base environment the controller's children, its git and its agents start from, which
	// baseEnviron resolves. Production leaves it nil, which is the process's own environment.
	environ []string
	// hostWrap is a test seam: it wraps each host that startSessions puts in its hostexec.Map, the controller's Local and
	// each hosts.toml host's Exec, by the host's name, in place of the host itself (see wrapHost). Production leaves
	// it nil.
	hostWrap func(name string, host hostexec.Host) hostexec.Host
	// plannerWrap is a test seam: it wraps the store the planner's turns settle through, given the Hosts the pass's
	// components are given (passHosts), in place of the store itself (see startSessions). Production leaves it nil.
	plannerWrap func(st planner.Store, hosts hostexec.Hosts) planner.Store
	// nodeClock is a test seam: the clock that each fleethost.Host of a hosts.toml host times its holder and retry waits
	// on (fleethost.Config.Clock), in place of holder.SystemClock. It is the holder clock of those hosts only, and nothing
	// else reads it. Production leaves it nil.
	nodeClock holder.Clock
	// probeNow is a test seam: the clock the limit prober reads in place of time.Now. Production leaves it nil.
	probeNow func() time.Time
	// probeExec is a test seam: the Exec the limit prober runs each probe with in place of running claude. Production
	// leaves it nil.
	probeExec func(ctx context.Context, cmd *exec.Cmd) error
	// probeTimer is a test seam: the timer the limit prober arms between its passes in place of time.NewTimer.
	// Production leaves it nil.
	probeTimer func(time.Duration) (<-chan time.Time, func() bool)
}

// repeatFlag is a repeatable string flag. It collects the values in the order given.
type repeatFlag []string

// String implements flag.Value.
func (h *repeatFlag) String() string {
	return strings.Join(*h, ",")
}

// Set implements flag.Value.
func (h *repeatFlag) Set(value string) error {
	*h = append(*h, value)
	return nil
}

// modelFlag is the repeatable --summary-model flag. It maps each proxy context to its summary model.
type modelFlag map[string]string

// String implements flag.Value.
func (m modelFlag) String() string {
	return ""
}

// Set implements flag.Value. It splits value at its first "=" and refuses an empty side or a repeated context.
func (m modelFlag) Set(value string) error {
	name, model, found := strings.Cut(value, "=")
	if !found || name == "" || model == "" {
		return fmt.Errorf("want CONTEXT=MODEL, got %q", value)
	}
	if _, repeated := m[name]; repeated {
		return fmt.Errorf("context %q given twice", name)
	}
	m[name] = model
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

// run starts orreryd with the command line args and returns its exit code. It exits 0 after SIGINT or SIGTERM.
func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	// start is when orreryd began, the start of the start phase that the flight recorder times to READY.
	start := time.Now()
	// The notify socket is read and removed before anything captures the environment, so no child inherits it.
	notifySocket := getenv(envNotifySocket)
	if err := os.Unsetenv(envNotifySocket); err != nil {
		return report(stdout, stderr, fmt.Errorf("unset %s: %w", envNotifySocket, err))
	}
	opts, err := parseFlags(args, getenv)
	if err != nil {
		return report(stdout, stderr, err)
	}
	opts.notifySocket = notifySocket
	opts.started = start
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	// The clock is the one value orreryd reads its intervals from: the wall clock, unless ORRERY_CLOCK names a driven
	// clock. A clock that cannot be opened fails the start, and a driven clock is closed as run returns.
	clk, err := clock.FromEnv(getenv)
	if err != nil {
		return report(stdout, stderr, fmt.Errorf("start clock: %w", err))
	}
	opts.intervals = clk
	defer closeClock(clk, logger)
	// The recorder starts whether or not --metrics-listen is set, and stops when run returns.
	opts.flight = startFlight(ctx, getenv, flightThreshold, logger)
	defer opts.flight.Stop()
	opts.inboxStore = inboxStoreReader(ctx, getenv, logger)
	// The metrics address is bound before any socket exists, so a refused address fails before the daemon socket does.
	if err := startMetrics(ctx, &opts, start, logger); err != nil {
		return report(stdout, stderr, err)
	}
	return report(stdout, stderr, serve(ctx, opts, logger, getenv))
}

// closeClock closes clk when it is a driven clock, which holds a watch of its directory, and logs a close that fails. The
// wall clock holds nothing and is left as it is.
func closeClock(clk clock.Clock, logger *slog.Logger) {
	closer, ok := clk.(io.Closer)
	if !ok {
		return
	}
	if err := closer.Close(); err != nil {
		logger.Error("close driven clock", "error", err)
	}
}

// inboxStoreReader returns a reader of the store that the host inbox gauge reads at each scrape. A store path that
// cannot be named is logged, and nil is returned, so the gauge is off and orreryd serves on.
func inboxStoreReader(ctx context.Context, getenv func(string) string, logger *slog.Logger) *store.Reader {
	storePath, err := store.Path(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "host inbox gauge off, serving anyway", "error", err)
		return nil
	}
	return store.NewReader(storePath)
}

// startFlight starts the flight recorder over the traces directory beside the store, so a phase that takes longer than
// threshold writes a trace there. A recorder that cannot start is logged and nil is returned, so orreryd serves on.
func startFlight(
	ctx context.Context,
	getenv func(string) string,
	threshold time.Duration,
	logger *slog.Logger,
) *telemetry.Flight {
	storePath, err := store.Path(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "flight recorder off, serving anyway", "error", err)
		return nil
	}
	dir := filepath.Join(filepath.Dir(storePath), flightDirName)
	flight, err := telemetry.StartFlight(dir, threshold)
	if err != nil {
		logger.ErrorContext(ctx, "start flight recorder, serving anyway", "dir", dir, "error", err)
		return nil
	}
	return flight
}

// observeFlight writes a flight trace named for phase when took is over the flight threshold. A write that fails is
// logged and serving goes on. A nil flight writes nothing.
func observeFlight(
	ctx context.Context,
	logger *slog.Logger,
	flight *telemetry.Flight,
	phase string,
	took time.Duration,
) {
	if err := flight.Observe(phase, took); err != nil {
		logger.ErrorContext(ctx, "write flight trace, serving anyway", "phase", phase, "error", err)
	}
}

// report prints err to stderr and returns the exit code it maps to. A nil err exits 0 silently. A help flag is a
// request for the usage, which goes to stdout, and exits 0.
func report(stdout, stderr io.Writer, err error) int {
	var usage usageError
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usageText)
		return exitOK
	case errors.As(err, &usage):
		fmt.Fprintf(stderr, "orreryd: %s\n%s", usage.msg, usageText)
		return exitUsage
	default:
		fmt.Fprintf(stderr, "orreryd: %v\n", err)
		return exitFailure
	}
}

// hostName is the --host test seam's name when it is set, and os.Hostname otherwise.
func hostName(seam string) (string, error) {
	if seam != "" {
		return seam, nil
	}
	host, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("read the machine's host name: %w", err)
	}
	return host, nil
}

// controllerHost returns the controller's one name: the top-level name of the hosts file that getenv locates when the file
// sets one, and the machine's host name, which hostName gives, otherwise. Every place orreryd names the controller's host
// uses this name. A host name that is empty, a hosts file that does not load, a hosts file whose default names neither
// the one name nor a listed host, and a hosts file that lists a host with no usable fleet secret in the --fleet-secret
// file of opts are errors. With neither XDG_CONFIG_HOME nor HOME set there is no hosts file to locate, so the controller
// is named by its host name, as it is without a hosts file.
func controllerHost(opts options, getenv func(string) string) (string, error) {
	host, err := hostName(opts.host)
	if err != nil {
		return "", fmt.Errorf("host name: %w", err)
	}
	if host == "" {
		return "", errors.New("host name is empty")
	}
	var file hosts.File
	if _, pathErr := hosts.Path(getenv); pathErr == nil {
		loaded, err := hosts.Load(getenv)
		if err != nil {
			return "", fmt.Errorf("load hosts: %w", err)
		}
		file = loaded
	}
	name := host
	if file.Name != "" {
		name = file.Name
	}
	if file.Default != "" && file.Default != name && !listsHost(file, file.Default) {
		return "", fmt.Errorf(
			"hosts file default %q names neither the controller's name %q nor a listed host", file.Default, name)
	}
	if _, err := fleetSecretOf(file, opts.fleetSecret); err != nil {
		return "", err
	}
	return name, nil
}

// nameControllerRows renames the rows of st that name the machine's host name, which hostName gives for seam, as the
// controller's one name, name, in one write, before anything reads them. Rows stored before the controller had one name
// name the machine. Equal names write nothing. A nil st has no rows to rename. The write runs on a context that ctx's
// cancellation does not reach, for the reason nameUnhosted gives.
func nameControllerRows(ctx context.Context, st *store.Store, seam, name string) error {
	if st == nil {
		return nil
	}
	machine, err := hostName(seam)
	if err != nil {
		return fmt.Errorf("host name: %w", err)
	}
	if _, err := st.RenameControllerHost(context.WithoutCancel(ctx), machine, name); err != nil {
		return fmt.Errorf("rename the controller's rows from its host name: %w", err)
	}
	return nil
}

// nameUnhosted names the rows of st that have no host as name, once the store is open: the session rows, and the
// notice, notice history and pushed rows of a pane. A nil st has no rows to name. The writes run on a context that
// ctx's cancellation does not reach: they are short writes that must finish so every row reads its host, so a shutdown
// signal that arrives during them lets them commit rather than failing startup.
func nameUnhosted(ctx context.Context, st *store.Store, name string) error {
	if st == nil {
		return nil
	}
	if _, err := st.NameUnhostedSessions(context.WithoutCancel(ctx), name); err != nil {
		return fmt.Errorf("name the controller's rows: %w", err)
	}
	if err := st.NameUnhostedPaneRows(context.WithoutCancel(ctx), name); err != nil {
		return fmt.Errorf("name the controller's pane rows: %w", err)
	}
	return nil
}

// nameUnhostedDesigns names the design rows of st that have no host as host, the controller's host name that the
// Designs service places a design on, once the store is open. A design stored before its host was known reads host
// after this. A nil st has no rows to name. The write runs on a context that ctx's cancellation does not reach, for
// the reason nameUnhosted gives.
func nameUnhostedDesigns(ctx context.Context, st *store.Store, host string) error {
	if st == nil {
		return nil
	}
	if _, err := st.NameUnhostedDesigns(context.WithoutCancel(ctx), host); err != nil {
		return fmt.Errorf("name the controller's designs: %w", err)
	}
	return nil
}

// checkClockSeams refuses a negative --due-at or --relay-at as a usage error.
func checkClockSeams(dueAt, relayAt int64) error {
	if dueAt < 0 {
		return usagef("--due-at must not be negative, got %d", dueAt)
	}
	if relayAt < 0 {
		return usagef("--relay-at must not be negative, got %d", relayAt)
	}
	return nil
}

// checkFlagValues refuses the values checkClockSeams and checkGateway refuse, as usage errors.
func checkFlagValues(dueAt, relayAt int64, gateway string) error {
	if err := checkClockSeams(dueAt, relayAt); err != nil {
		return err
	}
	return checkGateway(gateway)
}

// checkGateway refuses a --gateway value that is not an absolute http or https URL with a host, as a usage error. An
// empty value names no gateway, so it is accepted.
func checkGateway(gateway string) error {
	if gateway == "" {
		return nil
	}
	parsed, err := url.Parse(gateway)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return usagef("--gateway needs an absolute http or https URL with a host, got %q", gateway)
	}
	return nil
}

// unixClock is the clock of a test seam that names unix seconds, --due-at's or --relay-at's: nil, which is time.Now, for
// zero, and otherwise a clock stopped at unix second at.
func unixClock(at int64) func() time.Time {
	if at == 0 {
		return nil
	}
	return func() time.Time { return time.Unix(at, 0) }
}

// routeJudgeDelay is the route.Config.JudgeDelay of the --judge-delay wait d: d itself, or route.NoJudgeDelay for zero,
// which route.Config reads as its default.
func routeJudgeDelay(d time.Duration) time.Duration {
	if d == 0 {
		return route.NoJudgeDelay
	}
	return d
}

// checkLimits refuses a negative --judge-delay or --store-busy-timeout, and a --judge-timeout that is not positive, each
// as a usage error.
func checkLimits(judgeDelay, judgeTimeout, storeBusy time.Duration) error {
	if judgeDelay < 0 {
		return usagef("--judge-delay must not be negative, got %v", judgeDelay)
	}
	if judgeTimeout <= 0 {
		return usagef("--judge-timeout must be positive, got %v", judgeTimeout)
	}
	if storeBusy < 0 {
		return usagef("--store-busy-timeout must not be negative, got %v", storeBusy)
	}
	return nil
}

// parseFlags reads the command line and resolves the daemon socket. Every error it returns is a usage error.
func parseFlags(args []string, getenv func(string) string) (options, error) {
	flags := flag.NewFlagSet("orreryd", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	tmuxName := flags.String("L", "", "tmux server name")
	tmuxSocket := flags.String("S", "", "tmux server socket path")
	daemonSocket := flags.String("socket", "", "daemon socket path")
	claude := flags.String("claude", defaultClaude, "claude binary to run")
	models := modelFlag{}
	flags.Var(models, "summary-model", "summary model as CONTEXT=MODEL")
	var pushHosts repeatFlag
	flags.Var(&pushHosts, "push-host", "push relay host, repeatable")
	sessions := flags.Bool("sessions", false, "serve the engine session service")
	sessionShell := flags.String("session-shell", getenv("SHELL"), "login shell that starts each session")
	holderScope := flags.String("holder-scope", "", "systemd-run binary that runs each session's holder")
	metricsListen := flags.String("metrics-listen", "", "loopback address that serves /metrics")
	relayListen := flags.String("relay-listen", "", "address the relay of the hosts.toml agents listens on")
	fleetSecret := flags.String("fleet-secret", "", "file that holds the fleet secret of the relay and hosts agents")
	gateway := flags.String("gateway", "", "gateway URL every limit probe is sent to")
	flowTicks := flags.String("flow-ticks", "", "test seam: file each flow pass appends a line to")
	dueAt := flags.Int64("due-at", 0, "test seam: unix seconds the due pass reads as now")
	relayAt := flags.Int64("relay-at", 0, "test seam: unix seconds the notice relay's watching checks read as now")
	hostName := flags.String("host", "", "test seam: host name in place of the machine's")
	judgeDelay := flags.Duration("judge-delay", route.JudgeDelay, "test seam: wait of a done before its judge")
	judgeTimeout := flags.Duration("judge-timeout", route.JudgeTimeout, "test seam: bound of a done's judge")
	storeBusy := flags.Duration("store-busy-timeout", store.BusyTimeout,
		"test seam: how long a store write waits for the write lock")
	if err := flags.Parse(args); err != nil {
		return options{}, usagef("%w", err)
	}
	if flags.NArg() > 0 {
		return options{}, usagef("unexpected argument %q", flags.Arg(0))
	}
	if *tmuxName != "" && *tmuxSocket != "" {
		return options{}, usagef("-L and -S are mutually exclusive")
	}
	if *claude == "" {
		return options{}, usagef("--claude is empty")
	}
	if err := checkLimits(*judgeDelay, *judgeTimeout, *storeBusy); err != nil {
		return options{}, err
	}
	if err := checkFlagValues(*dueAt, *relayAt, *gateway); err != nil {
		return options{}, err
	}
	if *sessions && !filepath.IsAbs(*sessionShell) {
		return options{}, usagef("--sessions needs an absolute --session-shell, got %q", *sessionShell)
	}
	if *holderScope != "" && !filepath.IsAbs(*holderScope) {
		return options{}, usagef("--holder-scope needs an absolute path, got %q", *holderScope)
	}
	socket, err := protocol.SocketPath(*daemonSocket, getenv)
	if err != nil {
		return options{}, usagef("%v", err)
	}
	if len(pushHosts) == 0 {
		pushHosts = repeatFlag{push.DefaultPushHost}
	}
	server := tmuxctl.Server{Name: *tmuxName, Socket: *tmuxSocket}
	var defaultServer tmuxctl.Server
	if server == (tmuxctl.Server{}) {
		defaultServer = tmuxctl.Server{Socket: defaultTmuxSocket(getenv)}
	}
	return options{
		server:        server,
		defaultServer: defaultServer,
		socket:        socket,
		claude:        *claude,
		models:        models,
		pushHosts:     pushHosts,
		sessions:      *sessions,
		sessionShell:  *sessionShell,
		holderScope:   *holderScope,
		judgeDelay:    *judgeDelay,
		judgeTimeout:  *judgeTimeout,
		storeBusy:     *storeBusy,
		metricsListen: *metricsListen,
		relayListen:   *relayListen,
		fleetSecret:   *fleetSecret,
		gateway:       *gateway,
		flowTicks:     *flowTicks,
		dueNow:        unixClock(*dueAt),
		relayNow:      unixClock(*relayAt),
		host:          *hostName,
	}, nil
}

// defaultTmuxSocket returns the socket path tmux gives its default server. The directory is the symlink-resolved
// absolute TMUX_TMPDIR when it is set and resolves, else the resolved /tmp, else /tmp; the socket is tmux-<uid>/default
// in that directory.
func defaultTmuxSocket(getenv func(string) string) string {
	dir := resolveDir(getenv("TMUX_TMPDIR"))
	if dir == "" {
		dir = resolveDir("/tmp")
	}
	if dir == "" {
		dir = "/tmp"
	}
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), "default")
}

// resolveDir returns the absolute, symlink-resolved path of dir, or "" when dir is empty or does not resolve.
func resolveDir(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return ""
	}
	return resolved
}

// serveRelay returns the relay serve routes every host's pane notices through: its done and closure judges run opts'
// claude and models, under home.
func serveRelay(opts options, home string, logger *slog.Logger) *relay {
	return &relay{
		orrery:   opts.orrery,
		home:     home,
		logger:   logger,
		judge:    newDoneJudge(opts.claude, opts.models, opts.metrics),
		closures: newClosureJudge(opts.claude, opts.models, opts.metrics),
		reads:    newReadTimes(),
		webhook:  opts.webhook,
		views:    newDoneViews(),
		now:      opts.relayNow,
	}
}

// clientInbox is the client inbox's parts over the store, which serve builds once and shares: the device registry and
// the item queue, the handler parts of the Devices and Inbox services that sessions.sock serves, and the alert inbox
// over them. The zero clientInbox is the client inbox without a store.
type clientInbox struct {
	devices  *clientinbox.DeviceRegistry
	queue    *clientinbox.DeviceQueue
	handlers *clientinbox.Handlers
	inbox    *alertinbox.Inbox
}

// newClientInbox builds the device registry, the item queue and the handler parts of the client inbox over st. The
// registry and the queue read the time from clock, and the queue renders each item with renderers, which the caller
// fills before a Take reads one. The registry takes the queue's streams, so a Take holds its device's stream open.
// Send and the conversation acks are set by startClientSender, and List and AckAlerts by the alert inbox.
func newClientInbox(st *store.Store, clock clientinbox.Clock, renderers clientinbox.Renderers) clientInbox {
	registry := clientinbox.NewRegistry(st, clock)
	queue := clientinbox.NewQueue(st, registry, registry, clock, renderers)
	handlers := clientinbox.NewHandlers()
	handlers.SetRegister(registry.Register)
	handlers.SetTake(queue.Take)
	handlers.SetAckThrough(queue.AckThrough)
	handlers.SetReport(registry.Report)
	return clientInbox{devices: registry, queue: queue, handlers: handlers}
}

// buildClientInbox builds the client inbox serve shares with the sessions, the client sender and the tidy, over st on
// the system clock. The alert inbox over its registry and queue raises the router's alerts on the devices, and renders
// their alert and cleared items; its List and AckAlerts parts are the handlers'. The alert inbox is not started. With no
// store, it returns the zero clientInbox.
func buildClientInbox(
	st *store.Store,
	host string,
	pushes *push.Publisher,
	logger *slog.Logger,
) clientInbox {
	if st == nil {
		return clientInbox{}
	}
	renderers := make(clientinbox.Renderers)
	clients := newClientInbox(st, clientinbox.SystemClock{}, renderers)
	inbox := alertinbox.New(alertinbox.Config{
		Host: host, Registry: clients.devices, Queue: clients.queue, Users: st, Store: st, Relay: pushes,
		Now: time.Now, After: func(d time.Duration, f func()) func() bool {
			return time.AfterFunc(d, f).Stop
		},
		Logger: logger,
	})
	render := func(ctx context.Context, item clientinbox.Item) (*orreryv1.InboxTakeResponse, error) {
		return inbox.Item(ctx, item.Kind, item.Item)
	}
	renderers[clientinbox.ItemAlert] = render
	renderers[clientinbox.ItemCleared] = render
	clients.handlers.SetList(inbox.List)
	clients.handlers.SetAckAlerts(inbox.AckAlerts)
	clients.inbox = inbox
	return clients
}

// serve opens the store before it builds the router, since a router with a store raises its notices as alerts in the
// inbox. So while a busy store is retried the router does not exist yet, and POST /alerts answers 503 rather than
// routing.
// It binds sessions.sock and no hook or notices socket: the controller's machine reaches orreryd through its node, and
// the desks reach the desk hub through the node's notices socket, through Fleet.WatchDesk. Once the store is open, the
// tidy runs the store's retention prune and forgets the client inbox's devices gone past retention, on its own timer,
// once the start has succeeded, and it stops before the store closes. A failed sessions start stops serving and returns
// its error. Once the store is open, serve returns only after the store is closed. serve sends systemd READY=1 once the
// sessions have started, or once the
// store has opened when there are no sessions. With --metrics-listen, the ready time is recorded just before READY=1.
// With a flight recorder, a start to READY over its threshold writes a start trace once READY=1 is sent. A start watch,
// armed on entry, writes the goroutine stacks once when READY has not been signaled by the threshold, and READY or
// serve's return ends it. Once the store
// is open, serve renames each row that names the machine's host name as the controller's one name, and names each row
// that reads no host as
// that name, before the sessions start; a rename, naming, notices or sessions start that fails stops serving and returns
// its error. Once the store is open, serve also sets the Keeper that records each hosts.toml host's reports in it, which
// the Fleet service answers from, and the controller's own name as one of its hosts. Every state file serve names is
// derived from the store's path, store.Path: the Fleet service's PaneSends reads that store, and the notice log lies
// beside it.
func serve(ctx context.Context, opts options, logger *slog.Logger, getenv func(string) string) error {
	endStartWatch := watchStart(ctx, logger, stacksDir(getenv), startWatchDelay(opts), opts.startStacksTimer)
	defer endStartWatch()
	host, err := controllerHost(opts, getenv)
	if err != nil {
		return err
	}
	opts.orrery = host
	pushes, err := openPushes(opts, getenv)
	if err != nil {
		return err
	}
	storePath, err := store.Path(getenv)
	if err != nil {
		return fmt.Errorf("state directory: %w", err)
	}
	noticeLog, err := route.OpenLog(filepath.Join(filepath.Dir(storePath), noticeLogName))
	if err != nil {
		return fmt.Errorf("notice log: %w", err)
	}
	// The log closes last, after the router and the notices that write to it have stopped.
	defer closeLog(ctx, noticeLog, logger)
	st := openStore(ctx, getenv, logger, opts.metrics, opts.storeBusy, opts.storeRetryAfter)
	// A failed sessions start cancels ctx, so everything that ctx ends stops as it does on a signal.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// The watch logs the shutdown's start and writes the goroutine stacks of one that runs long, until serve returns.
	defer watchShutdown(ctx, logger, stacksDir(getenv), shutdownStacksAfter)()
	// The desk hub holds the desk streams that Fleet.WatchDesk streams. The hub closes last, after the sessions and
	// notices that post to it have stopped.
	desk := deskstream.NewHub(host, logger)
	defer shutdownPhase(logger, "desk", desk.Close)
	// The viewing tracker holds the notices of the key the web view views, and is fed by each input report.
	viewing := newViewTracker(time.Now)
	clients := buildClientInbox(st, host, pushes, logger)
	inbox := clients.inbox
	hub := newServeHub(opts, host, desk, noticeLog, inbox, viewing, logger, getenv)
	router := hub.router
	// The Fleet service records each host's seen panes on the router and streams the desk's lines. Its Results that
	// settle a drive's Work go to the hub's owned relay, which the flow sets (see ownedRelay).
	opts.fleet, opts.owned, opts.hostFiles = &enginehost.Fleet{
		Router: router,
		Reports: fleetReports{
			reads: hub.reads, viewing: viewing,
		},
		Sends:  store.NewReader(storePath),
		Desk:   desk,
		Logger: logger,
	}, &hub.owned, &hub.hostFiles
	opts.clientSettled = &hub.clientSettled
	opts.clientParts = clients
	// A row stored under the machine's host name reads the controller's one name, and a row from before the host column
	// has no host until this names it, so every row reads the host it runs on before the manager reconciles it.
	startErr := errors.Join(
		nameControllerRows(ctx, st, opts.host, host), nameUnhosted(ctx, st, host), nameUnhostedDesigns(ctx, st, host))
	// The start's context marks what the start runs, from the Keeper's attach through the sessions' start, so a host call
	// the start makes is refused rather than awaited (see startctx). The mark ends with Ready, before READY=1 is sent.
	ctx, start := startctx.Begin(ctx)
	// The Keeper is attached before the store restores each stored notice: a remote pane's notice rebuilds from the
	// Keeper's snapshot of its pane, so the Keeper must be in place first. The Fleet service is served only once the
	// sessions start, below, so the Keeper set here is in place before any report reads it. Without a store there is no
	// Keeper, and reports are refused as unavailable.
	if st != nil {
		startErr = errors.Join(startErr, attachHostKeeper(ctx, opts, st, hub, logger, getenv))
	}
	attachStore(ctx, st, router)
	hub.attachVerdicts(st)
	// The inbox starts once the store is attached, and before the sessions start.
	if inbox != nil {
		startErr = errors.Join(startErr, inbox.Start(ctx))
	}
	var sessions *sessionHost
	if startErr == nil && opts.sessions {
		sessions, startErr = startSessions(ctx, opts, host, st, router, logger, getenv)
	}
	// The tidy starts only once the start has succeeded. Its prune deletes the engine sessions that the liveness set does
	// not name, and that set is empty until startSessions has reconciled, so an earlier prune would delete live sessions.
	// The devices it forgets are the client inbox's, which is none without a store.
	tidied := startTidy(ctx, st, clients.devices, opts.tidyTicks, logger, startErr == nil)
	// Ready ends the start's mark for every context that carries it, a failed start's included, so its shutdown runs as it
	// does without a start.
	publishCallerWakeReady(&hub.callerWake, sessions, start)
	if startErr != nil {
		stop()
	} else {
		notifyReady(ctx, logger, opts, endStartWatch)
	}
	<-ctx.Done()
	shutdownPhase(logger, "metrics listener", opts.stopMetricsListener)
	sessionErr := shutdownServe(ctx, logger, st, hub, sessions, router, inbox, tidied)
	return errors.Join(startErr, sessionErr)
}

// newServeHub returns the controller's relay hub, built from the inputs its router reads: the host it runs on, the desk
// it posts to, its notice log and, with a store, its inbox, which raises the notices as alerts. viewing tracks the
// notices of the key the web view views, and the relay reads the home directory from getenv.
func newServeHub(
	opts options,
	host string,
	desk *deskstream.Hub,
	noticeLog *route.Log,
	inbox *alertinbox.Inbox,
	viewing *viewTracker,
	logger *slog.Logger,
	getenv func(string) string,
) *relay {
	inputs := serveRouteInputs{
		Host:         host,
		Now:          time.Now,
		JudgeDelay:   routeJudgeDelay(opts.judgeDelay),
		JudgeTimeout: opts.judgeTimeout,
		Desk:         desk,
		Log:          noticeLog,
		Logger:       logger,
	}
	if inbox != nil {
		inputs.Inbox = inbox
	}
	return newRelay(routeConfig(inputs, viewing), serveRelay(opts, getenv("HOME"), logger))
}

// openPushes opens the push store at its default path, for opts' push hosts, and the publisher that sends through it.
func openPushes(opts options, getenv func(string) string) (*push.Publisher, error) {
	pushPath, err := push.DefaultStorePath(getenv)
	if err != nil {
		return nil, fmt.Errorf("push store: %w", err)
	}
	subscriptions, err := push.NewStore(pushPath, opts.pushHosts)
	if err != nil {
		return nil, fmt.Errorf("push store: %w", err)
	}
	pushes, err := push.NewPublisher(subscriptions, &http.Client{Timeout: notifyTimeout}, opts.metrics)
	if err != nil {
		return nil, fmt.Errorf("push publisher: %w", err)
	}
	return pushes, nil
}

// tidyInterval is how often the tidy runs the store's retention prune, once the store is open.
const tidyInterval = 10 * time.Second

// startTidy runs the store's retention prune on each tick of ticks, then the registry's Tidy when clients is not nil,
// until ctx ends. Nil ticks is a ticker every tidyInterval. A failed prune or tidy is logged, and the tidy goes on. The
// tidy runs only when started is true, which serve sets once the start has succeeded; otherwise, and with no store,
// nothing is pruned or forgotten. Once the tidy has returned, clients is closed. The returned channel closes once the
// tidy has returned, which is at once when it does not run.
func startTidy(
	ctx context.Context, st *store.Store, clients *clientinbox.DeviceRegistry,
	ticks <-chan time.Time, logger *slog.Logger, started bool,
) <-chan struct{} {
	done := make(chan struct{})
	if st == nil || !started {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		if clients != nil {
			defer clients.Close()
		}
		if ticks == nil {
			ticker := time.NewTicker(tidyInterval)
			defer ticker.Stop()
			ticks = ticker.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
			}
			pruneAndForget(ctx, st, clients, logger)
		}
	}()
	return done
}

// pruneAndForget runs the store's retention prune, and then the registry's Tidy when clients is not nil. A failure of
// either is logged, unless ctx has ended, and the other still runs.
func pruneAndForget(ctx context.Context, st *store.Store, clients *clientinbox.DeviceRegistry, logger *slog.Logger) {
	if err := st.Prune(ctx, time.Now()); err != nil && ctx.Err() == nil {
		logger.ErrorContext(ctx, "prune store", "error", err)
	}
	if clients == nil {
		return
	}
	if err := clients.Tidy(ctx); err != nil && ctx.Err() == nil {
		logger.ErrorContext(ctx, "tidy client inbox", "error", err)
	}
}

// stacksDir returns the flight traces directory beside the store, which a slow shutdown writes its goroutine stacks
// to. A store path that does not resolve gives "", and the write then fails and is logged.
func stacksDir(getenv func(string) string) string {
	storePath, err := store.Path(getenv)
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(storePath), flightDirName)
}

// flightNow is the time on the clock the flight recorder times phases on: opts.clock, or time.Now when it is nil.
func (opts options) flightNow() time.Time {
	if opts.clock == nil {
		return time.Now()
	}
	return opts.clock()
}

// notifyReady ends the start watch with endStartWatch first, so no stacks are written once READY is sent. Then it
// records the ready time on metrics, and sends systemd READY=1 to opts.notifySocket. An empty socket means systemd did
// not start orreryd, so nothing is sent. A failed send is logged and serving goes on. A nil metrics records nothing.
// The start to READY time is then observed by the flight recorder, which writes a start trace when it is over the
// threshold.
func notifyReady(ctx context.Context, logger *slog.Logger, opts options, endStartWatch func()) {
	endStartWatch()
	took := opts.flightNow().Sub(opts.started)
	opts.metrics.Ready(ctx, time.Now())
	if opts.notifySocket != "" {
		if err := sdnotify.Ready(opts.notifySocket); err != nil {
			logger.ErrorContext(ctx, "notify systemd, serving anyway", "error", err)
		}
	}
	observeFlight(ctx, logger, opts.flight, "start", took)
}

// metricsListeningMessage is the message of the log line that names the address the metrics listener bound.
const metricsListeningMessage = "metrics listening"

// startMetrics serves /metrics and POST /alerts for a --metrics-listen orreryd until ctx ends or serve stops it. It
// binds the address and logs the address it bound, so a port 0 address can be found, records start as the start time,
// and sets opts.metrics and opts.metricsHandlers, which the push publisher, the writer, the manager and the session
// services take, and opts.webhook, which serve's relay attaches to the notice router. Without the flag it sets nothing.
func startMetrics(ctx context.Context, opts *options, start time.Time, logger *slog.Logger) error {
	if opts.metricsListen == "" {
		return nil
	}
	ln, err := server.Listen(ctx, opts.metricsListen)
	if err != nil {
		return fmt.Errorf("metrics listener: %w", err)
	}
	logger.InfoContext(ctx, metricsListeningMessage, "addr", ln.Addr().String())
	provider, err := telemetry.New()
	if err != nil {
		return errors.Join(fmt.Errorf("metrics provider: %w", err), ln.Close())
	}
	daemon, err := telemetry.NewDaemon(ctx, provider, start, telemetry.WithInbox(opts.inboxStore, time.Now))
	if err != nil {
		return errors.Join(fmt.Errorf("metrics daemon: %w", err), ln.Close())
	}
	webhook := alerts.New()
	opts.metrics = daemon
	opts.metricsHandlers = provider.HandlerOptions()
	opts.webhook = webhook
	listenCtx, stopListen := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if serveErr := provider.ServeWithAlerts(listenCtx, ln, webhook); serveErr != nil {
			logger.ErrorContext(ctx, "serve metrics", "error", serveErr)
		}
	}()
	opts.metricsStop = func() {
		stopListen()
		<-done
	}
	return nil
}

// stopMetricsListener stops the metrics listener startMetrics started and waits for it to end, so no alert is accepted
// once serve closes the router. It runs here rather than on the run context, which a failed sessions start leaves
// running. Without --metrics-listen it does nothing.
func (opts options) stopMetricsListener() {
	if opts.metricsStop != nil {
		opts.metricsStop()
	}
}

// shutdownServe runs once serve's context has ended. It waits for the pane closure checks and for the tidy, which must end
// before the store closes, stops the sessions, then waits for the router, since the sessions can post to it, closes the
// inbox, which is nil without a store, clears the store hooks, and closes the store. It returns the sessions' stop error.
func shutdownServe(
	ctx context.Context,
	logger *slog.Logger,
	st *store.Store,
	hub *relay,
	sessions *sessionHost,
	router *route.Router,
	inbox *alertinbox.Inbox,
	tidied <-chan struct{},
) error {
	shutdownPhase(logger, "pane closures", hub.wait)
	shutdownPhase(logger, "tidy", func() { <-tidied })
	var sessionErr error
	if sessions != nil {
		sessionErr = sessions.stop()
	}
	// Stopping the sessions can notify an interrupted turn, so the router is waited on after it. The inbox closes before
	// the store, so a row write the store refused gets its last try while the store is open.
	shutdownPhase(logger, "router", func() { shutdownRouter(router) })
	if inbox != nil {
		shutdownPhase(logger, "inbox", inbox.Close)
	}
	clearStoreHooks(st, sessions)
	shutdownPhase(logger, "store", func() { closeStore(ctx, st, logger) })
	return sessionErr
}

// sessionHost is the engine session service of a --sessions orreryd. The manager runs the sessions, the writer stores
// their events, and the listener answers the Engine, Steps, Pools, Evidence, Contracts, Designs and Accounts services
// on sessions.sock. Without a store the manager, writer and broker are nil and every RPC is refused. The broker is closed
// before the listener stops, so a grant that a blocked Acquire holds stays stored for the next orreryd. pools is the
// broker when its restore succeeded, and nil otherwise, so no Pools are served. evidence is the evidence runner over
// the store, the steps and the pools, and nil without a store. checks is the node checks runner over the store and the
// pools, and nil without a store.
type sessionHost struct {
	proofRuns   *enginehost.ProofCoordinator
	proofStages *productionStages
	proofReady  chan struct{}
	// reviewed is the late-bound reviewed source the daemon's fleet is built over (see daemonFleetPorts). installProofStages
	// installs proofRuns into it once the proof stages are complete, before proofReady closes.
	reviewed *reviewedSource
	// intervals is the clock the grants broker reads its intervals from (see startBroker), nil for the wall clock.
	intervals clock.Clock
	// environ is the base environment the grants broker's member commands start from (see startBroker), nil for the
	// process's own (see baseEnviron).
	environ []string
	// grantAfter is the timer the grants broker arms, in place of time.AfterFunc when set (see options.grantAfter).
	grantAfter func(d time.Duration, f func()) func() bool
	manager    *enginehost.Manager
	steps      *enginehost.Steps
	epics      enginehost.EpicCommands
	steering   enginehost.SteeringSessions
	contracts  *enginehost.Contracts
	designs    *enginehost.Designs
	stage      enginev1connect.StageHandler
	accounts   *enginehost.Accounts
	failures   enginehost.FailureStore
	runs       enginehost.RunStore
	machines   *enginehost.MachineReads
	signals    enginehost.SignalAccess
	writer     *enginehost.Writer
	broker     *grants.Broker
	pools      enginehost.PoolCommands
	grantHosts map[string]grants.HostProcesses
	evidence   *enginehost.Evidence
	captures   *enginehost.Captures  // the capture runner over the store, the steps and the pools, nil without a store
	gatherers  *enginehost.Gatherers // the gatherer runner over the store and the steps, nil without a store
	// commandRuns runs the command runs of orrery command run over the store, the pools and the hosts, nil without a store
	// (see buildCommandRuns).
	commandRuns *enginehost.CommandRuns
	// warden is the short-lived model that reads a host's board when the grants broker wakes it, nil without a store (see
	// startWarden). wardenWake hands the broker's wakes to it.
	warden     *enginehost.Warden
	wardenWake wardenWakeRelay
	// fleetWarden is the warden of the fleet, which launches and retires the machines of the classes, nil without a store
	// (see startFleetWarden). fleetWake hands the broker's fleet wakes to it.
	fleetWarden *enginehost.FleetWarden
	fleetWake   fleetWakeRelay
	capacity    *enginehost.CapacityController
	legacyFleet bool // enabled only by startFleet after an unbound pre-cutover restore
	// fixedController is the fixed controller startFleet opens, and fixedPeers its peers, which serveFixed serves
	// once the controller's journal reads are installed. Both are nil until startFleet sets them.
	fixedController *enginehost.RuledController
	fixedPeers      []hostrelay.FixedPeer
	// fixedServices is the activated fleet's services, whose publications serveFixed follows (see fixedSource), and
	// fixedStop cancels their discovery pass at shutdown (see stopFleetDiscovery). Both stay zero without an activation.
	fixedServices ControllerServices
	fixedStop     context.CancelFunc
	// prepared is the relay of the hosts.toml agents that startSessions allocates before the fleet is activated. Its relay
	// is nil when no relay is configured. startRelay hands it its handler once (see allocateRelay).
	prepared preparedRelay
	// wardenSteps is the test seam of options.wardenSteps, which startWarden wraps its steps with. Production leaves it
	// nil.
	wardenSteps func(enginehost.EvidenceSteps) enginehost.EvidenceSteps
	// exceptionalTasks hands the exceptional runs the warden rules on that name a task to the build runner (see
	// exceptionalTasksRelay), which startFlow sets once it builds the runner.
	exceptionalTasks exceptionalTasksRelay
	// controllerHosts holds the hosts the controller resolves, which the warden's moves name (see startWarden).
	controllerHosts hostexec.Hosts
	// live is the LiveRuns the steps', node checks' and captures' gates register in while they run, and the warden reads
	// (see startBroker). Each run's machine is reported to the broker.
	live *enginehost.LiveRuns
	// lost judges the gates that end with an environment exit on a machine they were sent to, and queues the runs of a gone
	// machine again (see startBroker). The steps', node checks' and captures' gates are judged by it.
	lost *enginehost.MachineLoss

	// fleetHosts holds the fleethost.Host of each hosts.toml host by name, whose host state the grants broker samples (see
	// startBroker).
	fleetHosts map[string]*fleethost.Host

	// passHosts is the Hosts that startSessions gives the components the interpreter's pass reaches: the hosts of the
	// session, with each host call the pass makes reported (see guardPassHosts). It is nil without a store.
	passHosts hostexec.Hosts

	// captureWorktrees publishes the capture runner once it is built, for the gatherers' runner states (see gathererWorktree).
	captureWorktrees atomic.Pointer[enginehost.Captures]

	// clients and clientQueue are the client inbox's device registry and item queue, which the client sender reads too
	// (see startClientSender). They are the empty ones without a store (see newSessionHost), or the ones wireStore gives
	// the host. clientHandlers is the Devices and Inbox handler parts that sessions.sock serves, nil without a
	// store. startClientSender sets their Send and conversation-ack parts once a store is open.
	clients        clientinbox.Registry
	clientQueue    clientinbox.Queue
	clientHandlers *clientinbox.Handlers
	// clientSender is the client sender, nil without a store. shutdown closes it before the store closes.
	clientSender *clientsend.Sender
	// wardenAlerts is the alert inbox the wardens' standing notices are read and changed through (see wardenOwner). It
	// is nil without an alert inbox, as in a start that does not come through serve, and then no notice stands.
	wardenAlerts wardenAlerts
	// fleetEvidence is the late-bound captures and gatherers of an activated fleet's warden, which startEvidence binds once it
	// builds them (see lateEvidence). It is nil without an activated fleet.
	fleetEvidence *lateEvidence

	checks     *enginehost.NodeChecks
	stopWriter context.CancelFunc
	writerDone chan struct{}
	stopIdle   context.CancelFunc
	idleDone   chan struct{}
	stopFlow   context.CancelFunc
	flowDone   chan struct{}
	// attentionDone is closed when the attention loop returns, and is nil when no loop runs.
	attentionDone chan struct{}
	stopDue       context.CancelFunc
	dueDone       chan struct{}

	// designNoticesDone is closed when the design notice loop returns, and is nil when no loop runs.
	designNoticesDone chan struct{}

	// stopProbes cancels the limit prober's Run, which closes probesDone when it returns. Both are nil when no prober
	// runs (see startProbes).
	stopProbes context.CancelFunc
	probesDone chan struct{}
	// stopQuestions cancels the limit questions' Run, which closes questionsDone when it returns. Both are nil when no
	// watcher runs (see startLimitQuestions).
	stopQuestions context.CancelFunc
	questionsDone chan struct{}
	// cron fires the cron jobs of the sessions. stopCron cancels its Run, which closes cronDone when it returns.
	cron          *enginehost.CronScheduler
	stopCron      context.CancelFunc
	cronDone      chan struct{}
	stopSummaries context.CancelFunc
	summariesDone chan struct{}
	stopTitles    context.CancelFunc
	titlesDone    chan struct{}
	stopHeadlines context.CancelFunc
	headlinesDone chan struct{}
	stopClosures  context.CancelFunc
	closuresDone  chan struct{}
	stopReports   context.CancelFunc
	reportsDone   chan struct{}
	stopServe     context.CancelFunc
	serveDone     chan error
	// stopRelay cancels the relay's Serve, and relayDone receives its error once it has returned. Both are nil when no
	// relay listens (see startRelay).
	stopRelay context.CancelFunc
	relayDone chan error
	// relayAddr is the address the relay listens on, as its listener bound it, or "" when no relay runs. A --relay-listen
	// of port 0 binds a free port, which this names.
	relayAddr string
	// draining is set once shutdown starts. From then on the relay and the session socket serve only the Fleet service,
	// which is what a host needs to finish the work the shutdown's phases send it, and answer every other call
	// unavailable (see drainingRelay and drainingSessions).
	draining atomic.Bool
	// callerEvents is the caller-event delivery. Its Wake asks for a round. stopCallerEvents cancels its Run, which closes
	// callerEventsDone when it returns.
	callerEvents     *enginehost.CallerEvents
	stopCallerEvents context.CancelFunc
	callerEventsDone chan struct{}
	// flowWake is the relay the steps' EpicWake hands epics to. startFlow sets it to the interpreter's Wake.
	flowWake flowWakeRelay
	// dueWake is the relay the steps' Stored and the epic writes wake the due pass through. startDue sets it to the due
	// pass's Wake.
	dueWake dueWakeRelay
	// changes is the change feed the Changes service serves, nil without a store. wireStore sets it.
	changes *enginehost.ChangeFeed
	// epicWrites is the test seam options.epicWrites, which subscribeFlowWake's hook calls. Production leaves it nil.
	epicWrites func(epics []string)
	// driveListener is the test seam options.driveListener, which startFlow gives the flow as Config.Drives. Production
	// leaves it nil.
	driveListener func(interpret.DriveEvent)
	// stopFlowWake stops the epics-changed listener subscribeFlowWake added. It is nil until subscribeFlowWake runs, and
	// clearStoreHooks calls it at shutdown.
	stopFlowWake func()
	// paneSends records the texts sent to panes, nil without a store. The PaneSends service on the session socket
	// serves it.
	paneSends enginehost.PaneSendRecorder
	// nativeUsage stays open until the last session pump has returned.
	nativeUsage *ledger.Ledger
	// logger logs each phase of the shutdown.
	logger *slog.Logger
}

// stateDirOf returns the absolute directory the store file lies in, which the store path getenv resolves names. The
// worktrees the node checks run in are git worktrees under it, so it must be absolute whatever XDG_STATE_HOME holds.
func stateDirOf(getenv func(string) string) (string, error) {
	storePath, err := store.Path(getenv)
	if err != nil {
		return "", fmt.Errorf("state directory: %w", err)
	}
	stateDir, err := filepath.Abs(filepath.Dir(storePath))
	if err != nil {
		return "", fmt.Errorf("state directory: %w", err)
	}
	return stateDir, nil
}

// newSessionHostFor returns the session host that startSessions starts, with the epic write, drive listener, grant
// settings and clock of opts.
func newSessionHostFor(opts options, logger *slog.Logger) *sessionHost {
	host := newSessionHost(logger)
	host.epicWrites, host.driveListener = opts.epicWrites, opts.driveListener
	host.grantAfter = opts.grantAfter
	host.intervals, host.environ = opts.intervals, opts.environ
	host.wardenSteps = opts.wardenSteps
	return host
}

// newSessionHost returns the sessionHost that startSessions fills, with the done channels of the loops and the writer
// already made, and logger logging each shutdown phase.
func newSessionHost(logger *slog.Logger) *sessionHost {
	return &sessionHost{
		logger:        logger,
		writerDone:    make(chan struct{}),
		idleDone:      make(chan struct{}),
		flowDone:      make(chan struct{}),
		dueDone:       make(chan struct{}),
		probesDone:    make(chan struct{}),
		questionsDone: make(chan struct{}),
		cronDone:      make(chan struct{}),
		summariesDone: make(chan struct{}),
		reportsDone:   make(chan struct{}),
		serveDone:     make(chan error, 1),

		// Without a store the client inbox has the empty registry and queue, and no handler parts (see wireStore).
		clients:     clientinbox.EmptyRegistry{},
		clientQueue: clientinbox.EmptyQueue{},
	}
}

// startSessions listens on sessions.sock beside the daemon socket and serves the Engine, Steps, Pools and Evidence
// services on it until stop. With an open store it also starts the writer, a manager that notifies through router, the
// grants broker for hostName, which restores the grants a previous run stored and then runs no loop until stop, and the
// step engine whose worktrees go under step-worktrees beside the store file. The steps re-adopt the open step rows a
// previous run left, the manager reconciles the session rows and the steps reconcile the rest before the service
// serves. The evidence runner is then built over the store, the steps and the pools, and takes up the open evidence
// runs, so no judge starts beside a step already re-adopted. The node checks are built over the store and the pools
// before the steps, which run agent gates' test runs on them, and take up the open checks before the flow starts. The
// flow then runs over the store until stop, with the planner and the build runner as its planner and builder, and its
// attention loop routes its epic notices through router when router is not nil, among them the notice of a stuck
// usage limit of a step with no epic; the due pass resumes each due row
// whose reset has passed, at its start, on each wake and at each row's moment, until stop (startDue); with opts.gateway
// set, the limit prober probes each idle account through that gateway, at start and as its timer fires, until stop
// (startProbes); the session titles write each headless session's missing title through haiku, at start and on each
// first prompt the store stores, until stop; the session headlines refresh each headless session's headline once its
// turns have ended, through haiku, at start and on each turn end the store stores, until stop; the manager stops idle
// sessions, until stop; and the caller-event delivery tells each step's caller when the step ends, and each epic's
// steerer of its events, on its start, on each wake, and once more after a failed round, until stop
// (startCallerEvents); and the cron scheduler fires each cron job of a headless session when it is due, through the
// manager's DeliverCron, from one timer for the next due fire until stop (startCron); and the warden, built once the
// evidence runs, captures and gatherers have resumed, is woken by the grants broker's warden wakes until stop
// (startWarden). A readopt, reconcile, restore or resume failure is logged and serving goes on; a failed restore serves no Pools, which refuse as unavailable, and the
// gates fail for want of pools. With st open, each call of the Epics service on it that names an epic records its
// session in st. The Changes service on it relays the sessions each store write appends events to, from the change feed
// st publishes to. With st open, the Devices and Inbox services on it serve the client inbox over st (see
// newClientInbox), and the client sender starts once the manager has reconciled, before the session socket serves
// (startClientSender). With opts.relayListen set and a hosts file that lists a host, the relay of those agents serves
// the same calls on that address, except the Hosts service, until stop (startRelay); a relay that fails to open fails
// startup.
func startSessions(
	ctx context.Context,
	opts options,
	hostName string,
	st *store.Store,
	router enginehost.Router,
	logger *slog.Logger,
	getenv func(string) string,
) (_ *sessionHost, err error) {
	host := newSessionHostFor(opts, logger)
	// A start that fails after the relay is allocated frees its address (see abortRelayOnFailure).
	defer host.abortRelayOnFailure(&err)
	// hostName is the controller's own name, as serve names it, so the session manager, the pane wakes and the pane
	// questions name the controller by it, the key its host has under hostName.
	opts.orrery = hostName
	var (
		commands     enginehost.Commands
		stepCommands enginehost.StepCommands
		evidence     enginehost.EvidenceCommands
		crons        enginehost.CronCommands
	)
	// The controller's host is the one this machine runs as hostName, and every epic and contract the controller serves
	// resolves its host through hosts. Each hosts.toml host's name resolves to its Exec, which its remote host serves, so
	// work whose host is that name runs on that machine.
	hosts, remotes := routedHosts(ctx, opts, hostName, getenv, logger)
	host.controllerHosts = hosts
	placement, err := hostPlacement(hostName, getenv, remotes)
	if err != nil {
		return nil, err
	}
	// The relay of the hosts.toml agents is allocated before the fleet is activated, so the fleet's services register on it
	// before it binds (see startRelay). Its startup guards run here, before anything is activated. Nil when no relay is
	// configured, and then the start is the ordinary one. A start that fails after this frees the relay's address.
	host.prepared, err = allocateRelay(ctx, opts, st, getenv, logger)
	if err != nil {
		return nil, err
	}
	if st != nil {
		stateDir, childEnviron, err := adoptSessionState(ctx, st, hostName, baseEnviron(opts.environ), getenv, logger)
		if err != nil {
			return nil, err
		}
		host.newWriters(ctx, opts, st, getenv)
		host.newCron(opts, st, logger)
		host.newWakes(st, opts, remotes, stateDir, logger)
		haiku := newSessionHaiku(opts)
		host.manager = enginehost.NewManager(enginehost.Config{
			Shell:       opts.sessionShell,
			Claude:      opts.claude,
			Environ:     childEnviron,
			HolderScope: opts.holderScope,
			HostName:    opts.orrery,
			StateDir:    stateDir,
			Writer:      host.writer,
			NativeUsage: host.nativeUsage,
			Notifier:    enginehost.NewNotifier(enginehost.NotifierConfig{Route: router}),
			Store:       st,
			Logger:      logger,
			Metrics:     opts.metrics,
			CronWake:    host.cron.Wake, PutOffs: st, Panes: controllerPaneQuestions(opts, router, remotes),
			EventWake: host.callerEvents.Wake, Hosts: holderHosts(remotes),
			LossJudge: enginehost.NewLossJudge(haiku), HostLoad: hostLoadOf(remotes),
		})
		// The proof receiver is ready before any steps are built, so the steps the fleet starts see it (see proofstages.go).
		host.proofReady = make(chan struct{})
		// A configured relay activates the fleet in place of the legacy broker, which builds its own checks and steps. A
		// failed activation fails the start, and nothing falls back to the legacy broker (see startFleetService).
		if err := host.startFleetService(
			ctx, opts, hostName, st, stateDir, childEnviron, getenv, hosts, remotes, placement, haiku, router, logger,
		); err != nil {
			return nil, err
		}
		stageService := host.wireStage(st, host.steps, host.manager, getenv, hosts, hostName, remotes)
		host.wireStore(st, opts.clientParts)
		commands, stepCommands = host.manager, host.steps
		// The park questions an earlier release opened are closed and their parks handed on before any pass begins, so
		// each park is answered as a fresh one is, and the start logs how many it closed.
		rehomeParkQuestionsAtStart(ctx, st, opts.rehomeNow, logger)
		host.epics, host.steering, host.contracts, host.accounts, host.failures, host.runs = st,
			epicSteering(host.manager, st, hosts, hostName), contractsOf(st, hosts, hostName, stageService),
			&enginehost.Accounts{Store: st, Now: time.Now}, st, st
		host.designs = &enginehost.Designs{Store: st, Now: time.Now, Placement: placement}
		crons = enginehost.NewCronAnswers(enginehost.CronAnswersConfig{
			Store: st, Now: opts.cronNow, Changed: host.cron.Changed})
		if err := host.startStoreLoops(
			ctx, opts, st, stateDir, childEnviron, hostName, remotes, haiku, router, getenv, logger,
		); err != nil {
			return nil, host.abortStart(err)
		}
		evidence = host.evidence
	}
	cfg := host.serveConfig(
		commands, stepCommands, evidence, crons, hostName, hosts, placement,
		serveOpts(opts, st, logger))
	cfg.Roots = rootListers(remotes)
	cfg.Delivery = st
	cfg.DeliveryLogger = logger
	return host.listenSessions(ctx, opts, st, cfg, getenv, logger)
}

// startStoreLoops starts the loops of a controller whose store is open, in the order a start runs them: the writer, the
// reconcile of the sessions, the caller events, the cron, the evidence, the warden, the proof stages, the flow, the take
// wakes, the session observers, the due fires, the idle watch and the limit watchers (see startSessions). It returns the
// error of a limit watcher that fails to start, for the caller to abort the start with.
func (h *sessionHost) startStoreLoops(
	ctx context.Context,
	opts options,
	st *store.Store,
	stateDir string,
	childEnviron []string,
	hostName string,
	remotes map[string]*fleethost.Host,
	haiku *enginehost.Haiku,
	router enginehost.Router,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	h.startWriter(ctx)
	h.reconcile(ctx, logger, opts.holdReconcile, opts.flight, opts.flightNow)
	h.startCallerEvents(ctx)
	h.startCron(ctx)
	h.startEvidence(
		ctx, st, stateDir, opts, childEnviron, h.passHosts, hostName, remotes, getenv, logger,
	)
	h.startWarden(ctx, st, h.steps, router, hostLoadOf(remotes), getenv, hostName, stateDir, logger)
	h.installProofStages(st, h.passHosts, getenv)
	h.proofRuns.Logger = logger
	close(h.proofReady)
	h.startFlow(
		ctx, st, router, opts.attentionTicks, opts.flowTicks, getenv,
		planner.NewResolver(baseEnviron(opts.environ), h.passHosts),
		opts.plannerWrap, stateDir, h.passHosts, hostName, rootListers(remotes), logger, opts.owned,
	)
	h.wakeOnTake(ctx, opts, st, h.steps, logger)
	h.startSessionObservers(ctx, st, haiku, opts, logger)
	h.startDue(ctx, st, opts.dueNow, getenv, logger)
	h.startIdle(ctx)
	// Every loop above is started, so a failed watcher start shuts down what shutdown stops.
	return h.startLimitWatchers(ctx, st, opts, router, hostName, getenv, logger)
}

// rehomeParkQuestionsAtStart closes the park questions of the parks an earlier release opened over st, and hands the
// parks on, as the start does before any pass begins. It stamps the writes at rehomeNow's time, or now when rehomeNow is
// nil, and logs how many questions it closed. A failed write is logged and the start goes on: the parks keep their
// questions, and the next start runs the pass again.
func rehomeParkQuestionsAtStart(
	ctx context.Context,
	st *store.Store,
	rehomeNow func() time.Time,
	logger *slog.Logger,
) {
	at := time.Now()
	if rehomeNow != nil {
		at = rehomeNow()
	}
	closed, err := st.RehomeParkQuestions(ctx, at)
	if err != nil {
		logger.ErrorContext(ctx, "rehome park questions, starting anyway", "error", err)
		return
	}
	logger.InfoContext(ctx, "park questions rehomed", "closed", closed)
}

// hostLoadOf returns the HostLoad of the manager: each host reads its load from its newest health, through its
// fleethost.Host's Load, the controller's host included, since its node runs on the controller's machine. A host that
// remotes does not name is an error.
func hostLoadOf(remotes map[string]*fleethost.Host) func(context.Context, string) (node.Load, error) {
	return func(ctx context.Context, host string) (node.Load, error) {
		remote, ok := remotes[host]
		if !ok {
			return node.Load{}, fmt.Errorf("load of host %q: no such host", host)
		}
		return remote.Load(ctx)
	}
}

// rootListers returns each remote host of a hosts.toml host by the host's name, as the roots its stored heartbeat lists. A
// create placed on that host lists the roots there, to ready its checkout under one.
func rootListers(remotes map[string]*fleethost.Host) map[string]hostrepo.RootLister {
	listers := make(map[string]hostrepo.RootLister, len(remotes))
	for name, host := range remotes {
		listers[name] = host
	}
	return listers
}

// listenSessions opens the session socket and serves cfg on it, as startSessionSocket does. A socket that does not open
// shuts the host down and fails the start.
func (h *sessionHost) listenSessions(
	ctx context.Context,
	opts options,
	st *store.Store,
	cfg enginehost.ServeConfig,
	getenv func(string) string,
	logger *slog.Logger,
) (*sessionHost, error) {
	// The client sender starts once the manager has reconciled and the Keeper has cancelled its orphans, before the
	// session socket serves, so no Send is answered before the stored messages are resumed.
	if st != nil {
		if err := h.startClientSender(ctx, opts, st, cfg, logger); err != nil {
			return nil, h.abortStart(err)
		}
	}
	ln, err := enginehost.Listen(protocol.SessionSocketPath(opts.socket))
	if err != nil {
		h.shutdown()
		return nil, fmt.Errorf("session socket: %w", err)
	}
	if err := h.startSessionSocket(ctx, opts, st, ln, cfg, getenv, logger); err != nil {
		return nil, err
	}
	return h, nil
}

// startSessionSocket serves cfg on ln in the background until stop, and opens the relay beside it when startRelay opens
// one. A relay that fails to open shuts the host down, closes ln, and returns the error.
func (h *sessionHost) startSessionSocket(
	ctx context.Context,
	opts options,
	st *store.Store,
	ln net.Listener,
	cfg enginehost.ServeConfig,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	// The relay and the session socket serve the same cfg, so the Fleet service is served on both.
	cfg.Fleet = opts.fleet
	if err := h.startRelay(ctx, cfg, logger); err != nil {
		h.shutdown()
		return errors.Join(err, ln.Close())
	}
	installFleetProof(&cfg, st, getenv)
	// Once shutdown drains, the session socket serves the Fleet service alone (see drainingSessions), so the desks' streams
	// stay open through the sessions' shutdown and the notices it posts reach them.
	cfg.Options = append(slices.Clone(cfg.Options), connect.WithInterceptors(drainingSessions{draining: &h.draining}))
	var serveCtx context.Context
	serveCtx, h.stopServe = context.WithCancel(ctx)
	go func() {
		h.serveDone <- enginehost.ServeWith(serveCtx, ln, cfg)
	}()
	return nil
}

// relayUnusedMessage is the message of the log line that says --relay-listen opens nothing.
const relayUnusedMessage = "--relay-listen is unused"

// preparedRelay is the relay of the hosts.toml agents that startSessions allocates before the fleet is activated: the
// hostrelay.PreparedRelay that is bound but serves nothing until startRelay hands it its handler, and the hosts file it
// was allocated for. Its relay is nil when no relay is configured.
type preparedRelay struct {
	relay *hostrelay.PreparedRelay
	file  hosts.File
}

// allocateRelay prepares the relay of the hosts.toml agents that opts configures, binding its address without serving it,
// so that the fleet's services can register on it before it serves (see startActivatedFleet and startRelay). It returns
// nil with no --relay-listen, and with a hosts file that lists no host, which logs that the flag is unused. It fails
// before anything is activated when the hosts file does not load, when --fleet-secret is unset, when the file it names
// does not read, or when the relay does not bind: the startup guards of the relay. st, when it is not nil, is the store
// that names each session's host.
func allocateRelay(
	ctx context.Context,
	opts options,
	st *store.Store,
	getenv func(string) string,
	logger *slog.Logger,
) (preparedRelay, error) {
	if opts.relayListen == "" {
		return preparedRelay{}, nil
	}
	file, err := loadHostsFile(getenv)
	if err != nil {
		return preparedRelay{}, fmt.Errorf("relay hosts: %w", err)
	}
	if len(file.Hosts) == 0 {
		logger.WarnContext(ctx, relayUnusedMessage, "addr", opts.relayListen, "reason", "hosts.toml lists no host")
		return preparedRelay{}, nil
	}
	if opts.fleetSecret == "" {
		return preparedRelay{}, errors.New(
			"relay listener: --relay-listen needs --fleet-secret, the file that holds the fleet secret",
		)
	}
	secret, err := node.ReadSecret(opts.fleetSecret)
	if err != nil {
		return preparedRelay{}, fmt.Errorf("relay listener: --fleet-secret: %w", err)
	}
	whoIs := opts.relayWhoIs
	if whoIs == nil {
		whoIs = node.Tailnet()
	}
	config := hostrelay.Config{
		Address: opts.relayListen,
		Hosts:   file.Hosts,
		WhoIs:   whoIs,
		Secret:  secret,
		Logger:  logger,
	}
	// A nil store must stay a nil interface, since a nil *store.Store would name every session's host as none.
	if st != nil {
		config.Sessions = st
	}
	prepared, err := hostrelay.Prepare(ctx, config)
	if err != nil {
		return preparedRelay{}, fmt.Errorf("relay listener: %w", err)
	}
	return preparedRelay{relay: prepared, file: file}, nil
}

// startRelay hands the relay that startSessions prepared (see allocateRelay) its final handler, cfg's services with
// Hosts, and serves it in the background until the session service stops. With no prepared relay it does nothing. The
// handler is bound once, here, so a start that fails before this point leaves the relay unserved (see
// abortRelayOnFailure). A relay that has already been handed its handler is an error.
func (h *sessionHost) startRelay(
	ctx context.Context,
	cfg enginehost.ServeConfig,
	logger *slog.Logger,
) error {
	prepared := h.prepared
	if prepared.relay == nil {
		return nil
	}
	handler := drainingRelay(enginehost.NewRelayHandler(cfg), &h.draining)
	if err := prepared.relay.BindHandler(handler); err != nil {
		return fmt.Errorf("relay listener: %w", err)
	}
	relay := prepared.relay.Relay()
	// The relay outlives ctx, which a signal ends: stop ends it once the shutdown's phases are done, so the hosts can still
	// answer the host work those phases send them (see stop).
	relayCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.stopRelay = cancel
	h.relayAddr = relay.Addr().String()
	h.relayDone = make(chan error, 1)
	go func() { h.relayDone <- h.serveFixed(relayCtx, relay, prepared.file.Name, logger) }()
	return nil
}

// abortRelayOnFailure frees the address of the prepared relay when the start fails, which *err reports, before startRelay
// hands the relay its handler, so a failed start leaves no listener behind. Abort does nothing once the handler is bound,
// which leaves the relay to its shutdown, and nothing happens when no relay is prepared.
func (h *sessionHost) abortRelayOnFailure(err *error) {
	if *err == nil || h.prepared.relay == nil {
		return
	}
	if abortErr := h.prepared.relay.Abort(); abortErr != nil {
		*err = errors.Join(*err, fmt.Errorf("abort the prepared relay: %w", abortErr))
	}
}

// adoptSessionState returns sessionState's state directory and child environ, after st adopts hostName for the rows
// stored before hosts, so the sessions start with each epic and step naming its host. It returns the error either gives.
func adoptSessionState(
	ctx context.Context,
	st *store.Store,
	hostName string,
	base []string,
	getenv func(string) string,
	logger *slog.Logger,
) (string, []string, error) {
	stateDir, childEnviron, err := sessionState(ctx, getenv, base, logger)
	if err != nil {
		return "", nil, err
	}
	if err = st.AdoptHost(ctx, hostName); err != nil {
		return "", nil, fmt.Errorf("adopt host: %w", err)
	}
	return stateDir, childEnviron, nil
}

// serveConfig returns what the session socket serves: the services the host holds, and the given commands, evidence and
// crons, with handlerOpts on each handler, and hostName as the controller's host, which each epic is stamped with and
// whose panes the socket's calls come from.
func (h *sessionHost) serveConfig(
	commands enginehost.Commands,
	steps enginehost.StepCommands,
	evidence enginehost.EvidenceCommands,
	crons enginehost.CronCommands,
	hostName string,
	hosts hostexec.Hosts,
	placement enginehost.HostPlacer,
	handlerOpts []connect.HandlerOption,
) enginehost.ServeConfig {
	cfg := enginehost.ServeConfig{
		Commands:    commands,
		Steps:       steps,
		Epics:       h.epics,
		Steering:    h.steering,
		Evidence:    evidence,
		Crons:       crons,
		Changes:     h.changes,
		Contracts:   h.contracts,
		Designs:     h.designs,
		Stage:       h.stage,
		Accounts:    h.accounts,
		Failures:    h.failures,
		Runs:        h.runs,
		Signals:     h.signals,
		PaneSends:   h.paneSends,
		ClientInbox: h.clientHandlers,
		Host:        hostName,
		CallerHost:  hostName,
		Hosts:       hosts,
		Placement:   placement,
		Options:     handlerOpts,
	}
	h.setShellPools(&cfg)
	if h.proofStages != nil {
		cfg.ProofStages = h.proofStages
	}
	if h.machines != nil {
		cfg.Machines = h.machines
	}
	// A nil *Captures in the interface would not refuse CaptureEvidence as unavailable, so it stays unset without a store.
	if h.captures != nil {
		cfg.Captures = h.captures
	}
	// A nil *Evidence in the interface would not refuse AttachEvidence, ListCaptures or LeaveEvidence as unavailable, so
	// they stay unset without a store.
	if h.evidence != nil {
		cfg.Attacher = h.evidence
		cfg.Lister = h.evidence
		cfg.Leaver = h.evidence
	}
	// A nil *CommandRuns in the interface would not refuse RunCommand as unavailable, so it stays unset without a store.
	if h.commandRuns != nil {
		cfg.CommandRuns = h.commandRuns
	}
	return cfg
}

// epicSteering returns the steering sessions of the epics st serves, which manager starts. hostName is the name the
// controller's epics are stamped with, and hosts resolves the hosts that run an epic's git.
func epicSteering(
	manager *enginehost.Manager, st *store.Store, hosts hostexec.Hosts, hostName string,
) *enginehost.EpicSteering {
	return enginehost.NewEpicSteering(enginehost.EpicSteeringConfig{
		Manager: manager, Sessions: st, Render: planner.SteeringLines, Hosts: hosts, Host: hostName,
	})
}

// contractsOf returns the contracts st serves, stamped with the process clock. Their origin is fetched on the
// controller's host, which hosts resolves hostName to. The same stage lists and checks the open items at Begin.
func contractsOf(st *store.Store, hosts hostexec.Hosts, hostName string, service *stage.Service) *enginehost.Contracts {
	return &enginehost.Contracts{
		Store: st, Now: time.Now, Hosts: hosts, Host: hostName,
		AcceptCheck: service.AcceptCheck, AcceptOpenItems: service.AcceptOpenItems,
	}
}

// serveOpts returns the handler options the session socket serves with: opts.metricsHandlers, and with st open, the
// interceptor that records the session of each epic call that names an epic.
func serveOpts(opts options, st *store.Store, logger *slog.Logger) []connect.HandlerOption {
	if st == nil {
		return opts.metricsHandlers
	}
	interceptor := enginehost.EpicCallInterceptor(st, time.Now, nil, logger)
	return append(slices.Clip(opts.metricsHandlers), connect.WithInterceptors(interceptor))
}

// readoptCheck is the ReadoptCheck of the steps. A re-adopted row gets the planner's return check when it is the step of a
// running planner turn, and when that check is nil, the interpreter's check when it is a release integrator step, whose
// Done gates it resolves as the interpreter does, or a gate triage step, and then the build's verifier or
// orchestrator check, which reads the epic's tasks on the host that hosts resolves the epic to. An error from any of
// them is returned.
func readoptCheck(
	st *store.Store,
	resolve planner.Resolver,
	hosts hostexec.Hosts,
) func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
	plan := planner.ReadoptCheck(st, resolve)
	integrate := interpret.ReadoptCheck(st, hosts)
	verify := build.ReadoptCheck(st, hosts, resolve.Writers)
	return func(ctx context.Context, row store.StepRow) (func(context.Context, json.RawMessage) []string, error) {
		check, err := plan(ctx, row)
		if err != nil || check != nil {
			return check, err
		}
		check, err = integrate(ctx, row)
		if err != nil || check != nil {
			return check, err
		}
		return verify(ctx, row)
	}
}

// readoptGate is the ReadoptGate of the steps. A re-adopted row gets the judge gate of an evidence run when it is a judge
// step, and when that gate is nil, the gate build.ReadoptGate rebuilds for a task's step: the review gate of a review
// step, or the reproduction judge's gate of a task's reproduction judge step. When that is nil too, it gets the gate
// interpret.ReadoptGate rebuilds for the judge of an integrate run's or an amendment's reproduction. An error from any
// of them is returned.
func readoptGate(st *store.Store) func(ctx context.Context, row store.StepRow) (*gates.Gate, error) {
	judge := enginehost.EvidenceReadoptGate(st)
	review := build.ReadoptGate(st)
	reproduction := interpret.ReadoptGate(st)
	return func(ctx context.Context, row store.StepRow) (*gates.Gate, error) {
		gate, err := judge(ctx, row)
		if err != nil || gate != nil {
			return gate, err
		}
		gate, err = review(ctx, row)
		if err != nil || gate != nil {
			return gate, err
		}
		return reproduction(ctx, row)
	}
}

// reconcile re-adopts the open step rows a previous run left, then reconciles the session rows and the step rows that no
// re-adoption holds. A failure is logged and serving goes on. hold, when not nil, is called first and returns when the
// reconcile may start. The flight recorder flight, when not nil, writes a reconcile trace when the whole call, hold
// included, takes longer than its threshold on the clock now.
func (h *sessionHost) reconcile(
	ctx context.Context,
	logger *slog.Logger,
	hold func(context.Context),
	flight *telemetry.Flight,
	now func() time.Time,
) {
	start := now()
	defer func() { observeFlight(ctx, logger, flight, "reconcile", now().Sub(start)) }()
	if hold != nil {
		hold(ctx)
	}
	if err := h.steps.Readopt(ctx, h.manager); err != nil {
		logger.ErrorContext(ctx, "readopt steps, serving anyway", "error", err)
	}
	if err := h.manager.Reconcile(ctx); err != nil {
		logger.ErrorContext(ctx, "reconcile sessions, serving anyway", "error", err)
	}
	if err := h.steps.Reconcile(ctx); err != nil {
		logger.ErrorContext(ctx, "reconcile steps, serving anyway", "error", err)
	}
}

// startBroker builds the grants broker for hostName over st, gives it the fleet hosts st holds (see
// grants.Broker.SetStoredInstances), sets its class lists to the launchers of the classes (see wireListing), and restores
// the grants a previous run stored. A restore that succeeds makes the broker the host's pools. A restore that fails is
// logged and leaves the pools nil, so no Pools are served; the broker is still closed at shutdown, since its restore may
// have started member commands. The broker
// closes as soon as ctx ends: the signal that ends ctx also starts Serve's shutdown, whose Close after shutdownWait
// cancels each held Acquire, and an Acquire canceled while the broker is open ends its grant. The broker's warden wakes
// go to h.wardenWake, which holds them until startWarden sets the warden they reach. The broker's normal run times are
// read from st (see normalRunTime), and h.live, which reports each registered run's machine to the broker, is built
// with it. The broker sizes each gate from st's process runs (see gateExpect), and st tells it of each run it records,
// so the gates waiting on that run's command are sized again (see grants.Broker.CommandRecorded).
//
// The restore asks no host, and so waits on none: it runs before the session socket and the relay serve (see
// listenSessions), and a host of h.grantHosts answers only through those. Each stored grant of such a host is kept, and
// its watch asks the host once it can answer (see grants.Broker.Restore).
// The result says whether both stored instances and grants were restored.
func (h *sessionHost) startBroker(ctx context.Context, hostName string, st *store.Store, logger *slog.Logger) bool {
	h.broker = grants.NewBroker(grants.Config{
		Now:       h.fleetNow,
		Host:      hostName,
		AfterFunc: h.grantAfter,
		Hosts:     h.grantHosts,
		Store:     st,
		Environ:   baseEnviron(h.environ),
		Logger:    logger,
		Clock:     h.intervals,
		Sample: func(ctx context.Context, host string) (grants.HostState, error) {
			remote, ok := h.fleetHosts[host]
			if !ok {
				return grants.HostState{}, fmt.Errorf("no agent for host %q", host)
			}
			return remote.HostState(ctx)
		},
		Expect:     gateExpect(st),
		StallPoint: gateStallPoint(st),
		Wake:       func(wake grants.WardenWake) { h.wardenWake.Wake(ctx, wake) },
		Normal:     normalRunTime(st),
	})
	broker := h.broker
	st.OnProcessRunRecorded(func(run store.ProcessRun) { broker.CommandRecorded(run.Repository, run.Argv) })
	stored, err := st.FleetHosts(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "read fleet hosts, serving without their instances", "error", err)
	} else {
		h.broker.SetStoredInstances(stored)
	}
	h.live = enginehost.NewLiveRuns(h.broker.ReportMachine)
	h.live.ReportStalls(h.broker.ReportStall)
	h.wireMachines(st, logger)
	h.wireListing(ctx, h.controllerHosts, st, logger)
	// The fleet wakes go to h.fleetWake, which holds them until startFleetWarden sets the warden they reach.
	h.broker.OnFleetWake(func(wake grants.FleetWake) { h.fleetWake.Wake(ctx, wake) })
	context.AfterFunc(ctx, h.broker.Close)
	if restoreErr := h.broker.Restore(ctx); restoreErr != nil {
		logger.ErrorContext(ctx, "restore grants, serving without pools", "error", restoreErr)
		return false
	}
	h.pools = h.broker
	return err == nil
}

// wireMachines sets the machine reads, the signals and the machine loss judge over h.broker and h.live. The legacy broker
// (see startBroker) and an activated fleet (see startActivatedFleet) both wire the machines here, so each reads its machines
// the same way. The loss judge reads h.controllerHosts and fleetHostHeard, which the start has set before either runs.
func (h *sessionHost) wireMachines(st *store.Store, logger *slog.Logger) {
	h.machines = &enginehost.MachineReads{
		Broker: h.broker,
		Store:  st,
		Live:   h.live,
		Now:    time.Now,
		Guidance: func(ctx context.Context, src enginehost.GuidanceSource) (*enginev1.SignalDetail, error) {
			return h.steps.SignalGuidance(ctx, src)
		},
	}
	h.signals = h.machines.SignalAccess(st)
	h.lost = &enginehost.MachineLoss{
		Lister: enginehost.LauncherLister{Hosts: h.controllerHosts}, Heard: h.fleetHostHeard, Store: st,
		Broker: h.broker, Logger: logger,
	}
}

// wireListing sets the broker's OnList to list the launched class it names: the class's machines are listed on its
// launcher through routing and reconciled with the fleet hosts of st (see enginehost.Reconciler). The broker calls it
// before a run goes to an idle instance of the class, and the list answers through the broker's SetInstances. A name the
// classes file does not give a launched class is answered with that as the list's failure, so the call is never left open.
// The lists run under ctx, which ends with the start's shutdown, and a list that fails is logged.
func (h *sessionHost) wireListing(ctx context.Context, routing hostexec.Hosts, st *store.Store, logger *slog.Logger) {
	reconciler := enginehost.Reconciler{
		Lister: enginehost.LauncherLister{Hosts: routing}, Store: st, Broker: h.broker, Now: time.Now,
	}
	h.broker.OnList(func(name string) {
		if h.capacity != nil && name == h.capacity.Authority.Class.Name {
			h.listCapacity(ctx, logger)
			return
		}
		class, ok := classNamed(h.broker.Status().Classes, name)
		if !ok {
			h.broker.SetInstances(name, nil, fmt.Sprintf("no launched class %s in the classes file", name))
			return
		}
		if err := reconciler.Reconcile(ctx, class); err != nil {
			logger.ErrorContext(ctx, "list machines of class", "class", name, "error", err)
		}
	})
}

// fleetHostHeard reports whether the node of the hosts.toml host named host is heard now: its fleet host reads reachable. A
// host with no fleet host is not heard. It is the Heard of the machine loss judge (see enginehost.MachineLoss), which judges
// a fixed class's host by it.
func (h *sessionHost) fleetHostHeard(host string) bool {
	remote, ok := h.fleetHosts[host]
	if !ok {
		return false
	}
	reachable, _ := remote.Reach()
	return reachable
}

// classNamed returns the class named name among classes, and false when none is.
func classNamed(classes []hosts.Class, name string) (hosts.Class, bool) {
	i := slices.IndexFunc(classes, func(class hosts.Class) bool { return class.Name == name })
	if i < 0 {
		return hosts.Class{}, false
	}
	return classes[i], true
}

// grantHosts returns the processes of each remote host, by the host's name, which the grants broker follows for the grants
// of that host.
func grantHosts(remotes map[string]*fleethost.Host) map[string]grants.HostProcesses {
	hosts := make(map[string]grants.HostProcesses, len(remotes))
	for name, host := range remotes {
		hosts[name] = host
	}
	return hosts
}

// normalRunTime returns the Normal the grants broker reads a run's normal run time with: the median run time of the
// past runs of the query's command on the query's machine, read from st (see store.NormalRunTime). The runs are of the
// kind their gate records them as (see enginehost.ProcessRunKind), in the query's project.
func normalRunTime(st *store.Store) func(context.Context, grants.NormalQuery) (time.Duration, int, error) {
	return func(ctx context.Context, q grants.NormalQuery) (time.Duration, int, error) {
		kind := enginehost.ProcessRunKind(q.Kind, q.Argv)
		return st.NormalRunTime(ctx, q.Project, kind, store.CommandKey(q.Argv, q.Workspace), q.Machine)
	}
}

// stopBroker closes the broker, which waits for its member commands to end. Each Acquire the broker is blocking returns
// without ending its grant, so the grant stays stored for the next orreryd. Without a broker it does nothing, and so
// does a second call.
func (h *sessionHost) stopBroker() {
	if h.broker == nil {
		return
	}
	h.broker.Close()
}

// stop stops the broker, sets draining, shuts the sessions down, then stops the session socket and the relay when one
// listens. Serve's shutdown closes the connections of the Acquire calls still blocked, and an Acquire whose context ends
// would end its grant, so the broker closes first. The relay's calls reach the same services as the session socket, and
// both drain before the sessions shut down: from then on they refuse every call but the Fleet service's, so no host
// starts new work, and a desk's stream stays open to receive the notices the shutdown posts. The Fleet calls stay served
// through the shutdown, since the steps, captures, gates and sessions that end in it do their last work on their hosts,
// removing a worktree or stopping a holder, and a host reaches orreryd only through the relay. It returns the errors the
// relay and the session service ended with, if any.
func (h *sessionHost) stop() error {
	h.phase("broker", h.stopBroker)
	h.draining.Store(true)
	h.shutdown()
	var serveErr error
	h.phase("session socket", func() {
		h.stopServe()
		serveErr = <-h.serveDone
	})
	var relayErr error
	if h.stopRelay != nil {
		h.phase("relay", func() {
			h.stopRelay()
			if err := <-h.relayDone; err != nil {
				relayErr = fmt.Errorf("relay: %w", err)
			}
		})
	}
	if serveErr != nil {
		serveErr = fmt.Errorf("session service: %w", serveErr)
	}
	return errors.Join(relayErr, serveErr)
}

// drainingRelay returns next, which serves the relay's calls, refusing each call but a host's own once draining is set.
// A host's own calls are the Fleet service, through which it takes its work and reports its results. Every other call, as
// a host's CLI or MCP call that would start new work, is answered 503, which a Connect client reads as unavailable.
func drainingRelay(next http.Handler, draining *atomic.Bool) http.Handler {
	fleet := "/" + fleetv1connect.FleetName + "/"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hosts := strings.HasPrefix(r.URL.Path, fleet)
		if draining.Load() && !hosts {
			http.Error(w, "orreryd is shutting down", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// drainingSessions is the interceptor the session socket serves with. Once draining is set it refuses every call but the
// Fleet service's, as drainingRelay refuses them on the relay, with the Unavailable code a Connect client reads as
// unavailable. The socket cannot be wrapped as drainingRelay wraps the relay, since the engine service serves its own
// handler, so the refusal is made per call.
type drainingSessions struct {
	draining *atomic.Bool
}

// refuses reports whether a call of procedure is refused: draining is set and the call is not the Fleet service's.
func (d drainingSessions) refuses(procedure string) bool {
	return d.draining.Load() && !strings.HasPrefix(procedure, "/"+fleetv1connect.FleetName+"/")
}

// drainingError is the error a refused call returns.
func drainingError() error {
	return errors.Join(connect.NewError(connect.CodeUnavailable, errors.New("orreryd is shutting down")))
}

// WrapUnary refuses a unary call the draining socket does not admit.
func (d drainingSessions) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if d.refuses(req.Spec().Procedure) {
			return nil, drainingError()
		}
		return next(ctx, req)
	}
}

// WrapStreamingClient returns next: the socket serves handlers only, so no client call passes through it.
func (d drainingSessions) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler refuses a streaming call the draining socket does not admit.
func (d drainingSessions) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if d.refuses(conn.Spec().Procedure) {
			return drainingError()
		}
		return next(ctx, conn)
	}
}

// sessionState returns the state directory getenv names and the environment of every child a holder runs, built from
// base: sessions, steps and gates alike build with Gradle daemonless (enginehost.GradleEnviron), since a holder's scope
// is stopped when the holder ends, which would end a daemon another step's build runs in, and with the machine's own
// Gradle settings from the orrery config directory (enginehost.MachineGradleDir).
func sessionState(
	ctx context.Context, getenv func(string) string, base []string, logger *slog.Logger,
) (string, []string, error) {
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		return "", nil, fmt.Errorf("step worktrees: %w", err)
	}
	environ, err := enginehost.GradleEnviron(
		ctx, hostexec.NewLocal(), base, stateDir, enginehost.UserGradleHome(getenv),
		enginehost.MachineGradleDir(getenv), logger)
	if err != nil {
		return "", nil, fmt.Errorf("session environment: %w", err)
	}
	return stateDir, environ, nil
}

// startEvidence builds the evidence runner over st and the steps, with its blobs under stateDir, and takes up the open
// evidence runs a previous run left. A failure to take them up is logged and serving goes on. Captured items are filed as
// briefs for the gatherers, which buildCaptures' captures answer, and the gatherer runner is built over the store and the
// steps, and takes up the gatherers a previous run left. The evidence runner wakes it for the epics whose briefs wait. Its
// runs and captures run on the hosts of their epics, which hosts resolves.
func (h *sessionHost) startEvidence(
	ctx context.Context,
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	hostName string,
	remotes map[string]*fleethost.Host,
	getenv func(string) string,
	logger *slog.Logger,
) {
	h.gatherers = enginehost.NewGatherers(enginehost.GatherersConfig{
		Pools:      h.pools,
		Store:      st,
		Steps:      h.steps,
		Deliver:    h.steps.DeliverChildEnd,
		Hosts:      hosts,
		Controller: hostName,
		Getenv:     getenv,
		Logger:     logger,
		Worktree:   h.gathererWorktree,
	})
	h.evidence = enginehost.NewEvidence(enginehost.EvidenceConfig{
		Store:      st,
		Steps:      h.steps,
		Hosts:      hosts,
		Controller: hostName,
		StateDir:   stateDir,
		Logger:     logger,
		Briefs:     st,
		Gatherers:  h.gatherers,
	})
	// The capture runner is built before the evidence runs resume, since a resumed run may wake a gatherer, and that gatherer's
	// runners run their state argvs in the capture runner's worktrees.
	h.buildCaptures(st, stateDir, opts, environ, hosts, hostName, hostLoadOf(remotes), rootListers(remotes), logger)
	// The activated fleet's warden asks and cancels through these runners, which it can reach only once they are bound.
	if h.fleetEvidence != nil {
		h.fleetEvidence.bind(h.captures, h.gatherers)
	}
	// An activated fleet supplies its own command runs, so they are built and resumed for the legacy broker only.
	if h.fixedController == nil {
		h.buildCommandRuns(st, stateDir, opts, environ, hosts, logger)
	}
	if err := h.evidence.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume evidence runs, serving anyway", "error", err)
	}
	h.resumeCaptures(ctx, logger)
	if h.fixedController == nil {
		h.resumeCommandRuns(ctx, logger)
	}
	if err := h.gatherers.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume gatherers, serving anyway", "error", err)
	}
}

// gathererWorktree gives the gatherers the worktree of epic's repository at commit, as the capture runner's WorktreeAt does. The
// gatherers are built before the capture runner, so a gatherer that asks before the capture runner is built is told so, and
// its runners' states say why.
func (h *sessionHost) gathererWorktree(ctx context.Context, epic, commit string) (string, func(), error) {
	captures := h.captureWorktrees.Load()
	if captures == nil {
		return "", nil, errors.New("the capture runner is not built yet")
	}
	dir, release, err := captures.WorktreeAt(ctx, epic, commit)
	if err != nil {
		return "", nil, fmt.Errorf("gatherer worktree: %w", err)
	}
	return dir, release, nil
}

// buildCaptures builds the capture runner over st, the steps and the pools, with its blobs and capture worktrees under stateDir
// and its gates under stateDir/gates. Its gates run in environ, under the holder scope that opts names, and each ended capture
// settles its briefs through the evidence runner, then records its end as the pending work of the step that asked for it,
// which the caller-event pass sends that step (see newCallerEvents). Its captures run on the hosts of their epics, which
// hosts resolves, and a capture of briefs marked after release runs on hostName, the controller's own. It is published to
// the gatherers as soon as it is built.
func (h *sessionHost) buildCaptures(
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	hostName string,
	hostLoad func(context.Context, string) (node.Load, error),
	roots map[string]hostrepo.RootLister,
	logger *slog.Logger,
) {
	h.captures = enginehost.NewCaptures(enginehost.CapturesConfig{
		Store:        st,
		Steps:        h.steps,
		Briefs:       h.evidence,
		Hosts:        hosts,
		Controller:   hostName,
		Pools:        h.pools,
		Environ:      environ,
		StateDir:     stateDir,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		Logger:       logger,
		HostLoad:     hostLoad,
		Live:         h.live,
		Lost:         h.lost,
		Roots:        roots,
	})
	h.captureWorktrees.Store(h.captures)
}

// buildCommandRuns builds the command runs over st, the pools and hosts, with their gates' holders under stateDir/gates,
// under the holder scope opts names and in environ, and with the live runs and machine loss the captures are given. Its
// runs are served by the Commands service (see serveConfig). It runs after startBroker, so the pools are up.
func (h *sessionHost) buildCommandRuns(
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	logger *slog.Logger,
) {
	h.commandRuns = enginehost.NewCommandRuns(enginehost.CommandRunsConfig{
		Store:        st,
		Pools:        h.pools,
		Hosts:        hosts,
		Live:         h.live,
		Lost:         h.lost,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		Environ:      environ,
		Logger:       logger,
	})
}

// resumeCommandRuns takes up the command runs a previous run left. A failure to take them up is logged and serving goes on.
func (h *sessionHost) resumeCommandRuns(ctx context.Context, logger *slog.Logger) {
	if err := h.commandRuns.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume command runs, serving anyway", "error", err)
	}
}

// startWarden builds the warden over the grants broker, the captures, the gatherers, steps and st, with hostLoad reading the
// load of each host and getenv the environment its role file is read from. It reaches the owner through router and
// h.wardenAlerts, so a tell under a new cause routes one notice and a repeat of the standing cause changes that notice
// in place (see wardenOwner). It takes up the warden steps a previous run left (see Warden.Resume), a failure to do so is
// logged and serving goes on, and then the broker's wakes that waited reach it (see wardenWakeRelay). The warden is built
// after the captures and gatherers resume, so each step it starts finds them running, and Close ends it at shutdown. It
// hands the exceptional runs that name a task to h.exceptionalTasks, which waits for the build runner, reads the live
// runs from h.live, stops the command runs its stop rulings name through h.commandRuns, which buildCommandRuns built before
// it, and resolves the hosts its moves name through h.controllerHosts. Its steps run on controller, the
// controller's host, in the warden's home under stateDir (see wardenHome).
func (h *sessionHost) startWarden(
	ctx context.Context,
	st *store.Store,
	steps enginehost.EvidenceSteps,
	router enginehost.Router,
	hostLoad func(context.Context, string) (node.Load, error),
	getenv func(string) string,
	controller, stateDir string,
	logger *slog.Logger,
) {
	// An activated fleet's watchdog and fleet warden are resumed and woken by its own cutover, so the legacy warden is
	// built for the legacy broker only.
	if h.fixedController != nil {
		return
	}
	if h.wardenSteps != nil {
		steps = h.wardenSteps(steps)
	}
	// The queue warden and the fleet warden run their steps in one home, which one of them makes for both.
	home := wardenHome(h.controllerHosts, controller, filepath.Join(stateDir, "warden"))
	owner := wardenOwner{router: router, alerts: h.wardenAlerts, logger: logger}
	h.warden = enginehost.NewWarden(enginehost.WardenConfig{
		Broker:     h.broker,
		Captures:   h.captures,
		Gatherers:  h.gatherers,
		Owner:      owner,
		Steps:      steps,
		Store:      st,
		HostLoad:   hostLoad,
		Getenv:     getenv,
		Logger:     logger,
		Tasks:      &h.exceptionalTasks,
		Live:       h.live,
		Commands:   h.commandRuns,
		Hosts:      h.controllerHosts,
		Controller: controller,
		Home:       home,
	})
	if err := h.warden.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume warden steps, serving anyway", "error", err)
	}
	h.wardenWake.set(ctx, h.warden)
	after := time.After
	if h.intervals != nil {
		after = h.intervals.After
	}
	h.startFleetWarden(ctx, st, steps, owner, controller, stateDir, home, getenv, after, logger)
}

// wardenHome returns the warden's Home: dir on controller, made there through hosts the first time a step needs it and
// whenever it has gone (enginehost.WardenHome). The drives of two hosts may start steps at once, so it makes dir under a
// lock of its own. A nil hosts resolves every name to this machine, as a Steps with no Hosts does.
func wardenHome(hosts hostexec.Hosts, controller, dir string) func(context.Context) (string, error) {
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	var mu sync.Mutex
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		host, err := hosts.Host(controller)
		if err != nil {
			return "", fmt.Errorf("find the controller %s: %w", controller, err)
		}
		return enginehost.WardenHome(ctx, host, dir)
	}
}

// resumeCaptures takes up the captures a previous run left. A failure to take them up is logged and serving goes on.
func (h *sessionHost) resumeCaptures(ctx context.Context, logger *slog.Logger) {
	if err := h.captures.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume captures, serving anyway", "error", err)
	}
}

// newSteps builds the steps over st, h's manager, writer and pools, with read-only steps' worktrees under stateDir and
// their gates' holders under stateDir/gates, under the holder scope opts names. Gates run in environ, and haiku makes
// each step's monitor and judge calls. A re-adopted step gets its return check (readoptCheck) and its agent gate
// (readoptGate) back, and every judged return reads the gatherer's judge bar (enginehost.GathererJudgeBar) and the
// state of its captures (enginehost.GathererJudgeNotes). Steps run on
// hostName, the controller's own, unless an epic, a start or placement names another, which hosts resolves; getenv
// resolves the Done gates a re-adopted integrator step's check reads. Each stored end or hold wakes h's caller events
// and its step's epic. The loads a task's implementer's process runs record are read through hostLoadOf over remotes.
func (h *sessionHost) newSteps(
	st *store.Store,
	opts options,
	stateDir string,
	environ []string,
	haiku *enginehost.Haiku,
	hostName string,
	hosts hostexec.Hosts,
	placement *enginehost.Placement,
	remotes map[string]*fleethost.Host,
	getenv func(string) string,
	logger *slog.Logger,
) *enginehost.Steps {
	// The triage starts its steps through the Steps, which is configured with it, so it is given them once they exist.
	triage := interpret.NewStepGateTriage(st, hosts, getenv)
	resolver := planner.NewResolver(baseEnviron(opts.environ), hosts)
	guidance := enginehost.NewGuidanceMatcher(hosts, logger)
	steps := enginehost.NewSteps(enginehost.StepsConfig{
		Sessions:     h.manager,
		Store:        st,
		Writer:       h.writer,
		Pools:        h.pools,
		Worktrees:    filepath.Join(stateDir, "step-worktrees"),
		Environ:      environ,
		Logger:       logger,
		Haiku:        haiku,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		TaskStages:   h.writerStages,
		ReadoptCheck: readoptCheck(st, resolver, hosts),
		ReadoptGate:  readoptGate(st),
		JudgeBar:     enginehost.GathererJudgeBar(st),
		JudgeNotes:   enginehost.GathererJudgeNotes(st),
		Escalation:   build.WatchEscalation(st, build.EpicProject(hosts, getenv)),
		Stored:       h.storedWake, EpicWake: h.stepEpicWake, Checks: h.checks,
		Upkeep:     st,
		GateTriage: triage,
		Metrics:    opts.metrics,
		Host:       hostName, Hosts: hosts, Placement: placement,
		HostLoad: hostLoadOf(remotes), Live: h.live, Lost: h.lost,
		Roots: rootListers(remotes), GuidanceChanged: h.guidanceChanged(guidance),
	})
	triage.SetSteps(steps)
	return steps
}

// guidanceChanged returns the Steps' GuidanceChanged hook, which wakes the broker's wardens for a change to the owner
// guidance read on host in the repository whose common git directory is gitDir. The wake reaches each host whose board
// holds a request waiting for that repository, through the same relay as the broker's other warden wakes (see
// wardenWakeRelay), and the warden judges the change from its next step.
func (h *sessionHost) guidanceChanged(
	matcher *enginehost.GuidanceMatcher,
) func(ctx context.Context, host, gitDir string) {
	return func(ctx context.Context, host, gitDir string) {
		h.broker.WakeOwnerGuidance(matcher.Match(ctx, host, gitDir), "owner guidance changed in "+gitDir)
	}
}

// newNodeChecks builds the node checks runner over st and the pools, with its check worktrees under stateDir and its
// gates under stateDir/gates. Its gates run in environ, under the holder scope and its memory cap that opts name, and
// the systemd-run of the holder scope runs each test run in its sandbox. Its
// checks run on the hosts of their epics or steps, which hosts resolves, and a check on the controller runs on
// hostName, the controller's own. Each check's gate reads the load of its host through hostLoad for its process run. It
// takes up no check: resumeNodeChecks does, once the steps are reconciled. The steps are built over it, so an agent gate
// step runs its test runs on it.
func (h *sessionHost) newNodeChecks(
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	hostName string,
	hostLoad func(context.Context, string) (node.Load, error),
	roots map[string]hostrepo.RootLister,
	logger *slog.Logger,
) {
	h.checks = enginehost.NewNodeChecks(enginehost.NodeChecksConfig{
		Store:        st,
		Hosts:        hosts,
		Controller:   hostName,
		Build:        orreryBuild(logger),
		Sandbox:      opts.holderScope,
		Pools:        h.pools,
		Environ:      environ,
		StateDir:     stateDir,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		Logger:       logger,
		HostLoad:     hostLoad,
		Live:         h.live,
		Lost:         h.lost,
		Roots:        roots,
	})
}

// orreryBuild returns the build of the running orreryd: the path of its executable with symlinks resolved, which is the
// nix store path of this build, so a build that update installs reads differently. When the path cannot be read it logs
// a warning and returns "unknown".
func orreryBuild(logger *slog.Logger) string {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		logger.Warn("build of orreryd unknown", "err", err)
		return "unknown"
	}
	return exe
}

// resumeNodeChecks takes up the open checks a previous run left on the node checks runner. A failure to take them up is
// logged and serving goes on.
func (h *sessionHost) resumeNodeChecks(ctx context.Context, logger *slog.Logger) {
	if err := h.checks.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume node checks, serving anyway", "error", err)
	}
}

// startFlow runs the interpreter over st until stop, with the planner and the build runner it builds over st and the
// steps as its planner and builder. The planner reads the agent from the role file on each pass; without one it parks
// each epic with pending triggers through a turn that starts no step. Each planned task's gate and judge are resolved
// by resolve. The build runner moves the builds the flow gives it through the steps and the evidence runner. The check,
// evidence and agent nodes of the flow run on the node checks, the evidence runner and the steps, and read the
// environment through getenv. The evidence runner is the flow's Judges too, so the stall check takes up a judging run
// nothing judges. With a router, the attention loop runs under the same context and routes the epics that need their owner through it,
// passing at each value of attentionTicks when it is not nil. With flowTicks set, the flow passes at start and once per
// SIGUSR1, and logs each pass to the file flowTicks names (flowSeam). Without flowTicks, each wake passes the flow too:
// a store write that moves an epic, a step end or hold of an epic, and a freed step slot that refused an epic
// (subscribeFlowWake). The ref conditions of the standing waits are read from origin through the checkouts that roots
// lists for each host (interpret.NewRefReader). The flow's SettleOwned is set on owned, when it is not nil, before the
// Fleet service is served, so each Result that settles a drive's Work reaches the flow (see ownedRelay).
func (h *sessionHost) startFlow(
	ctx context.Context,
	st *store.Store,
	router enginehost.Router,
	attentionTicks <-chan time.Time,
	flowTicks string,
	getenv func(string) string,
	resolve planner.Resolver,
	plannerWrap func(st planner.Store, hosts hostexec.Hosts) planner.Store,
	stateDir string,
	hosts hostexec.Hosts,
	controller string,
	roots map[string]hostrepo.RootLister,
	logger *slog.Logger,
	owned *ownedRelay,
) {
	// The planner's turns settle through st, or through st as the plannerWrap seam wraps it over the pass's Hosts.
	var plannerStore planner.Store = st
	if plannerWrap != nil {
		plannerStore = plannerWrap(st, hosts)
	}
	plannerRun := planner.New(planner.Config{
		Store: plannerStore,
		Steps: h.steps,
		Agent: func() (string, error) {
			role, err := roles.Get(getenv, "planner")
			if err != nil {
				return "", fmt.Errorf("planner role: %w", err)
			}
			return role.Name, nil
		},
		Logger:     logger,
		Resolve:    resolve,
		OriginHead: enginehost.FetchOriginHead,
	})
	// The build wakes the flow through the relay when a task's free rerun has waited out its wait: the relay hands the
	// wake to the interpreter, which subscribeFlowWake below sets it to.
	var stages proof.StageService
	if h.proofStages != nil {
		stages = h.proofStages
	}
	buildRun := build.New(build.Config{
		ProofStages: stages,

		Store:    st,
		Steps:    h.steps,
		Evidence: h.evidence,
		Checks:   h.checks,
		Getenv:   getenv,
		StateDir: stateDir,
		Hosts:    hosts,
		Logger:   logger,
		Wake:     h.flowWake.Wake,
		Runs:     h.broker,
	})
	// The warden's exceptional runs that name a task wait for this runner, which carries out their rulings.
	h.exceptionalTasks.set(buildRun)
	var flowCtx context.Context
	flowCtx, h.stopFlow = context.WithCancel(ctx)
	ticks, passed := flowSeam(flowCtx, flowTicks, logger)
	flow := interpret.New(interpret.Config{
		ProofStages: stages,

		Store:      st,
		Planner:    plannerRun,
		Builder:    buildRun,
		Checks:     h.checks,
		Evidence:   h.evidence,
		Steps:      h.steps,
		Reviewers:  &interpret.EpicReviewers{Agreement: st},
		Ending:     st,
		Gatherers:  h.gatherers,
		Judges:     h.evidence,
		StateDir:   stateDir,
		Hosts:      hosts,
		Controller: controller,
		WaitRefs:   interpret.NewRefReader(hosts, roots),
		Getenv:     getenv,
		Logger:     logger,
		Ticks:      ticks,
		Passed:     passed,
		Drives:     h.driveListener,
	})
	// Install the release fence before any queued check can relaunch.
	h.resumeNodeChecks(ctx, logger)
	h.runFlow(flowCtx, flow, logger, st, owned)
	if router == nil {
		return
	}
	attention := planner.NewAttention(planner.AttentionConfig{
		Store: st, Router: router, Ticks: attentionTicks, Logger: logger,
	})
	h.attentionDone = make(chan struct{})
	go func() {
		attention.Run(flowCtx)
		close(h.attentionDone)
	}()
	designNotices := designnotice.NewPass(designnotice.Config{Store: st, Router: router, Logger: logger})
	h.designNoticesDone = make(chan struct{})
	go func() {
		designNotices.Run(flowCtx)
		close(h.designNoticesDone)
	}()
}

// readyHooks is what wakeOnTake sets its hook on: the fleetctl Keeper of opts.fleet.
type readyHooks interface {
	OnReady(fn func(host string))
}

// worktreeSweeper is what wakeOnTake sweeps a host's orphan step worktrees with each time the host becomes ready. The
// Steps satisfies it.
type worktreeSweeper interface {
	SweepWorktrees(ctx context.Context, hostName string) (enginehost.WorktreeSweep, error)
}

// wakeOnTake wakes the flow for the epics stored on a host each time that host becomes ready to take work: when its Take
// opens while it is not behind, or when its heartbeat moves it to the controller's protocol. So work a pass left for a host
// that could take none, as a host op that failed while the host was offline or behind, is taken up again once the host can
// take work. Each time, it also sweeps the orphan step worktrees of that host (see sweepStepWorktrees), on a goroutine of its
// own, so the hook never blocks a Take. It does nothing when opts.fleet has no Keeper that takes the hook. A failure to list
// the epics is logged, and that wake is skipped.
func (h *sessionHost) wakeOnTake(
	ctx context.Context, opts options, st *store.Store, sweeper worktreeSweeper, logger *slog.Logger,
) {
	if opts.fleet == nil {
		return
	}
	keeper, ok := opts.fleet.Keeper.(readyHooks)
	if !ok {
		return
	}
	keeper.OnReady(func(name string) {
		go sweepStepWorktrees(ctx, sweeper, name, logger)
		epics, err := st.Epics(ctx)
		if err != nil {
			logger.WarnContext(ctx, "list epics to wake for a host's take", "host", name, "err", err)
			return
		}
		h.flowWake.Wake(epicsOnHost(epics, name))
	})
}

// sweepStepWorktrees sweeps the orphan step worktrees of host and logs what it did. The Steps logs each foreign entry it
// leaves, so this logs the counts, and the error of a sweep that fails.
func sweepStepWorktrees(ctx context.Context, sweeper worktreeSweeper, host string, logger *slog.Logger) {
	sweep, err := sweeper.SweepWorktrees(ctx, host)
	if err != nil {
		logger.WarnContext(ctx, "sweep step worktrees", "host", host, "removed", sweep.Removed, "kept", sweep.Kept,
			"foreign", len(sweep.Foreign), "err", err)
		return
	}
	logger.InfoContext(ctx, "swept step worktrees", "host", host, "removed", sweep.Removed, "kept", sweep.Kept,
		"foreign", len(sweep.Foreign))
}

// epicsOnHost returns the ids of epics whose stored host is name, in their order.
func epicsOnHost(epics []store.ChangeRow, name string) []string {
	var ids []string
	for _, epic := range epics {
		if epic.Host == name {
			ids = append(ids, epic.ID)
		}
	}
	return ids
}

// flowWakeRelay hands the epics a wake names to the flow's interpreter wake, which subscribeFlowWake sets. Until then a
// wake does nothing: the interpreter's first pass, which covers every epic, makes up for it. It is safe from any
// goroutine, never blocks, and takes only its own lock.
type flowWakeRelay struct {
	mu   sync.Mutex
	wake func(epics []string)
}

// set makes wake the interpreter's wake that Wake hands epics to.
func (r *flowWakeRelay) set(wake func(epics []string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wake = wake
}

// Wake hands epics to the interpreter's wake, or does nothing while none is set. The wake is called outside the lock.
func (r *flowWakeRelay) Wake(epics []string) {
	r.mu.Lock()
	wake := r.wake
	r.mu.Unlock()
	if wake != nil {
		wake(epics)
	}
}

// dueWakeRelay wakes the due pass that startDue sets it to. Until then a wake does nothing: the due pass's first pass,
// which covers every row, makes up for it. It is safe from any goroutine, never blocks, and takes only its own lock.
type dueWakeRelay struct {
	mu   sync.Mutex
	wake func()
}

// set makes wake the due pass's wake that Wake calls.
func (r *dueWakeRelay) set(wake func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wake = wake
}

// Wake calls the due pass's wake, or does nothing while none is set. The wake is called outside the lock.
func (r *dueWakeRelay) Wake() {
	r.mu.Lock()
	wake := r.wake
	r.mu.Unlock()
	if wake != nil {
		wake()
	}
}

// wardenWakeRelay hands the grants broker's warden wakes to the warden startWarden sets. Until then the wakes wait, and
// set hands them on once the warden has resumed. The broker marks a fact fired when it wakes the warden, so a wake that
// was lost here would not come again until the host made progress. It is safe from any goroutine and takes only its own
// lock.
type wardenWakeRelay struct {
	mu      sync.Mutex
	warden  *enginehost.Warden
	pending []grants.WardenWake
}

// Wake hands wake to the warden, or keeps it until set makes the warden. The warden's Wake is called under the lock, and
// the warden never calls back into the relay, so the lock cannot be held against itself.
func (r *wardenWakeRelay) Wake(ctx context.Context, wake grants.WardenWake) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.warden == nil {
		r.pending = append(r.pending, wake)
		return
	}
	r.warden.Wake(ctx, wake)
}

// set makes warden the warden the wakes reach, and hands it the wakes that waited, in the order they came, from ctx.
func (r *wardenWakeRelay) set(ctx context.Context, warden *enginehost.Warden) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warden = warden
	for _, wake := range r.pending {
		warden.Wake(ctx, wake)
	}
	r.pending = nil
}

// wireStage sets and returns the Stage service over st, steps and sessions, which reads getenv. The service supplies
// the open-item list and acceptance check for delivery. sessions starts the session
// that continues a design's conversation. hosts resolves the host names a design runs its steps on, controller is the
// name of the controller's host, and remotes holds each remote host, whose roots hold the checkouts a design's steps run
// in.
func (h *sessionHost) wireStage(
	st *store.Store, steps *enginehost.Steps, sessions stage.SessionStarter, getenv func(string) string,
	hosts hostexec.Hosts, controller string, remotes map[string]*fleethost.Host,
) *stage.Service {
	service := stage.NewService(stage.Config{
		Store: st, Steps: steps, Sessions: sessions, Now: time.Now, Getenv: getenv,
		Hosts: hosts, Controller: controller, Roots: rootListers(remotes),
	})
	h.stage = service
	return service
}

// wireStore points st's engine liveness at the manager, makes h.changes the change feed that st's session-events hook
// publishes each event write to, for the Changes service to relay, and gives the host the client inbox: the parts serve
// built in clients, or, for a start that does not come through serve and so is given none, parts built over st with no
// renderer and no alert inbox. The alert inbox of clients, when there is one, is the one the wardens' standing notices
// are read and changed through (h.wardenAlerts).
func (h *sessionHost) wireStore(st *store.Store, clients clientInbox) {
	st.SetEngineLive(h.manager.Live)
	h.changes = enginehost.NewChangeFeed()
	st.OnSessionEvents(h.changes.Publish)
	h.paneSends = st
	if clients.devices == nil {
		clients = newClientInbox(st, clientinbox.SystemClock{}, make(clientinbox.Renderers))
	}
	h.clients, h.clientQueue, h.clientHandlers = clients.devices, clients.queue, clients.handlers
	if clients.inbox != nil {
		h.wardenAlerts = clients.inbox
	}
}

// subscribeFlowWake makes wake the flow's wake: the relay the steps and the manager hand epics to, and a store
// epics-changed listener, which calls it on each write that moves an epic and then wakes the due pass. The listener's
// stop is kept as stopFlowWake, which shutdown calls. The due pass wakes on an epic write too, since a limit's due row
// for an epic is stored with the epic's pause, which moves its revision.
func (h *sessionHost) subscribeFlowWake(st *store.Store, wake func(epics []string)) {
	h.flowWake.set(wake)
	h.stopFlowWake = st.ListenEpicsChanged(func(epics []string) {
		wake(epics)
		h.dueWake.Wake()
		if h.epicWrites != nil {
			h.epicWrites(epics)
		}
	})
}

// stepEpicWake is the steps' EpicWake: it hands the epic of a step end or hold to the flow.
func (h *sessionHost) stepEpicWake(epic string) {
	h.flowWake.Wake([]string{epic})
}

// stepStored is the part of the steps' Stored (see storedWake) that wakes the caller-event delivery, and then the due
// pass, since a step limit publishes its due row once the write that stores it has committed. It does not block.
func (h *sessionHost) stepStored() {
	h.callerEvents.Wake()
	h.dueWake.Wake()
}

// clearStoreHooks stops the flow's epics-changed listener of host and clears the session-events hook of st, so no write
// after it reaches the flow or calls that hook. A nil st has no hooks, and a nil host has no listener.
func clearStoreHooks(st *store.Store, host *sessionHost) {
	if st == nil {
		return
	}
	if host != nil && host.stopFlowWake != nil {
		host.stopFlowWake()
	}
	st.OnSessionEvents(nil)
}

// flowSeam returns the test seam of the flow when path is set: the channel the flow passes at, which gets one value per
// SIGUSR1, and the function the flow calls after each pass, which appends a line to path. The SIGUSR1 handler is
// installed here, before the flow starts, and it is stopped when ctx ends. Without a path it returns nil and nil, and
// SIGUSR1 keeps its default action.
func flowSeam(ctx context.Context, path string, logger *slog.Logger) (<-chan time.Time, func()) {
	if path == "" {
		return nil, nil
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGUSR1)
	ticks := make(chan time.Time)
	go forwardSignals(ctx, signals, ticks)
	return ticks, func() { appendPassLine(ctx, logger, path) }
}

// forwardSignals sends one value on ticks for each signal it receives, until ctx ends. It stops the signals when it
// returns.
func forwardSignals(ctx context.Context, signals chan os.Signal, ticks chan<- time.Time) {
	defer signal.Stop(signals)
	for {
		select {
		case <-ctx.Done():
			return
		case <-signals:
		}
		select {
		case <-ctx.Done():
			return
		case ticks <- time.Now():
		}
	}
}

// appendPassLine appends one line to the file at path, which logs each pass of the flow. A failed write is logged, and
// serving goes on.
func appendPassLine(ctx context.Context, logger *slog.Logger, path string) {
	file, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = file.WriteString("pass\n")
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		logger.ErrorContext(ctx, "write flow pass line, serving anyway", "path", path, "error", err)
	}
}

// newWakes builds the caller-event delivery over st, the loop the Steps engine's stored wake calls (see storedWake). It
// is built before the Steps engine, so the wake reaches it from the first stored hold.
// The caller-event delivery wakes a pane on a remote host through the remote hosts of the hosts file, by way of paneWaiters.
// It also sets the processes the grants broker follows for the grants of each of those hosts (see grantHosts), and the
// hosts the broker samples their state through, which startBroker hands the broker.
func (h *sessionHost) newWakes(
	st *store.Store,
	opts options,
	remotes map[string]*fleethost.Host,
	stateDir string,
	logger *slog.Logger,
) {
	h.grantHosts = grantHosts(remotes)
	h.fleetHosts = remotes
	opts.paneAgents = paneWaiters(remotes)
	h.newCallerEvents(st, opts, stateDir, logger)
}

// storedWake is the Steps engine's stored wake. A hold or resume that the Steps engine stores calls it, so the caller
// events and the due pass each check at once (see stepStored). Each Wake call returns without blocking.
func (h *sessionHost) storedWake() {
	h.stepStored()
}

// newCallerEvents builds the caller-event delivery over st as h.callerEvents. Its wake is the trigger of every caller
// event: the manager's EventWake, the steps' Stored, the store's OnCallerEvent, and the pane observer. The first pass
// is the pending-work pass, which sends the end of each step its caller waits on (see enginehost.PendingWorkEvents).
// The passes send through one CallerSender: a headless caller gets its event as a prompt through the manager, a pane
// caller gets it through the pane of its host (see enginehost.HostPaneWake): the controller's own pane through its
// node's agent in opts.paneAgents, as a remote host's is. A step caller gets the end of its step as a prompt while
// that step is open (see Steps.DeliverChildEnd), or is only marked when the step has ended. Neither depends on a
// router, since a caller event goes to its caller alone. The sender's Deliver and DeliverStep read h.manager and
// h.steps when they send, which is after startSessions has set them. When opts.callerEventPassed is not nil, it is
// called after each pass returns, and opts.callerEventTimer and opts.callerWakePane replace the retry timer and the
// controller's node's pane wake. The pending-work pass's kinds are the step's end and a capture's end, whose logs are read
// from the blobs under stateDir.
func (h *sessionHost) newCallerEvents(st *store.Store, opts options, stateDir string, logger *slog.Logger) {
	local := opts.callerWakePane
	if local == nil {
		local = controllerWakePane(opts)
	}
	sender := enginehost.NewCallerSender(enginehost.CallerSenderConfig{
		Deliver: func(ctx context.Context, req enginehost.DeliverRequest) error {
			return h.manager.Deliver(ctx, req)
		},
		DeliverStep: func(ctx context.Context, req enginehost.DeliverRequest) error {
			return h.steps.DeliverChildEnd(ctx, req)
		},
		WakePane:    enginehost.HostPaneWake(opts.orrery, local, opts.paneAgents),
		SessionHost: st.SessionHost,
		Store:       st,
		Now:         time.Now,
		Logger:      logger,
	})
	passes := []enginehost.CallerPass{
		enginehost.NewPendingWorkEvents(enginehost.PendingWorkEventsConfig{
			Store: st, Sender: sender,
			Kinds: []enginehost.WorkKind{enginehost.StepWorkKind(st), enginehost.CaptureWorkKind(st, stateDir)},
		}),
		enginehost.NewStepWakes(enginehost.StepWakesConfig{Store: st, Sender: sender}),
		planner.NewEpicCallerEvents(planner.EpicCallerEventsConfig{Store: st, Sender: sender}),
	}
	if opts.callerEventPassed != nil {
		for i, pass := range passes {
			passes[i] = passedPass{pass: pass, passed: opts.callerEventPassed}
		}
	}
	h.callerEvents = enginehost.NewCallerEvents(enginehost.CallerEventsConfig{
		Passes: passes, NewTimer: opts.callerEventTimer, Logger: logger,
	})
	st.OnCallerEvent(h.callerEvents.Wake)
}

// guardPassHosts returns hosts with each host call the interpreter's pass makes reported. The components the pass
// reaches are given the result: the node checks, the steps, the evidence runner, the flow and its resolver. Each host
// call the pass makes is logged as an error that names the host and the op, as a guard rail: a pass must not block on a
// host, so a call it makes is a defect to find, not a behavior to keep.
func guardPassHosts(ctx context.Context, logger *slog.Logger, hosts hostexec.Hosts) hostexec.Hosts {
	return hostexec.GuardPass(hosts, func(host, op string) {
		logger.ErrorContext(ctx, "host call made in the interpreter pass", "host", host, "op", op)
	})
}

// passHostsOf sets h.passHosts to guardPassHosts of hosts, and returns it. startSessions calls it once, so every
// component the pass reaches is given h.passHosts, the same value.
func (h *sessionHost) passHostsOf(ctx context.Context, logger *slog.Logger, hosts hostexec.Hosts) hostexec.Hosts {
	h.passHosts = guardPassHosts(ctx, logger, hosts)
	return h.passHosts
}

// baseEnviron returns environ, the base environment the controller's children, its git and its agents start from, or
// the process's own environment when environ is nil (see options.environ).
func baseEnviron(environ []string) []string {
	if environ == nil {
		return os.Environ()
	}
	return environ
}

// wrapHost returns host as the hostWrap seam wraps it under name, or host itself when no seam is set. startSessions
// passes each host of its hostexec.Map through it.
func (opts options) wrapHost(name string, host hostexec.Host) hostexec.Host {
	if opts.hostWrap == nil {
		return host
	}
	return opts.hostWrap(name, host)
}

// startCallerEvents runs h.callerEvents until shutdown, on one goroutine. Its Run makes one round at its start, then
// one on each wake and each retry of a failed round (see enginehost.CallerEvents). It is started after the reconcile,
// so no round runs before the rows are reconciled.
func (h *sessionHost) startCallerEvents(ctx context.Context) {
	var eventsCtx context.Context
	eventsCtx, h.stopCallerEvents = context.WithCancel(ctx)
	h.callerEventsDone = make(chan struct{})
	go func() {
		defer close(h.callerEventsDone)
		h.callerEvents.Run(eventsCtx)
	}()
}

// publishCallerWake stores the caller-event wake of host in holder, which wakeCallerOnDone calls. A nil host, or one
// that runs no caller-event delivery, stores nothing.
// publishCallerWakeReady publishes the caller wake of host, as publishCallerWake does, and then ends the start's mark with
// start.Ready, so the mark ends after the wake is published and before READY=1 is sent.
func publishCallerWakeReady(holder *atomic.Pointer[func()], host *sessionHost, start *startctx.Start) {
	publishCallerWake(holder, host)
	start.Ready()
}

func publishCallerWake(holder *atomic.Pointer[func()], host *sessionHost) {
	if host == nil || host.callerEvents == nil {
		return
	}
	wake := host.callerEvents.Wake
	holder.Store(&wake)
}

// passedPass is a caller-event pass that calls passed after each run of pass returns.
type passedPass struct {
	pass   enginehost.CallerPass
	passed func()
}

// Pass runs the pass, then calls passed, and returns the pass's error.
func (p passedPass) Pass(ctx context.Context) error {
	err := p.pass.Pass(ctx)
	p.passed()
	if err != nil {
		return fmt.Errorf("caller event pass: %w", err)
	}
	return nil
}

// newWriters builds the session and step event writer and opens the usage ledger beside the store.
// Native processes report usage through their session pumps even when no gateway is running.
func (h *sessionHost) newWriters(ctx context.Context, opts options, st *store.Store, getenv func(string) string) {
	h.writer = enginehost.NewWriter(enginehost.WriterConfig{
		Applier: st, Logger: h.logger, Metrics: opts.metrics,
	})
	storePath, err := store.Path(getenv)
	if err == nil {
		h.nativeUsage, err = ledger.Open(ctx, ledger.Path(storePath))
	}
	if err != nil {
		h.logger.WarnContext(ctx, "native usage ledger unavailable", "err", err)
	}
}

// newCron builds the host's cron scheduler over st, and stores it as h.cron. Each due fire goes through the manager's
// DeliverCron, or through opts.cronDeliver when that is set. The delivery reads h.manager when a fire is due, which is
// after startSessions has set it.
func (h *sessionHost) newCron(opts options, st *store.Store, logger *slog.Logger) {
	deliver := func(ctx context.Context, req enginehost.DeliverRequest) error {
		if opts.cronDeliver != nil {
			return opts.cronDeliver(ctx, req)
		}
		return h.manager.DeliverCron(ctx, req)
	}
	h.cron = enginehost.NewCronScheduler(enginehost.CronSchedulerConfig{
		Store: st, Deliver: deliver, Now: opts.cronNow, NewTimer: opts.cronTimers, Logger: logger,
	})
}

// startCron runs the cron scheduler until stop, on its own cancel, and closes cronDone when its Run returns.
func (h *sessionHost) startCron(ctx context.Context) {
	var cronCtx context.Context
	cronCtx, h.stopCron = context.WithCancel(ctx)
	go func() {
		defer close(h.cronDone)
		h.cron.Run(cronCtx)
	}()
}

// startIdle runs the manager's stop of idle sessions until stop.
func (h *sessionHost) startIdle(ctx context.Context) {
	var idleCtx context.Context
	idleCtx, h.stopIdle = context.WithCancel(ctx)
	go func() {
		h.manager.RunIdle(idleCtx)
		close(h.idleDone)
	}()
}

// startWriter runs the host's writer until stopWriter, on a context that outlives ctx's cancel so a shutdown can
// still flush, and closes writerDone when the writer returns.
func (h *sessionHost) startWriter(ctx context.Context) {
	var writerCtx context.Context
	writerCtx, h.stopWriter = context.WithCancel(context.WithoutCancel(ctx))
	go func() {
		h.writer.Run(writerCtx)
		close(h.writerDone)
	}()
}

// startDue resumes the due rows over st until stop, by the clock now, or time.Now when now is nil. It passes once when it
// starts, then on each wake of the due relay (see dueWakeRelay) and at each due row's moment and each standing wait's next
// check. A wait checked by a pass wakes the flow's interpreter for its epic (flowWakeRelay). Its steps are the host's
// steps, which startSessions has re-adopted before it starts the pass. A probe row, a limit with no known reset, is
// resumed on the limit readings of the ledger beside st's store file, which getenv locates, and the account each row's
// step last sent a request with; when the store path does not resolve, each probe row waits for its backoff.
func (h *sessionHost) startDue(
	ctx context.Context, st *store.Store, now func() time.Time, getenv func(string) string, logger *slog.Logger,
) {
	if now == nil {
		now = time.Now
	}
	config := enginehost.DuePassConfig{
		Store:   st,
		Steps:   h.steps,
		Now:     now,
		Checked: h.flowWake.Wake,
		Logger:  logger,
	}
	if storePath, err := store.Path(getenv); err == nil {
		reader := ledger.NewReader(ledger.Path(storePath))
		config.Readings = reader
		config.Accounts = &enginehost.LedgerDueAccounts{Store: st, Ledger: reader}
	} else {
		logger.ErrorContext(ctx, "due pass: probe rows wait for their backoff", "err", err)
	}
	due := enginehost.NewDuePass(config)
	h.dueWake.set(due.Wake)
	var dueCtx context.Context
	dueCtx, h.stopDue = context.WithCancel(ctx)
	go func() {
		defer close(h.dueDone)
		due.Run(dueCtx)
	}()
}

// startProbes probes the idle accounts of st through the gateway opts.gateway names until stop. Its readings are the
// ledger beside st's store file, which getenv locates. It clocks on opts.probeNow, or time.Now when that is nil, arms
// opts.probeTimer, or the default when that is nil, and runs claude through opts.probeExec, or the default when that is
// nil. It passes at start, then as its timer fires and at once each time st adds an account, through st's OnAccountAdded
// hook (enginehost.LimitProber.Run and Wake), so an account added through the Accounts service is probed without
// waiting for the timer. It starts nothing when opts.gateway is empty, and returns an error when the store path does
// not resolve, which starts nothing.
func (h *sessionHost) startProbes(
	ctx context.Context,
	st *store.Store,
	opts options,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	if opts.gateway == "" {
		return nil
	}
	storePath, err := store.Path(getenv)
	if err != nil {
		return fmt.Errorf("limit prober: %w", err)
	}
	now := opts.probeNow
	if now == nil {
		now = time.Now
	}
	prober := enginehost.NewLimitProber(enginehost.LimitProberConfig{
		Accounts: st,
		Readings: ledger.NewReader(ledger.Path(storePath)),
		Gateway:  opts.gateway,
		Claude:   opts.claude,
		Environ:  os.Environ(),
		Now:      now,
		NewTimer: opts.probeTimer,
		Exec:     opts.probeExec,
		Logger:   logger,
		Probed:   h.dueWake.Wake,
	})
	st.OnAccountAdded(func(string) { prober.Wake() })
	var probesCtx context.Context
	probesCtx, h.stopProbes = context.WithCancel(ctx)
	go func() {
		defer close(h.probesDone)
		prober.Run(probesCtx)
	}()
	return nil
}

// startLimitWatchers starts the limit questions of host, then the limit prober, until stop. A start that fails returns its
// error, and the questions start first, so a failed prober start leaves them for shutdown to stop.
func (h *sessionHost) startLimitWatchers(
	ctx context.Context,
	st *store.Store,
	opts options,
	router enginehost.Router,
	host string,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	if err := h.startLimitQuestions(ctx, st, router, host, getenv, logger); err != nil {
		return err
	}
	return h.startProbes(ctx, st, opts, getenv, logger)
}

// startLimitQuestions raises and withdraws, through router, the limit questions of the conversations of host, until stop.
// It hands the Accounts service the watcher, so an answer is carried out through it. Its readings are the ledger beside
// st's store file, which getenv locates, and its reads come from a reader of that file. It starts nothing and returns an
// error when the store path does not resolve.
func (h *sessionHost) startLimitQuestions(
	ctx context.Context,
	st *store.Store,
	router enginehost.Router,
	host string,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	storePath, err := store.Path(getenv)
	if err != nil {
		return fmt.Errorf("limit questions: %w", err)
	}
	questions := enginehost.NewLimitQuestions(enginehost.LimitQuestionsConfig{
		Host:     host,
		Reader:   store.NewReader(storePath),
		Readings: ledger.NewReader(ledger.Path(storePath)),
		Answers:  st,
		Route:    router,
		Logger:   logger,
	})
	h.accounts.Questions = questions
	var questionsCtx context.Context
	questionsCtx, h.stopQuestions = context.WithCancel(ctx)
	go func() {
		defer close(h.questionsDone)
		questions.Run(questionsCtx)
	}()
	return nil
}

// startSummaries writes the summary of each stored epic that has none, through haiku. It checks every epic at start,
// then each epic the store stores, on the store's OnEpicStored hook, until stop.
func (h *sessionHost) startSummaries(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	logger *slog.Logger,
) {
	summaries := enginehost.NewEpicSummaries(enginehost.EpicSummariesConfig{
		Store:  st,
		Haiku:  haiku,
		Logger: logger,
	})
	st.OnEpicStored(summaries.Wake)
	var summariesCtx context.Context
	summariesCtx, h.stopSummaries = context.WithCancel(ctx)
	go func() {
		defer close(h.summariesDone)
		summaries.Run(summariesCtx)
	}()
}

// startTitles writes the title of each headless session that has none, from its first prompt through haiku. It checks
// every untitled session at start, then each session whose first prompt the store stores, on the store's OnFirstPrompt
// hook, until stop.
func (h *sessionHost) startTitles(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	logger *slog.Logger,
) {
	titles := enginehost.NewSessionTitles(enginehost.SessionTitlesConfig{
		Store:  st,
		Haiku:  haiku,
		Logger: logger,
	})
	st.OnFirstPrompt(titles.Wake)
	var titlesCtx context.Context
	titlesCtx, h.stopTitles = context.WithCancel(ctx)
	h.titlesDone = make(chan struct{})
	go func() {
		defer close(h.titlesDone)
		titles.Run(titlesCtx)
	}()
}

// startHeadlines refreshes the headline of each headless session whose turns have ended since its last headline, from
// its first prompt and recent turns through haiku. It checks every due session at start, then each session the wake it
// returns names, until stop. The store's OnTurnEnded hook calls that wake for each session whose turn end the store
// stores.
func (h *sessionHost) startHeadlines(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	logger *slog.Logger,
) func(session string) {
	headlines := enginehost.NewSessionHeadlines(enginehost.SessionHeadlinesConfig{
		Store:  st,
		Haiku:  haiku,
		Logger: logger,
	})
	var headlinesCtx context.Context
	headlinesCtx, h.stopHeadlines = context.WithCancel(ctx)
	h.headlinesDone = make(chan struct{})
	go func() {
		defer close(h.headlinesDone)
		headlines.Run(headlinesCtx)
	}()
	return headlines.Wake
}

// startTurnEnded starts the session headlines and the session closures, and sets the store's single OnTurnEnded hook to
// wake both for each session whose turn end the store stores.
func (h *sessionHost) startTurnEnded(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	models map[string]string,
	logger *slog.Logger,
) {
	headlinesWake := h.startHeadlines(ctx, st, haiku, logger)
	closuresWake := h.startClosures(ctx, st, haiku, models, logger)
	st.OnTurnEnded(func(session string) {
		headlinesWake(session)
		closuresWake(session)
	})
}

// startClosures stores whether each headless session whose turn ended done is closed, from its recent turns through the
// closure judge, which calls haiku under models. It judges each session the wake it returns names, until stop. The
// store's OnTurnEnded hook calls that wake for each session whose turn end the store stores.
func (h *sessionHost) startClosures(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	models map[string]string,
	logger *slog.Logger,
) func(session string) {
	closures := enginehost.NewSessionClosures(enginehost.SessionClosuresConfig{
		Store:  st,
		Judge:  closurejudge.New(haiku, models),
		Logger: logger,
	})
	var closuresCtx context.Context
	closuresCtx, h.stopClosures = context.WithCancel(ctx)
	h.closuresDone = make(chan struct{})
	go func() {
		defer close(h.closuresDone)
		closures.Run(closuresCtx)
	}()
	return closures.Wake
}

// startReports writes the report of each ended epic that has none, through haiku. It checks every ended epic at start,
// then each epic the store ends, on the store's OnEpicEnded hook, until stop.
func (h *sessionHost) startReports(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	logger *slog.Logger,
) {
	reports := enginehost.NewEpicReports(enginehost.EpicReportsConfig{
		Store:  st,
		Haiku:  haiku,
		Logger: logger,
	})
	st.OnEpicEnded(reports.Wake)
	var reportsCtx context.Context
	reportsCtx, h.stopReports = context.WithCancel(ctx)
	go func() {
		defer close(h.reportsDone)
		reports.Run(reportsCtx)
	}()
}

// abortStart shuts the host down, stopping the loops already started, and returns err, for a start that fails after
// some loops started.
func (h *sessionHost) abortStart(err error) error {
	h.shutdown()
	return err
}

// shutdown stops the broker, stops the idle check, closes the client sender and waits for its carries, stops the flow
// and waits for it to return, which waits for the planner's turns, and waits for the attention loop, the due pass, the
// limit prober when one runs, the cron fires, the epic summaries, the session titles, the session headlines, the session closures and the
// epic reports to return, stops the caller-event delivery and waits for it to return, closes the warden and waits for its
// drives, closes the captures and waits for their drives, closes the node checks, the evidence runner and the gatherers
// and waits for their drives, ends every step loop, stops every live session, closes an activated fleet's transport
// watchers once, and ends the writer after its last flush. The notices the sessions started are
// waited on in serve. Without a broker, manager and writer it does nothing.
func (h *sessionHost) shutdown() {
	h.stopBroker()
	h.phase("fleet discovery", h.stopFleetDiscovery)
	if h.clientSender != nil {
		h.phase("client sender", h.clientSender.Close)
	}
	if h.manager != nil {
		h.phase("idle check", func() {
			h.stopIdle()
			<-h.idleDone
		})
		h.phase("flow", func() {
			h.stopFlow()
			<-h.flowDone
		})
		h.phase("node checks", h.checks.Close)
		h.phase("evidence", h.evidence.Close)
		h.phase("gatherers", h.gatherers.Close)
		if h.attentionDone != nil {
			h.phase("attention", func() { <-h.attentionDone })
		}
		if h.designNoticesDone != nil {
			h.phase("design notices", func() { <-h.designNoticesDone })
		}
		h.phase("due pass", func() {
			h.stopDue()
			<-h.dueDone
		})
		if h.stopProbes != nil {
			h.phase("limit probes", func() {
				h.stopProbes()
				<-h.probesDone
			})
		}
		if h.stopQuestions != nil {
			h.phase("limit questions", func() {
				h.stopQuestions()
				<-h.questionsDone
			})
		}
		h.phase("cron fires", func() {
			h.stopCron()
			<-h.cronDone
		})
		h.phase("epic summaries", func() {
			h.stopSummaries()
			<-h.summariesDone
		})
		h.phase("session titles", func() {
			h.stopTitles()
			<-h.titlesDone
		})
		h.phase("session headlines", func() {
			h.stopHeadlines()
			<-h.headlinesDone
		})
		h.phase("session closures", func() {
			h.stopClosures()
			<-h.closuresDone
		})
		h.phase("epic reports", func() {
			h.stopReports()
			<-h.reportsDone
		})
		h.phase("caller events", func() {
			h.stopCallerEvents()
			<-h.callerEventsDone
		})
		h.phase("warden", h.warden.Close)
		h.phase("fleet warden", h.fleetWarden.Close)
		h.phase("captures", h.captures.Close)
		h.phase("steps", h.steps.Close)
		h.phase("sessions", h.manager.Close)
	}
	// An activated fleet's proof, recovery and transport watchers end after the work above, which may still use the
	// transport. CloseTransport closes them once, and it never cancels remote work.
	if h.fixedController != nil {
		h.phase("fleet transport", h.fixedController.CloseTransport)
	}
	if h.nativeUsage != nil {
		if err := h.nativeUsage.Close(); err != nil {
			h.logger.Warn("close native usage ledger", "err", err)
		}
	}
	if h.writer != nil {
		h.phase("writer", func() {
			h.stopWriter()
			<-h.writerDone
		})
	}
}

// phase runs the shutdown phase name through shutdownPhase on the host's logger, or on a discarding one when the host
// has none.
func (h *sessionHost) phase(name string, phase func()) {
	logger := h.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	shutdownPhase(logger, name, phase)
}

// openStore opens the store at its resolved path and logs "store open" once the store is open and migrated. A store
// that is busy when it opens, as Litestream holds it during a checkpoint, is tried again each storeOpenRetry, waiting on
// retryAfter (time.After when nil), until it opens or ctx ends; the wait is logged as "store busy, retrying open". When
// the path does not resolve or the store cannot be opened for another reason, it logs the error and returns nil, so
// orreryd serves hooks and notifications without the store. The store warns on logger of each call over 100 ms and
// counts it on metrics, and each of its writes waits at most busy for the write lock.
func openStore(
	ctx context.Context,
	getenv func(string) string,
	logger *slog.Logger,
	metrics *telemetry.Daemon,
	busy time.Duration,
	retryAfter func(time.Duration) <-chan time.Time,
) *store.Store {
	path, err := store.Path(getenv)
	if err != nil {
		logger.ErrorContext(ctx, "store unavailable, serving without it", "error", err)
		return nil
	}
	if retryAfter == nil {
		retryAfter = time.After
	}
	for {
		st, err := store.Open(ctx, path, store.WithLogger(logger), store.WithSlowCallCounter(metrics.StoreSlowCall),
			store.WithBusyTimeout(busy))
		if err == nil {
			logger.InfoContext(ctx, "store open", "path", path)
			return st
		}
		if !store.Busy(err) {
			logger.ErrorContext(ctx, "store unavailable, serving without it", "path", path, "error", err)
			return nil
		}
		logger.WarnContext(ctx, "store busy, retrying open", "path", path, "error", err)
		select {
		case <-retryAfter(storeOpenRetry):
		case <-ctx.Done():
			return nil
		}
	}
}

// attachStore attaches st to the router, which stores the notices already pending and restores the ones a previous
// orreryd left. Without a store there is nothing to attach. serve calls it before the sessions start, so a reconciled
// session's notice is newer than any it restores.
func attachStore(ctx context.Context, st *store.Store, router *route.Router) {
	if st == nil {
		return
	}
	router.Attach(ctx, st)
}

// closeStore closes st when it is open and logs a failed close.
func closeStore(ctx context.Context, st *store.Store, logger *slog.Logger) {
	if st == nil {
		return
	}
	if err := st.Close(); err != nil {
		logger.ErrorContext(ctx, "close store", "error", err)
	}
}

// shutdownRouter waits for the router's running decisions, then closes it, so a notice received before shutdown routes
// instead of ending with a shutdown line.
func shutdownRouter(router *route.Router) {
	router.Wait()
	router.Close()
}

// closeLog closes noticeLog and logs a failed close.
func closeLog(ctx context.Context, noticeLog *route.Log, logger *slog.Logger) {
	if err := noticeLog.Close(); err != nil {
		logger.ErrorContext(ctx, "close notice log", "error", err)
	}
}

// tmuxClient returns the client for server. Its error names the server that did not resolve.
func tmuxClient(server tmuxctl.Server) (*tmuxctl.Client, error) {
	client, err := tmuxctl.New(server)
	if err != nil {
		return nil, fmt.Errorf("resolve tmux server: %w", err)
	}
	return client, nil
}

// relay routes every host's pane notices. Each host's node reports its panes to the Keeper, which hands each transition
// to observeRemote, the one path a pane's notice takes, whichever host the pane is on. The controller's own panes are
// those of its node, under the controller's one name, so they take the same path as any other host's.
type relay struct {
	home    string
	logger  *slog.Logger
	router  *route.Router    // routes the waiting and done notices to the inbox, or to the desk alone without one
	judge   *donejudge.Judge // decides whether a plain done needs the user before it routes
	reads   *readTimes       // each pane's newest read report
	webhook *alerts.Webhook  // the POST /alerts intake that routes to router; nil without --metrics-listen
	views   *doneViews       // each done's viewing check, which the notice's first watching check takes
	now     func() time.Time // the clock the viewing checks read; nil reads time.Now

	orrery   string                       // the controller's one name, the host of the controller's own panes
	closures *closurejudge.Judge          // decides whether a done pane's conversation is closed
	verdicts atomic.Pointer[verdictStore] // stores the closure verdicts, once the store opens
	closing  sync.WaitGroup               // the closure checks, which wait returns after
	// callerWake holds the caller-event wake once startSessions has returned the host, so a done pane does nothing until
	// then (see publishCallerWake and wakeCallerOnDone).
	callerWake atomic.Pointer[func()]
	// hostFiles resolves each remote host's name to its file ops, which a remote pane's transcript, context stamp and
	// closure check read through (see remoteFiles).
	hostFiles remoteFiles
	// panes reads each remote host's newest snapshot of a pane, which a remote pane's notice text and rebuild read. It is
	// set once the Keeper is attached; nil reads the snapshot the event carried instead (see remotePanes).
	panes remotePanes
	// owned hands the Results that settle a drive's Work to the flow (see ownedRelay). startFlow sets it.
	owned ownedRelay
	// clientSettled hands the Results that settle a pane message's Work to the client sender (see clientSettledRelay).
	// startClientSender sets it.
	clientSettled clientSettledRelay
}

// clock returns the time the relay's viewing checks compare the tmux clients' input with: r.now's, or time.Now's when
// r.now is nil.
func (r *relay) clock() time.Time {
	if r.now == nil {
		return time.Now()
	}
	return r.now()
}

// doneView is the one viewing check a done transition makes: whether a client of the pane's tmux server shows the pane
// with recent input, or the error of the check. The notice's first watching check and the autoseen observer both take
// it, so a done reads its pane's window and clients once.
type doneView struct {
	viewing bool
	err     error
}

// doneViews hands each pane's done view from the relay's observer to the autoseen observer, which the daemon calls
// next for the same transition: it calls a transition's observers in order, one transition at a time. A remote pane's
// done view is handed to its notice's first watching check instead. Each view is keyed by its pane's notice key, so a
// pane of one host never takes another's view. A nil doneViews keeps nothing.
type doneViews struct {
	mu    sync.Mutex
	views map[notice.Key]doneView
}

// newDoneViews returns an empty doneViews.
func newDoneViews() *doneViews {
	return &doneViews{views: make(map[notice.Key]doneView)}
}

// put keeps view as key's done view until it is taken or forgotten.
func (v *doneViews) put(key notice.Key, view doneView) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.views[key] = view
}

// take returns and forgets key's done view, and reports whether one was kept.
func (v *doneViews) take(key notice.Key) (doneView, bool) {
	if v == nil {
		return doneView{}, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	view, ok := v.views[key]
	delete(v.views, key)
	return view, ok
}

// forget drops key's done view when its session ends.
func (v *doneViews) forget(key notice.Key) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.views, key)
}

// readTimes keeps each pane's newest read time, keyed by the pane's notice key, so a read of one host's pane never reads
// as another's. Read reports arrive on connection goroutines and watching checks run on the router's, so it is safe for
// concurrent use.
type readTimes struct {
	mu    sync.Mutex
	times map[notice.Key]int64
}

// newReadTimes returns an empty readTimes.
func newReadTimes() *readTimes {
	return &readTimes{times: make(map[notice.Key]int64)}
}

// note keeps read as key's read time when it is newer than the one kept.
func (rt *readTimes) note(key notice.Key, read int64) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if read > rt.times[key] {
		rt.times[key] = read
	}
}

// recent reports whether key was read within readWindow before now.
func (rt *readTimes) recent(key notice.Key, now time.Time) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	read, ok := rt.times[key]
	return ok && now.Sub(time.Unix(read, 0)) <= readWindow
}

// forget drops key's read time when its session ends.
func (rt *readTimes) forget(key notice.Key) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	delete(rt.times, key)
}

// paneText is the text a notification carries, as stored on its pane, and the pane's session and window index.
type paneText struct {
	summary, label, question string
	session                  string
	window                   int
}

// newSessionHaiku returns the Haiku caller a controller's sessions use, which observes its prompts on opts' metrics.
func newSessionHaiku(opts options) *enginehost.Haiku {
	return enginehost.NewHaiku(enginehost.HaikuConfig{
		Claude: opts.claude, Environ: baseEnviron(opts.environ), Metrics: opts.metrics,
	})
}

// newDoneJudge returns the judge of done notices, which asks claude for each verdict under the per-context models, and
// observes each verdict's prompt on metrics.
func newDoneJudge(claude string, models map[string]string, metrics *telemetry.Daemon) *donejudge.Judge {
	return donejudge.New(enginehost.NewHaiku(enginehost.HaikuConfig{
		Claude: claude, Environ: os.Environ(), Metrics: metrics,
	}), models)
}

// serveRouteInputs is what serve gives routeConfig besides the viewing tracker.
type serveRouteInputs struct {
	Host         string
	JudgeDelay   time.Duration
	JudgeTimeout time.Duration
	Now          func() time.Time
	After        func(d time.Duration, f func()) (stop func() bool)
	StoreAfter   func(d time.Duration, f func()) (stop func() bool)
	Desk         route.DeskSink
	Log          route.Recorder
	Logger       *slog.Logger
	// Inbox raises the router's notices as alerts. It is nil without a store, when the router posts to the desk alone.
	Inbox route.InboxSink
}

// routeConfig returns the route.Config that serve builds its router from. Its Viewing check is viewing.viewed, so a
// notice whose key the page views is held. serve and the viewing tests both build the router through it.
func routeConfig(in serveRouteInputs, viewing *viewTracker) route.Config {
	return route.Config{
		Host:         in.Host,
		Now:          in.Now,
		After:        in.After,
		StoreAfter:   in.StoreAfter,
		JudgeDelay:   in.JudgeDelay,
		JudgeTimeout: in.JudgeTimeout,
		Desk:         in.Desk,
		Viewing:      viewing.viewed,
		Log:          in.Log,
		Logger:       in.Logger,
		Inbox:        in.Inbox,
	}
}

// newRelay returns hub with the router cfg builds, which hub routes its notices through. The router restores each
// stored notice through the rebuild of its source kind: a session notice through enginehost.RestoreNotice, an epic
// notice through planner.RestoreNotice, a design notice through designnotice.RestoreNotice, a pane notice through hub's
// rebuildPane. So hub is built first, and cfg's Rebuild is set here.
// A set webhook attaches to the router.
func newRelay(cfg route.Config, hub *relay) *relay {
	cfg.Rebuild = map[string]route.Rebuild{
		enginehost.SessionSource: enginehost.RestoreNotice,
		planner.EpicSource:       planner.RestoreNotice,
		designnotice.SourceKind:  designnotice.RestoreNotice,
		paneSourceKind:           hub.rebuildPane,
	}
	hub.router = route.New(cfg)
	if hub.webhook != nil {
		hub.webhook.Attach(hub.router)
	}
	return hub
}

// judgeOn returns the Judge of a done transition: the verdict on the Stop hook's last assistant message. The call runs
// against the URL and env of the context stamp in effect for the transition's cwd under the relay's home, read through
// files, the file system of the transition's pane, or else against the transition's base URL, as the summarizer does,
// with the directory dir returns named in that URL. A stamp that cannot be read fails the judge without a call.
func (r *relay) judgeOn(
	transition daemon.Transition, files stamp.Files, dir func(context.Context) string,
) func(context.Context) (route.Verdict, error) {
	message := transition.LastMessage
	return func(ctx context.Context) (route.Verdict, error) {
		baseURL, env, err := r.accountOf(ctx, files, transition)
		if err != nil {
			return route.Verdict{}, fmt.Errorf("done judge: %w", err)
		}
		return r.judge.DoneIn(ctx, dir(ctx), baseURL, env, message)
	}
}

// wakeCallerOnDone calls the caller-event wake that publishCallerWake holds, if any. A pane caller's applied state
// becoming done may let the event its pane held go, so a done of any host calls it. It does nothing while no wake is
// held, and the wake does not block.
func (r *relay) wakeCallerOnDone() {
	if fn := r.callerWake.Load(); fn != nil {
		(*fn)()
	}
}

// wait returns once every closure check has finished, so each verdict is stored before serve closes the store.
func (r *relay) wait() {
	r.closing.Wait()
}

func (h *sessionHost) startSessionObservers(
	ctx context.Context,
	st *store.Store,
	haiku *enginehost.Haiku,
	opts options,
	logger *slog.Logger,
) {
	h.startSummaries(ctx, st, haiku, logger)
	h.startTitles(ctx, st, haiku, logger)
	h.startTurnEnded(ctx, st, haiku, opts.models, logger)
	h.startReports(ctx, st, haiku, logger)
}

func (h *sessionHost) runFlow(
	flowCtx context.Context,
	flow *interpret.Runner,
	logger *slog.Logger,
	st *store.Store,
	owned *ownedRelay,
) {
	if owned != nil {
		owned.set(flow.SettleOwned)
	}
	var recovery sync.WaitGroup
	collector := h.subscribeProofFlow(st, flow.Wake)
	if collector != nil {
		recovery.Go(func() { collector.run(flowCtx, logger) })
		recovery.Go(func() { h.proofStages.recover(flowCtx, logger) })
	}
	go func() {
		flow.Run(flowCtx)
		// Run cancels the drives it leaves under way when the flow stops, and each ends once its work returns, so the flow is
		// done only when its drives have ended: the store closes after flowDone.
		flow.WaitDrives()
		recovery.Wait()
		close(h.flowDone)
	}()
}
