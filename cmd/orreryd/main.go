// Command orreryd is the orrery daemon. It listens on a unix socket for seen, read and input reports, applies each
// session registry update to the pane it names, starts summaries, and routes waiting and done notifications to the
// desk stream and Web Push. With --sessions it also serves the engine session socket: the enginehost Manager, Steps,
// Writer, pools and evidence, and the planner and build runners. With --metrics-listen it serves /metrics and POST
// /alerts on that address.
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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/agents"
	"github.com/joshsymonds/orrery/internal/alerts"
	"github.com/joshsymonds/orrery/internal/autoseen"
	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/closurejudge"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/designnotice"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/donejudge"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/inapp"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/notice"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/panewatch"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/route"
	"github.com/joshsymonds/orrery/internal/sdnotify"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/stage"
	"github.com/joshsymonds/orrery/internal/stamp"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/summary"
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
	// a trace.
	flightThreshold = 10 * time.Second
	// flightDirName is the directory beside the store that holds the flight traces.
	flightDirName = "traces"
	// noticeLogName is the notice log's file name, beside the push store.
	noticeLogName = "notices.jsonl"
	// readWindow is how long after a read report its pane still counts as read, so a waiting notice for it is held.
	readWindow = 30 * time.Second
	// silentNotWanted is why a notice goes nowhere when push.Wanted does not want its state.
	silentNotWanted = "state not wanted"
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
	// attentionTicks is a test seam: when set, the attention loop passes at each value it delivers in place of every
	// five seconds, and production leaves it nil.
	attentionTicks <-chan time.Time
	// epicWrites is a test seam: when set, the store's epics-changed hook calls it with the epics a write moved, after
	// the flow's wake and the due pass's wake. Production leaves it nil.
	epicWrites func(epics []string)
	// owned is the relay of the Results that settle a drive's Work, which startFlow sets the flow to. serve sets it to
	// the hub's relay, and a test that starts sessions without one leaves it nil.
	owned *ownedRelay
	// hostFiles is the relay's routed hosts, which startSessions sets to the Hosts it routes work through. serve sets it
	// to the relay's own (see remoteFiles).
	hostFiles *remoteFiles
	// storeRetryAfter is a test seam: openStore waits on the channel it returns for a busy store open to be tried again,
	// in place of time.After. Production leaves it nil.
	storeRetryAfter func(time.Duration) <-chan time.Time
	// gateSliceWeight is a test seam: the function that sets the gate slice's CPUWeight as serve starts. Production
	// leaves it nil, which is holderhost.SetGateSliceWeight.
	gateSliceWeight func(ctx context.Context) error
	// dueNow is a test seam: the clock the due pass reads to decide which limited steps are due. Production leaves it
	// nil, which is time.Now. A test whose steps carry fixed reset dates sets it, so the real date never makes them due.
	dueNow func() time.Time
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
	// callerWakePane is a test seam: the function the caller-event delivery calls in place of cli.WakePane to send text
	// to a pane caller on this machine. Production leaves it nil.
	callerWakePane func(ctx context.Context, server, pane, text string) (bool, error)
	// paneAgents are the agents of the hosts file, by host name, through which the caller-event delivery wakes a pane
	// caller on a remote host (see newCallerEvents). startSessions loads them from the hosts file; a test that calls
	// newCallerEvents directly leaves them nil.
	paneAgents map[string]enginehost.PaneWaker
	// relayWhoIs is a test seam: the WhoIs the relay of --relay-listen admits its connections by, in place of
	// node.Tailnet(). Production leaves it nil.
	relayWhoIs node.WhoIs
	// hostWrap is a test seam: it wraps each host that startSessions puts in its hostexec.Map, the controller's Local and
	// each hosts.toml host's Exec, by the host's name, in place of the host itself (see wrapHost). Production leaves
	// it nil.
	hostWrap func(name string, host hostexec.Host) hostexec.Host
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

// checkLimits refuses a negative --judge-delay or --store-busy-timeout, each as a usage error.
func checkLimits(judgeDelay, storeBusy time.Duration) error {
	if judgeDelay < 0 {
		return usagef("--judge-delay must not be negative, got %v", judgeDelay)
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
	if err := checkLimits(*judgeDelay, *storeBusy); err != nil {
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

// listenSockets listens on the notices (desk) socket beside the daemon socket first, then on the daemon socket. A client
// that sees the daemon socket listening therefore also finds the notices socket listening. When the second listen fails
// it closes the first.
func listenSockets(socket string) (net.Listener, net.Listener, error) {
	deskLn, err := daemon.Listen(deskstream.SocketPath(socket))
	if err != nil {
		return nil, nil, fmt.Errorf("desk socket: %w", err)
	}
	ln, err := daemon.Listen(socket)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("daemon socket: %w", err), deskLn.Close())
	}
	return ln, deskLn, nil
}

// startDesk returns a hub for host that serves the desk stream on deskLn in the background. A failure to serve is
// logged. The caller closes the hub.
func startDesk(ctx context.Context, host string, deskLn net.Listener, logger *slog.Logger) *deskstream.Hub {
	desk := deskstream.NewHub(host, logger)
	go func() {
		if err := desk.Serve(deskLn); err != nil {
			logger.ErrorContext(ctx, "serve desk stream", "error", err)
		}
	}()
	return desk
}

// serveRelay returns the relay serve observes panes through: its done and closure judges run opts' claude and
// models, under home, and it mirrors through mirror.
func serveRelay(opts options, home string, logger *slog.Logger, mirror *daemon.Mirror) *relay {
	return &relay{
		claude:      opts.claude,
		models:      opts.models,
		orrery:      opts.orrery,
		home:        home,
		logger:      logger,
		judge:       newDoneJudge(opts.claude, opts.models),
		closures:    newClosureJudge(opts.claude, opts.models),
		reads:       newReadTimes(),
		mirror:      mirror,
		webhook:     opts.webhook,
		summarizers: make(map[tmuxctl.Server]*summary.Summarizer),
		views:       newDoneViews(),
		now:         opts.relayNow,
	}
}

// serve listens on the daemon and desk sockets and serves frames while it opens the store, so no frame waits for the
// store. The first tidy runs once the store is open and the sessions have started. A failed sessions start stops
// serving and returns its error. Once the store is open, serve returns only after the store is closed. serve sends
// systemd READY=1 once the sessions have started, or once the store has opened when there are no sessions. With
// --metrics-listen, the ready time is recorded just before READY=1. With a flight recorder, a start to READY over its
// threshold writes a start trace once READY=1 is sent. Once the store is open, serve renames each row that names the
// machine's host name as the controller's one name, and names each row that reads no host as that name, before the
// sessions start; a rename, naming, notices or sessions start that fails stops serving and returns its error. Once the store is open, serve also sets the Keeper that records each hosts.toml host's
// reports in it, which the Fleet service answers from.
func serve(ctx context.Context, opts options, logger *slog.Logger, getenv func(string) string) error {
	host, err := controllerHost(opts, getenv)
	if err != nil {
		return err
	}
	opts.orrery = host
	storePath, store, pushes, err := openPushes(opts, getenv)
	if err != nil {
		return err
	}
	noticeLog, err := route.OpenLog(filepath.Join(filepath.Dir(storePath), noticeLogName))
	if err != nil {
		return fmt.Errorf("notice log: %w", err)
	}
	// The log closes last, after the router and the notices that write to it have stopped.
	defer closeLog(ctx, noticeLog, logger)
	notices := notice.New(host, pushes, time.Now, logger)
	// A failed sessions start cancels ctx, so everything that ctx ends stops as it does on a signal.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// The watch logs the shutdown's start and writes the goroutine stacks of one that runs long, until serve returns.
	defer watchShutdown(ctx, logger, stacksDir(getenv), shutdownStacksAfter)()
	ln, deskLn, err := listenSockets(opts.socket)
	if err != nil {
		return err
	}
	desk := startDesk(ctx, host, deskLn, logger)
	// The hub closes last, after the sessions and notices that post to it have stopped.
	defer shutdownPhase(logger, "desk", desk.Close)
	// shutdownServe closes pages first, so its Watch streams end before the session socket stops.
	pages := inapp.NewHub()
	// The viewing tracker holds the notices of the key the web view views, and is fed by each input report.
	viewing := newViewTracker(time.Now)
	viewing.orrery = host

	// The mirror waits for the store that the open below attaches to it.
	mirror := daemon.NewPendingMirror(host, time.Now, logger)
	home := getenv("HOME")
	hub := newRelay(routeConfig(serveRouteInputs{
		Host:       host,
		Now:        time.Now,
		JudgeDelay: routeJudgeDelay(opts.judgeDelay),
		Desk:       desk,
		Phone:      notices,
		Pages:      pages,
		Subscribed: hasSubscription(store),
		Log:        noticeLog,
		Logger:     logger,
	}, viewing), serveRelay(opts, home, logger, mirror))
	router := hub.router
	// The Fleet service records each host's seen panes on the router and streams the desk's lines. Its Results that
	// settle a drive's Work go to the hub's owned relay, which the flow sets (see ownedRelay).
	opts.fleet, opts.owned, opts.hostFiles = &enginehost.Fleet{
		Router: router, Reports: fleetReports{reads: hub.reads, viewing: viewing}, Desk: desk,
	}, &hub.owned, &hub.hostFiles
	// callerWake holds the caller-event wake once startSessions has returned the host, so the pane observer does nothing
	// until then.
	var callerWake atomic.Pointer[func()]
	// The first tidy waits for tidyStart, which closes once the store is open and the sessions have started.
	tidyStart := make(chan struct{})
	watch := startPaneWatch(ctx, logger, home, router)
	serveDone := serveInBackground(ctx, ln, daemon.Config{
		Server:        opts.server,
		DefaultServer: opts.defaultServer,
		Home:          home,
		Sessions:      opts.sessions,
		Observers: []daemon.Observer{
			func(transition daemon.Transition) { hub.observe(ctx, transition) },
			autoseen.New(time.Now, logger, func(pane string, seen int64) {
				router.Seen(ctx, notice.Key{Pane: pane, Host: host}, seen)
			}, hub.viewer),
			callerWakeOnDone(&callerWake),
		},
		Seen:      hookSeen(ctx, router, host),
		Input:     desk.Input,
		Viewing:   func(report daemon.ViewReport) { viewing.note(report.Input, report.View) },
		Read:      hookRead(hub.reads, host),
		Logger:    logger,
		Mirror:    mirror,
		TidyStart: tidyStart,
		Updates:   watch.updates,
		// Each tidy pass retries the notice row writes the store refused, so they are stored once it takes writes.
		AfterTidy: notices.Retry,
	})

	st := openStore(ctx, getenv, logger, opts.metrics, opts.storeBusy, opts.storeRetryAfter)
	// The notices the Notices service answers with. A hosts file that fails to load is a start error, as it is refused.
	pageNotices, pageErr := controllerPageNotices(pages, router, host, time.Now, getenv)
	// A row stored under the machine's host name reads the controller's one name, and a row from before the host column
	// has no host until this names it, so every row reads the host it runs on before the manager reconciles it.
	startErr := errors.Join(
		nameControllerRows(ctx, st, opts.host, host), nameUnhosted(ctx, st, host), nameUnhostedDesigns(ctx, st, host),
		pageErr)
	// The Keeper is attached before the store restores each stored notice: a remote pane's notice rebuilds from the
	// Keeper's snapshot of its pane, so the Keeper must be in place first. The Fleet service is served only once the
	// sessions start, below, so the Keeper set here is in place before any report reads it. Without a store there is no
	// Keeper, and reports are refused as unavailable.
	if st != nil {
		startErr = errors.Join(startErr, attachHostKeeper(ctx, opts, st, hub, logger, getenv))
	}
	attachStore(ctx, st, mirror, notices, router)
	hub.attachVerdicts(st)
	// The gate slice takes its weight before the sessions and the gates they run start.
	setGateSliceWeight(ctx, opts, logger)
	var sessions *sessionHost
	if startErr == nil && opts.sessions {
		sessions, startErr = startSessions(ctx, opts, host, st, router, pageNotices, logger, getenv)
	}
	publishCallerWake(&callerWake, sessions)
	if startErr != nil {
		stop()
	} else {
		close(tidyStart)
		notifyReady(ctx, logger, opts)
	}
	serveErr := serveError(awaitServe(ctx, logger, serveDone, watch))
	shutdownPhase(logger, "metrics listener", opts.stopMetricsListener)
	sessionErr := shutdownServe(ctx, logger, pages, st, hub, sessions, router, notices)
	return errors.Join(startErr, serveErr, sessionErr)
}

// setGateSliceWeight sets the gate slice's CPUWeight as the controller starts, through the gateSliceWeight seam of opts
// when a test sets one. A failure is logged and serving goes on.
func setGateSliceWeight(ctx context.Context, opts options, logger *slog.Logger) {
	set := opts.gateSliceWeight
	if set == nil {
		set = holderhost.SetGateSliceWeight
	}
	if err := set(ctx); err != nil {
		logger.ErrorContext(ctx, "set gate slice weight, serving anyway", "error", err)
	}
}

// openPushes opens the push store at its default path, for opts' push hosts, and the publisher that sends through it.
// It returns the store's path too, which the notice log lies beside.
func openPushes(opts options, getenv func(string) string) (string, *push.Store, *push.Publisher, error) {
	storePath, err := push.DefaultStorePath(getenv)
	if err != nil {
		return "", nil, nil, fmt.Errorf("push store: %w", err)
	}
	store, err := push.NewStore(storePath, opts.pushHosts)
	if err != nil {
		return "", nil, nil, fmt.Errorf("push store: %w", err)
	}
	pushes, err := push.NewPublisher(store, &http.Client{Timeout: notifyTimeout}, opts.metrics)
	if err != nil {
		return "", nil, nil, fmt.Errorf("push publisher: %w", err)
	}
	return storePath, store, pushes, nil
}

// awaitServe returns the error daemon.Serve returns on serveDone. Once ctx has ended, the wait for Serve's shutdown is
// logged as the hook socket phase. The pane watch is stopped on return, before serve closes the router its unreadable
// entries notify.
func awaitServe(ctx context.Context, logger *slog.Logger, serveDone <-chan error, watch *paneWatch) error {
	defer watch.stop(logger)
	select {
	case err := <-serveDone:
		return err
	case <-ctx.Done():
	}
	var err error
	shutdownPhase(logger, "hook socket", func() { err = <-serveDone })
	return err
}

// serveError wraps err, the error that awaitServe returned, as serve's error. It returns nil when err is nil.
func serveError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("serve: %w", err)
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

// notifyReady records the ready time on metrics, then sends systemd READY=1 to opts.notifySocket. An empty socket means
// systemd did not start orreryd, so nothing is sent. A failed send is logged and serving goes on. A nil metrics records
// nothing. The start to READY time is then observed by the flight recorder, which writes a start trace when it is over
// the threshold.
func notifyReady(ctx context.Context, logger *slog.Logger, opts options) {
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

// serveInBackground runs daemon.Serve on ln with cfg until ctx is done. The returned channel receives Serve's error
// once it has returned.
func serveInBackground(ctx context.Context, ln net.Listener, cfg daemon.Config) <-chan error {
	done := make(chan error, 1)
	go func() { done <- daemon.Serve(ctx, ln, cfg) }()
	return done
}

// paneWatch is the pane watch of one serve: the channel its pane updates go to, which Serve takes them from, and the
// means to stop the watch and wait for it to return.
type paneWatch struct {
	updates chan daemon.PaneUpdate
	cancel  context.CancelFunc
	done    chan struct{} // closed once the watch has returned, or at once when it never started
}

// startPaneWatch makes the session registry under home, the directory Claude Code writes its entries to, and runs the
// pane watch of it in a goroutine. Run sends each pane update on the watch's updates, and each registry entry or
// transcript it cannot read goes to router as a notice. A directory that cannot be made is logged, and no watch runs.
// An error Run returns is logged too, except the context's error, which is how every run ends. Without a home there is
// no registry, so no directory is made and no watch runs.
func startPaneWatch(ctx context.Context, logger *slog.Logger, home string, router *route.Router) *paneWatch {
	watchCtx, cancel := context.WithCancel(ctx)
	watch := &paneWatch{updates: make(chan daemon.PaneUpdate), cancel: cancel, done: make(chan struct{})}
	if home == "" {
		close(watch.done)
		return watch
	}
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		logger.ErrorContext(ctx, "create session registry", "dir", dir, "error", err)
		close(watch.done)
		return watch
	}
	go func() {
		defer close(watch.done)
		err := panewatch.Run(watchCtx, panewatch.Config{
			Dir:     dir,
			Home:    home,
			Proc:    paneregistry.SystemProc(),
			Updates: watch.updates,
			Unreadable: func(path string, err error) {
				router.Notify(watchCtx, registryNotice(path, err))
			},
			Logger: logger,
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			logger.ErrorContext(ctx, "watch panes", "error", err)
		}
	}()
	return watch
}

// stop ends the pane watch and waits until it has returned, so that no unreadable entry notifies the router once serve
// closes it. The wait is logged as the pane watch phase.
func (w *paneWatch) stop(logger *slog.Logger) {
	w.cancel()
	shutdownPhase(logger, "pane watch", func() { <-w.done })
}

// shutdownServe runs once Serve has returned. It closes pages first, so the Watch streams open on it end before the
// session socket stops serving. It waits for the summaries and then for the mirror's deferred syncs and tidies, stops
// the sessions, then waits for the router and the notices, since the sessions can post to them, clears the store hooks,
// and closes the store. It returns the sessions' stop error.
func shutdownServe(
	ctx context.Context,
	logger *slog.Logger,
	pages *inapp.Hub,
	st *store.Store,
	hub *relay,
	sessions *sessionHost,
	router *route.Router,
	notices *notice.Notices,
) error {
	shutdownPhase(logger, "pages", pages.Close)
	shutdownPhase(logger, "pane summaries", hub.wait)
	// Serve and the summaries have returned, so nothing defers more mirror work, and what was deferred lands before
	// the store closes.
	if hub.mirror != nil {
		shutdownPhase(logger, "mirror", hub.mirror.Wait)
	}
	var sessionErr error
	if sessions != nil {
		sessionErr = sessions.stop()
	}
	// Stopping the sessions can notify an interrupted turn, so the router and the notices are waited on after it. The
	// notices close before the store, so a row write the store refused gets its last try while the store is open.
	shutdownPhase(logger, "router", func() { shutdownRouter(router) })
	shutdownPhase(logger, "notices", func() { notices.Close(ctx) })
	clearStoreHooks(st)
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
	manager    *enginehost.Manager
	steps      *enginehost.Steps
	epics      enginehost.EpicCommands
	steering   enginehost.SteeringSessions
	contracts  *enginehost.Contracts
	designs    *enginehost.Designs
	stage      enginev1connect.StageHandler
	accounts   *enginehost.Accounts
	failures   enginehost.FailureStore
	writer     *enginehost.Writer
	broker     *grants.Broker
	pools      enginehost.PoolCommands
	grantHosts map[string]grants.HostProcesses
	evidence   *enginehost.Evidence
	captures   *enginehost.Captures  // the capture runner over the store, the steps and the pools, nil without a store
	gatherers  *enginehost.Gatherers // the gatherer runner over the store and the steps, nil without a store
	// warden is the short-lived model that reads a host's board when the grants broker wakes it, nil without a store (see
	// startWarden). wardenWake hands the broker's wakes to it.
	warden     *enginehost.Warden
	wardenWake wardenWakeRelay

	// fleetHosts holds the fleethost.Host of each hosts.toml host by name, whose host state the grants broker samples (see
	// startBroker).
	fleetHosts map[string]*fleethost.Host

	// passHosts is the Hosts that startSessions gives the components the interpreter's pass reaches: the hosts of the
	// session, with each host call the pass makes reported (see guardPassHosts). It is nil without a store.
	passHosts hostexec.Hosts

	// captureWorktrees publishes the capture runner once it is built, for the gatherers' runner states (see gathererWorktree).
	captureWorktrees atomic.Pointer[enginehost.Captures]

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
	// relayDraining is set once shutdown starts. From then on the relay serves only what a host needs to finish the work
	// the shutdown's phases send it, and answers every other call unavailable (see drainingRelay).
	relayDraining atomic.Bool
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
	// paneSends records the texts sent to panes, nil without a store. The PaneSends service on the session socket
	// serves it.
	paneSends enginehost.PaneSendRecorder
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
// gates fail for want of pools. The Notices service on it answers from notices, and refuses as unavailable when notices
// is nil. With st open, each call of the Epics service on it that names an epic records its session in st. The Changes
// service on it relays the sessions each store write appends events to, from the change feed st publishes to. With
// opts.relayListen set and a hosts file that lists a host, the relay of those agents serves the same calls on that
// address, except the Hosts service, until stop (startRelay); a relay that fails to open fails startup.
func startSessions(
	ctx context.Context,
	opts options,
	hostName string,
	st *store.Store,
	router enginehost.Router,
	notices enginehost.NoticeSource,
	logger *slog.Logger,
	getenv func(string) string,
) (*sessionHost, error) {
	host := newSessionHost(logger)
	host.epicWrites = opts.epicWrites
	var commands enginehost.Commands
	var stepCommands enginehost.StepCommands
	var evidence enginehost.EvidenceCommands
	var crons enginehost.CronCommands
	// The controller's host is the one this machine runs as hostName, and every epic and contract the controller serves
	// resolves its host through hosts. Each hosts.toml host's name resolves to its Exec, which its remote host serves, so
	// work whose host is that name runs on that machine.
	hosts, remotes := routedHosts(ctx, opts, hostName, getenv, logger)
	placement, err := hostPlacement(hostName, getenv, remotes)
	if err != nil {
		return nil, err
	}
	if st != nil {
		stateDir, childEnviron, err := adoptSessionState(ctx, st, hostName, getenv, logger)
		if err != nil {
			return nil, err
		}
		host.newWriter(opts, st, logger)
		host.newCron(opts, st, logger)
		host.newWakes(st, opts, remotes, logger)
		haiku := enginehost.NewHaiku(enginehost.HaikuConfig{Claude: opts.claude, Environ: os.Environ()})
		host.manager = enginehost.NewManager(enginehost.Config{
			Shell:       opts.sessionShell,
			Claude:      opts.claude,
			Environ:     childEnviron,
			HolderScope: opts.holderScope,
			HostName:    opts.orrery,
			StateDir:    stateDir,
			ManagedDir:  agents.ManagedDir,
			Writer:      host.writer,
			Notifier:    enginehost.NewNotifier(enginehost.NotifierConfig{Route: router}),
			Store:       st,
			Logger:      logger,
			Metrics:     opts.metrics,
			CronWake:    host.cron.Wake, PutOffs: st, Panes: controllerPaneQuestions(opts, router, remotes),
			EventWake: host.callerEvents.Wake, Hosts: controllerHosts(opts, remotes, stateDir, childEnviron),
			LossJudge: enginehost.NewLossJudge(haiku), HostLoad: hostLoadOf(opts.orrery, remotes),
		})
		host.startBroker(ctx, hostName, st, logger)
		// host.pools is nil when the broker's restore failed, which leaves the gates no pools to run under. The node
		// checks are the first component the pass reaches, so they are given the one value every such component gets.
		host.newNodeChecks(st, stateDir, opts, childEnviron, host.passHostsOf(ctx, logger, hosts), hostName, logger)
		steps := host.newSteps(
			st, opts, stateDir, childEnviron, haiku, hostName, host.passHosts, placement, getenv,
			logger,
		)
		host.steps = steps
		acceptCheck := host.wireStage(st, steps, host.manager, getenv, hosts, hostName, remotes)
		host.wireStore(st)
		commands, stepCommands = host.manager, host.steps
		host.epics, host.steering, host.contracts, host.accounts, host.failures = st,
			epicSteering(host.manager, st, hosts, hostName), contractsOf(st, hosts, hostName, acceptCheck),
			&enginehost.Accounts{Store: st, Now: time.Now}, st
		host.designs = &enginehost.Designs{Store: st, Now: time.Now, Placement: placement}
		crons = enginehost.NewCronAnswers(enginehost.CronAnswersConfig{
			Store: st, Now: opts.cronNow, Changed: host.cron.Changed})
		host.startWriter(ctx)
		host.reconcile(ctx, logger, opts.holdReconcile, opts.flight, opts.flightNow)
		host.startCallerEvents(ctx)
		host.startCron(ctx)
		host.startEvidence(ctx, st, stateDir, opts, childEnviron, host.passHosts, logger)
		host.startWarden(ctx, st, host.steps, router, hostLoadOf(opts.orrery, remotes), getenv, logger)
		evidence = host.evidence
		host.resumeNodeChecks(ctx, logger)
		host.startFlow(
			ctx, st, router, opts.attentionTicks, opts.flowTicks, getenv,
			planner.NewResolver(os.Environ(), agents.ManagedDir, host.passHosts), stateDir,
			host.passHosts, hostName, rootListers(remotes), logger, opts.owned,
		)
		host.wakeOnTake(ctx, opts, st, logger)
		host.startSummaries(ctx, st, haiku, logger)
		host.startTitles(ctx, st, haiku, logger)
		host.startTurnEnded(ctx, st, haiku, opts.models, logger)
		host.startReports(ctx, st, haiku, logger)
		host.startDue(ctx, st, opts.dueNow, getenv, logger)
		host.startIdle(ctx)
		// Every loop above is started, so a failed watcher start shuts down what shutdown stops.
		if err := host.startLimitWatchers(ctx, st, opts, router, hostName, getenv, logger); err != nil {
			return nil, host.abortStart(err)
		}
	}
	cfg := host.serveConfig(
		commands, stepCommands, evidence, notices, crons, hostName, hosts, placement,
		serveOpts(opts, st, logger))
	cfg.Roots = rootListers(remotes)
	return host.listenSessions(ctx, opts, st, cfg, getenv, logger)
}

// hostLoadOf returns the HostLoad of the manager whose controller is named own. The controller's own host reads its
// load from its proc filesystem (hostload.Local), and each remote host reads its load from its newest health, through its
// fleethost.Host's Load. A host that is neither is an error.
func hostLoadOf(own string, remotes map[string]*fleethost.Host) func(context.Context, string) (node.Load, error) {
	return func(ctx context.Context, host string) (node.Load, error) {
		if host == own {
			return hostload.Local()
		}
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
	if err := h.startRelay(ctx, opts, st, cfg, getenv, logger); err != nil {
		h.shutdown()
		return errors.Join(err, ln.Close())
	}
	var serveCtx context.Context
	serveCtx, h.stopServe = context.WithCancel(ctx)
	go func() {
		h.serveDone <- enginehost.ServeWith(serveCtx, ln, cfg)
	}()
	return nil
}

// relayUnusedMessage is the message of the log line that says --relay-listen opens nothing.
const relayUnusedMessage = "--relay-listen is unused"

// startRelay opens the relay of the hosts.toml agents on opts.relayListen and serves it in the background until the
// session service stops, with cfg's services but Hosts as its handler, and st, when it is not nil, as the store that
// names each session's host. The relay admits connections by opts.relayWhoIs, or node.Tailnet() when that is nil, and
// admits each call by the fleet secret that opts.fleetSecret's file holds. With the flag unset it does nothing. With no
// hosts file, or one that lists no host, it opens nothing and logs that the flag is unused. A hosts file that does not
// load is an error, and so is a relay that opens with no fleet secret: an unset --fleet-secret or a file that
// node.ReadSecret refuses. A relay that fails to open is an error too, which names its address.
func (h *sessionHost) startRelay(
	ctx context.Context,
	opts options,
	st *store.Store,
	cfg enginehost.ServeConfig,
	getenv func(string) string,
	logger *slog.Logger,
) error {
	if opts.relayListen == "" {
		return nil
	}
	file, err := loadHostsFile(getenv)
	if err != nil {
		return fmt.Errorf("relay hosts: %w", err)
	}
	if len(file.Hosts) == 0 {
		logger.WarnContext(ctx, relayUnusedMessage, "addr", opts.relayListen, "reason", "hosts.toml lists no host")
		return nil
	}
	if opts.fleetSecret == "" {
		return errors.New("relay listener: --relay-listen needs --fleet-secret, the file that holds the fleet secret")
	}
	secret, err := node.ReadSecret(opts.fleetSecret)
	if err != nil {
		return fmt.Errorf("relay listener: --fleet-secret: %w", err)
	}
	whoIs := opts.relayWhoIs
	if whoIs == nil {
		whoIs = node.Tailnet()
	}
	config := hostrelay.Config{
		Address: opts.relayListen,
		Hosts:   file.Hosts,
		WhoIs:   whoIs,
		Handler: drainingRelay(enginehost.NewRelayHandler(cfg), &h.relayDraining),
		Secret:  secret,
		Logger:  logger,
	}
	// A nil store must stay a nil interface, since a nil *store.Store would name every session's host as none.
	if st != nil {
		config.Sessions = st
	}
	relay, err := hostrelay.Listen(ctx, config)
	if err != nil {
		return fmt.Errorf("relay listener: %w", err)
	}
	// The relay outlives ctx, which a signal ends: stop ends it once the shutdown's phases are done, so the hosts can still
	// answer the host work those phases send them (see stop).
	relayCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.stopRelay = cancel
	h.relayDone = make(chan error, 1)
	go func() { h.relayDone <- relay.Serve(relayCtx) }()
	return nil
}

// adoptSessionState returns sessionState's state directory and child environ, after st adopts hostName for the rows
// stored before hosts, so the sessions start with each epic and step naming its host. It returns the error either gives.
func adoptSessionState(
	ctx context.Context,
	st *store.Store,
	hostName string,
	getenv func(string) string,
	logger *slog.Logger,
) (string, []string, error) {
	stateDir, childEnviron, err := sessionState(ctx, getenv, logger)
	if err != nil {
		return "", nil, err
	}
	if err = st.AdoptHost(ctx, hostName); err != nil {
		return "", nil, fmt.Errorf("adopt host: %w", err)
	}
	return stateDir, childEnviron, nil
}

// serveConfig returns what the session socket serves: the services the host holds, and the given commands, evidence,
// notices and crons, with handlerOpts on each handler, and hostName as the controller's host, which each epic is stamped
// with and whose panes the socket's calls come from.
func (h *sessionHost) serveConfig(
	commands enginehost.Commands,
	steps enginehost.StepCommands,
	evidence enginehost.EvidenceCommands,
	notices enginehost.NoticeSource,
	crons enginehost.CronCommands,
	hostName string,
	hosts hostexec.Hosts,
	placement enginehost.HostPlacer,
	handlerOpts []connect.HandlerOption,
) enginehost.ServeConfig {
	cfg := enginehost.ServeConfig{
		Commands:   commands,
		Steps:      steps,
		Epics:      h.epics,
		Steering:   h.steering,
		Pools:      h.pools,
		Evidence:   evidence,
		Notices:    notices,
		Crons:      crons,
		Changes:    h.changes,
		Contracts:  h.contracts,
		Designs:    h.designs,
		Stage:      h.stage,
		Accounts:   h.accounts,
		Failures:   h.failures,
		PaneSends:  h.paneSends,
		Host:       hostName,
		CallerHost: hostName,
		Hosts:      hosts,
		Placement:  placement,
		Options:    handlerOpts,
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
// controller's host, which hosts resolves hostName to. An accept first asks acceptCheck of the contract.
func contractsOf(
	st *store.Store, hosts hostexec.Hosts, hostName string,
	acceptCheck func(context.Context, string, []string) (store.AcceptedOpen, error),
) *enginehost.Contracts {
	return &enginehost.Contracts{Store: st, Now: time.Now, Hosts: hosts, Host: hostName, AcceptCheck: acceptCheck}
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
// Done gates it resolves with getenv as the interpreter does, or a gate triage step, and then the build's verifier or
// orchestrator check, which reads the epic's tasks on the host that hosts resolves the epic to. An error from any of
// them is returned.
func readoptCheck(
	st *store.Store,
	resolve planner.Resolver,
	hosts hostexec.Hosts,
	getenv func(string) string,
) func(ctx context.Context, row store.StepRow) (func(value json.RawMessage) []string, error) {
	plan := planner.ReadoptCheck(st, resolve)
	integrate := interpret.ReadoptCheck(st, hosts, getenv)
	verify := build.ReadoptCheck(st, hosts)
	return func(ctx context.Context, row store.StepRow) (func(value json.RawMessage) []string, error) {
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

// startBroker builds the grants broker for hostName over st and restores the grants a previous run stored. A restore
// that succeeds makes the broker the host's pools. A restore that fails is logged and leaves the pools nil, so no Pools
// are served; the broker is still closed at shutdown, since its restore may have started member commands. The broker
// closes as soon as ctx ends: the signal that ends ctx also starts Serve's shutdown, whose Close after shutdownWait
// cancels each held Acquire, and an Acquire canceled while the broker is open ends its grant. The broker's warden wakes
// go to h.wardenWake, which holds them until startWarden sets the warden they reach.
func (h *sessionHost) startBroker(ctx context.Context, hostName string, st *store.Store, logger *slog.Logger) {
	h.broker = grants.NewBroker(grants.Config{
		Host:        hostName,
		Hosts:       h.grantHosts,
		Store:       st,
		Environ:     os.Environ(),
		Logger:      logger,
		HolderAlive: holderLives,
		Sample: func(ctx context.Context, host string) (grants.HostState, error) {
			if host == hostName {
				return hostload.LocalState()
			}
			remote, ok := h.fleetHosts[host]
			if !ok {
				return grants.HostState{}, fmt.Errorf("no agent for host %q", host)
			}
			return remote.HostState(ctx)
		},
		Expect: func(ctx context.Context, project string, kind grants.Kind, argv []string) (grants.Expectation, error) {
			cost, runUsec, measured, err := st.ExpectedGateCost(ctx, project, string(kind), argv)
			if err != nil {
				return grants.Expectation{}, fmt.Errorf("read expected cost: %w", err)
			}
			if !measured {
				return grants.Expectation{}, nil
			}
			return grants.Expectation{
				PeakBytes: cost.PeakBytes, CPUUsec: cost.CPUUsec, RunUsec: runUsec, Measured: true,
			}, nil
		},
		Wake: func(wake grants.WardenWake) { h.wardenWake.Wake(ctx, wake) },
	})
	context.AfterFunc(ctx, h.broker.Close)
	if err := h.broker.Restore(ctx); err != nil {
		logger.ErrorContext(ctx, "restore grants, serving without pools", "error", err)
		return
	}
	h.pools = h.broker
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

// holderLives reports whether the holder that serves the holder directory dir is running. A gate's grant names the
// orreryd that started it as its client, which ends with a SIGKILL, so the gate's holder is what keeps the grant a
// restarted broker restores until the gate exits. A holder holds its session lock for its whole life, from before it
// starts its child: its pids record is written only after the child starts, so a holder whose child has already run
// may have none yet. The test is a non-blocking flock on the lock file, which the holder's flock refuses. The file is
// opened, never created, so a directory with no lock file has no live holder, and a free lock means the holder has
// ended: the kernel frees a flock when its process dies.
func holderLives(dir string) bool {
	lock, err := os.OpenFile(filepath.Join(dir, holder.LockName), os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	return errors.Is(err, syscall.EWOULDBLOCK)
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

// stop stops the broker, sets the relay draining, stops serving the session socket, shuts the sessions down, and then
// stops the relay when one listens. Serve's shutdown closes the connections of the Acquire calls still blocked, and an
// Acquire whose context ends would end its grant, so the broker closes first. The relay's calls reach the same services
// as the session socket, so it drains before the socket stops: from then on it refuses every call but the hosts' own,
// and no host starts new work. Those calls stay served through the shutdown, since the steps, captures, gates and
// sessions that end in it do their last work on their hosts, removing a worktree or stopping a holder, and a host
// reaches orreryd only through the relay. It returns the errors the relay and the session service ended with, if any.
func (h *sessionHost) stop() error {
	h.phase("broker", h.stopBroker)
	h.relayDraining.Store(true)
	var serveErr error
	h.phase("session socket", func() {
		h.stopServe()
		serveErr = <-h.serveDone
	})
	h.shutdown()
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

// sessionState returns the state directory getenv names and the environment of every child a holder runs: sessions,
// steps and gates alike build with Gradle daemonless (enginehost.GradleEnviron), since a holder's scope is stopped when
// the holder ends, which would end a daemon another step's build runs in, and with the machine's own Gradle settings
// from the orrery config directory (enginehost.MachineGradleDir).
func sessionState(ctx context.Context, getenv func(string) string, logger *slog.Logger) (string, []string, error) {
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		return "", nil, fmt.Errorf("step worktrees: %w", err)
	}
	environ, err := enginehost.GradleEnviron(
		ctx, hostexec.NewLocal(), os.Environ(), stateDir, enginehost.UserGradleHome(os.Getenv),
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
	logger *slog.Logger,
) {
	h.gatherers = enginehost.NewGatherers(enginehost.GatherersConfig{
		Store:    st,
		Steps:    h.steps,
		Deliver:  h.steps.DeliverChildEnd,
		Hosts:    hosts,
		Getenv:   os.Getenv,
		Logger:   logger,
		Worktree: h.gathererWorktree,
	})
	h.evidence = enginehost.NewEvidence(enginehost.EvidenceConfig{
		Store:     st,
		Steps:     h.steps,
		Hosts:     hosts,
		StateDir:  stateDir,
		Logger:    logger,
		Briefs:    st,
		Gatherers: h.gatherers,
	})
	// The capture runner is built before the evidence runs resume, since a resumed run may wake a gatherer, and that gatherer's
	// runners run their state argvs in the capture runner's worktrees.
	h.buildCaptures(st, stateDir, opts, environ, hosts, logger)
	if err := h.evidence.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume evidence runs, serving anyway", "error", err)
	}
	h.resumeCaptures(ctx, logger)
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
// settles its briefs through the evidence runner, then is delivered to the step that asked for it through the steps'
// DeliverChildEnd. Its captures run on the hosts of their epics, which hosts resolves. It is published to the gatherers as soon
// as it is built.
func (h *sessionHost) buildCaptures(
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	logger *slog.Logger,
) {
	h.captures = enginehost.NewCaptures(enginehost.CapturesConfig{
		Store:        st,
		Steps:        h.steps,
		Briefs:       h.evidence,
		Deliver:      h.steps.DeliverChildEnd,
		Hosts:        hosts,
		Pools:        h.pools,
		Environ:      environ,
		StateDir:     stateDir,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		Logger:       logger,
	})
	h.captureWorktrees.Store(h.captures)
}

// startWarden builds the warden over the grants broker, the captures, the gatherers, steps and st, with hostLoad reading the
// load of each host and getenv the environment its role file is read from. Its owner is router, so each tell routes one
// notice (see wardenOwner). It takes up the warden steps a previous run left (see Warden.Resume), a failure to do so is
// logged and serving goes on, and then the broker's wakes that waited reach it (see wardenWakeRelay). The warden is built
// after the captures and gatherers resume, so each step it starts finds them running, and Close ends it at shutdown.
func (h *sessionHost) startWarden(
	ctx context.Context,
	st *store.Store,
	steps enginehost.EvidenceSteps,
	router enginehost.Router,
	hostLoad func(context.Context, string) (node.Load, error),
	getenv func(string) string,
	logger *slog.Logger,
) {
	h.warden = enginehost.NewWarden(enginehost.WardenConfig{
		Broker:    h.broker,
		Captures:  h.captures,
		Gatherers: h.gatherers,
		Owner:     wardenOwner{router: router},
		Steps:     steps,
		Store:     st,
		HostLoad:  hostLoad,
		Getenv:    getenv,
		Logger:    logger,
	})
	if err := h.warden.Resume(ctx); err != nil {
		logger.ErrorContext(ctx, "resume warden steps, serving anyway", "error", err)
	}
	h.wardenWake.set(ctx, h.warden)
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
// (readoptGate) back, and every judged return reads the gatherer's judge bar (enginehost.GathererJudgeBar). Steps run on
// hostName, the controller's own, unless an epic, a start or placement names another, which hosts resolves; getenv
// resolves the Done gates a re-adopted integrator step's check reads. Each stored end or hold wakes h's caller events
// and its step's epic.
func (h *sessionHost) newSteps(
	st *store.Store,
	opts options,
	stateDir string,
	environ []string,
	haiku *enginehost.Haiku,
	hostName string,
	hosts hostexec.Hosts,
	placement *enginehost.Placement,
	getenv func(string) string,
	logger *slog.Logger,
) *enginehost.Steps {
	// The triage starts its steps through the Steps, which is configured with it, so it is given them once they exist.
	triage := interpret.NewStepGateTriage(st, hosts, getenv)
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
		ReadoptCheck: readoptCheck(st, planner.NewResolver(os.Environ(), agents.ManagedDir, hosts), hosts, getenv),
		ReadoptGate:  readoptGate(st),
		JudgeBar:     enginehost.GathererJudgeBar(st),
		Escalation:   build.WatchEscalation(st),
		Stored:       h.storedWake, EpicWake: h.stepEpicWake, Checks: h.checks,
		Upkeep:     st,
		GateTriage: triage,
		Host:       hostName, Hosts: hosts, Placement: placement,
	})
	triage.SetSteps(steps)
	return steps
}

// newNodeChecks builds the node checks runner over st and the pools, with its check worktrees under stateDir and its
// gates under stateDir/gates. Its gates run in environ, under the holder scope and its memory cap that opts name, and
// the systemd-run of the holder scope runs each test run in its sandbox. Its
// checks run on the hosts of their epics or steps, which hosts resolves, and a check on the controller runs on
// hostName, the controller's own. It takes up no check: resumeNodeChecks does, once the steps are reconciled. The steps
// are built over it, so an agent gate step runs its test runs on it.
func (h *sessionHost) newNodeChecks(
	st *store.Store,
	stateDir string,
	opts options,
	environ []string,
	hosts hostexec.Hosts,
	hostName string,
	logger *slog.Logger,
) {
	h.checks = enginehost.NewNodeChecks(enginehost.NodeChecksConfig{
		Store:        st,
		Hosts:        hosts,
		Controller:   hostName,
		Sandbox:      opts.holderScope,
		Pools:        h.pools,
		Environ:      environ,
		StateDir:     stateDir,
		GateStateDir: filepath.Join(stateDir, "gates"),
		GateScope:    opts.holderScope,
		Logger:       logger,
	})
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
// environment through getenv. With a
// router, the attention loop runs under the same context and routes the epics that need their owner through it,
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
	stateDir string,
	hosts hostexec.Hosts,
	controller string,
	roots map[string]hostrepo.RootLister,
	logger *slog.Logger,
	owned *ownedRelay,
) {
	plannerRun := planner.New(planner.Config{
		Store:      st,
		Steps:      h.steps,
		Agent:      func() (string, error) { return roles.Agent(getenv, "planner") },
		Logger:     logger,
		Resolve:    resolve,
		OriginHead: enginehost.FetchOriginHead,
	})
	// The build wakes the flow through the relay when a task's free rerun has waited out its wait: the relay hands the
	// wake to the interpreter, which subscribeFlowWake below sets it to.
	buildRun := build.New(build.Config{
		Store:    st,
		Steps:    h.steps,
		Evidence: h.evidence,
		Checks:   h.checks,
		Getenv:   getenv,
		StateDir: stateDir,
		Hosts:    hosts,
		Logger:   logger,
		Wake:     h.flowWake.Wake,
	})
	var flowCtx context.Context
	flowCtx, h.stopFlow = context.WithCancel(ctx)
	ticks, passed := flowSeam(flowCtx, flowTicks, logger)
	flow := interpret.New(interpret.Config{
		Store:      st,
		Planner:    plannerRun,
		Builder:    buildRun,
		Checks:     h.checks,
		Evidence:   h.evidence,
		Steps:      h.steps,
		Reviewers:  interpret.NewEpicReviewers(),
		Ending:     st,
		StateDir:   stateDir,
		Hosts:      hosts,
		Controller: controller,
		WaitRefs:   interpret.NewRefReader(hosts, roots),
		Getenv:     getenv,
		Logger:     logger,
		Ticks:      ticks,
		Passed:     passed,
	})
	if owned != nil {
		owned.set(flow.SettleOwned)
	}
	h.subscribeFlowWake(st, flow.Wake)
	go func() {
		flow.Run(flowCtx)
		// Run cancels the drives it leaves under way when the flow stops, and each ends once its work returns, so the flow is
		// done only when its drives have ended: the store closes after flowDone.
		flow.WaitDrives()
		close(h.flowDone)
	}()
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

// wakeOnTake wakes the flow for the epics stored on a host each time that host becomes ready to take work: when its Take
// opens while it is not behind, or when its heartbeat moves it to the controller's protocol. So work a pass left for a host
// that could take none, as a host op that failed while the host was offline or behind, is taken up again once the host can
// take work. It does nothing when opts.fleet has no Keeper that takes the hook. A failure to list the epics is logged, and
// that wake is skipped.
func (h *sessionHost) wakeOnTake(ctx context.Context, opts options, st *store.Store, logger *slog.Logger) {
	if opts.fleet == nil {
		return
	}
	keeper, ok := opts.fleet.Keeper.(readyHooks)
	if !ok {
		return
	}
	keeper.OnReady(func(name string) {
		epics, err := st.Epics(ctx)
		if err != nil {
			logger.WarnContext(ctx, "list epics to wake for a host's take", "host", name, "err", err)
			return
		}
		h.flowWake.Wake(epicsOnHost(epics, name))
	})
}

// epicsOnHost returns the ids of epics whose stored host is name, in their order.
func epicsOnHost(epics []store.EpicRow, name string) []string {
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

// wireStage sets the Stage service of h to the service over st, steps and sessions, which reads getenv, and returns the
// service's AcceptCheck, which an accept of a contract asks before it accepts the contract. sessions starts the session
// that continues a design's conversation. hosts resolves the host names a design runs its steps on, controller is the
// name of the controller's host, and remotes holds each remote host, whose roots hold the checkouts a design's steps run
// in.
func (h *sessionHost) wireStage(
	st *store.Store, steps *enginehost.Steps, sessions stage.SessionStarter, getenv func(string) string,
	hosts hostexec.Hosts, controller string, remotes map[string]*fleethost.Host,
) func(context.Context, string, []string) (store.AcceptedOpen, error) {
	service := stage.NewService(stage.Config{
		Store: st, Steps: steps, Sessions: sessions, Now: time.Now, Getenv: getenv,
		Hosts: hosts, Controller: controller, Roots: rootListers(remotes),
	})
	h.stage = service
	return service.AcceptCheck
}

// wireStore points st's engine liveness at the manager, and makes h.changes the change feed that st's session-events
// hook publishes each event write to, for the Changes service to relay.
func (h *sessionHost) wireStore(st *store.Store) {
	st.SetEngineLive(h.manager.Live)
	h.changes = enginehost.NewChangeFeed()
	st.OnSessionEvents(h.changes.Publish)
	h.paneSends = st
}

// subscribeFlowWake makes wake the flow's wake: the relay the steps and the manager hand epics to, and the store's
// epics-changed hook, which calls it on each write that moves an epic and then wakes the due pass. The due pass wakes on
// an epic write too, since a limit's due row for an epic is stored with the epic's pause, which moves its revision.
func (h *sessionHost) subscribeFlowWake(st *store.Store, wake func(epics []string)) {
	h.flowWake.set(wake)
	st.OnEpicsChanged(func(epics []string) {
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

// clearStoreHooks clears the epics-changed and session-events hooks of st, so no write after it calls them. A nil st
// has no hooks.
func clearStoreHooks(st *store.Store) {
	if st == nil {
		return
	}
	st.OnEpicsChanged(nil)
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
	logger *slog.Logger,
) {
	h.grantHosts = grantHosts(remotes)
	h.fleetHosts = remotes
	opts.paneAgents = paneWaiters(remotes)
	h.newCallerEvents(st, opts, logger)
}

// storedWake is the Steps engine's stored wake. A hold or resume that the Steps engine stores calls it, so the caller
// events and the due pass each check at once (see stepStored). Each Wake call returns without blocking.
func (h *sessionHost) storedWake() {
	h.stepStored()
}

// newCallerEvents builds the caller-event delivery over st as h.callerEvents. Its wake is the trigger of every caller
// event: the manager's EventWake, the steps' Stored, the store's OnCallerEvent, and the pane observer. The passes send
// through one CallerSender: a headless caller gets its event as a prompt through the manager, a pane caller gets it
// through the pane of its host (see enginehost.HostPaneWake): this machine's pane through cli.WakePane, a remote host's
// through its agent in opts.paneAgents. A step caller gets the end of its step as a prompt while that step is open (see
// Steps.DeliverChildEnd), or is only marked when the step has ended. Neither depends on a router, since a caller event
// goes to its caller alone. The sender's Deliver and DeliverStep read h.manager and h.steps when they send, which is after
// startSessions has set them. When opts.callerEventPassed is not nil, it is called after each pass returns, and
// opts.callerEventTimer and opts.callerWakePane replace the retry timer and cli.WakePane.
func (h *sessionHost) newCallerEvents(st *store.Store, opts options, logger *slog.Logger) {
	local := opts.callerWakePane
	if local == nil {
		local = cli.WakePane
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
		enginehost.NewStepCallerEvents(enginehost.StepCallerEventsConfig{Store: st, Sender: sender}),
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

// callerWakeOnDone returns the daemon observer that calls the caller-event wake held in wake when a transition is to
// done: a pane caller's applied state becoming done may let the event its pane held go. It does nothing while wake
// holds no function. The wake does not block, so the observer returns at once.
func callerWakeOnDone(wake *atomic.Pointer[func()]) daemon.Observer {
	return func(transition daemon.Transition) {
		if transition.To != protocol.StateDone {
			return
		}
		if fn := wake.Load(); fn != nil {
			(*fn)()
		}
	}
}

// publishCallerWake stores the caller-event wake of host in holder, which callerWakeOnDone calls. A nil host, or one
// that runs no caller-event delivery, stores nothing.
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

// newWriter builds the host's writer over st, which stores the events of the sessions and steps, as h.writer.
func (h *sessionHost) newWriter(opts options, st *store.Store, logger *slog.Logger) {
	h.writer = enginehost.NewWriter(enginehost.WriterConfig{
		Applier: st, Logger: logger, Metrics: opts.metrics,
	})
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

// shutdown stops the broker, stops the idle check, stops the flow and waits for it to return, which waits for the
// planner's turns, and waits for the attention loop, the due pass, the limit prober when one runs, the cron fires, the
// epic summaries, the session titles, the session headlines, the session closures and the
// epic reports to return, stops the caller-event delivery and waits for it to return, closes the warden and waits for its
// drives, closes the captures and waits for their drives, closes the node checks, the evidence runner and the gatherers
// and waits for their drives, ends every step loop, stops every live session, and ends the writer after its last flush. The notices the sessions started are
// waited on in serve. Without a broker, manager and writer it does nothing.
func (h *sessionHost) shutdown() {
	h.stopBroker()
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
		h.phase("captures", h.captures.Close)
		h.phase("steps", h.steps.Close)
		h.phase("sessions", h.manager.Close)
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

// attachStore attaches st to the mirror and to notices, which keep each key's last push in it. When the store opened,
// it also attaches st to the router, which stores the notices already pending and restores the ones a previous
// orreryd left. The router comes second, so a push it resends at its Attach has its time stored. With no store,
// notices gets an untyped nil, so it keeps no rows. serve calls it before the sessions start, so a reconciled
// session's notice is newer than any it restores.
func attachStore(
	ctx context.Context,
	st *store.Store,
	mirror *daemon.Mirror,
	notices *notice.Notices,
	router *route.Router,
) {
	mirror.Attach(st)
	if st == nil {
		notices.Attach(ctx, nil)
		return
	}
	notices.Attach(ctx, st)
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

// hasSubscription returns the router's Subscribed: whether the push store lists at least one subscription.
func hasSubscription(store *push.Store) func() (bool, error) {
	return func() (bool, error) {
		subs, err := store.List()
		if err != nil {
			return false, fmt.Errorf("list push subscriptions: %w", err)
		}
		return len(subs) > 0, nil
	}
}

// relay turns each state change into summary requests and notifications. Its observe method runs under the
// daemon's lock, so it starts work and returns without waiting on HTTP. On SessionEnd it waits on tmux for the
// summarizer to forget the pane, so no run started before SessionEnd writes after the pane's next session begins.
type relay struct {
	claude      string
	models      map[string]string
	home        string
	logger      *slog.Logger
	router      *route.Router    // routes the waiting and done notices to the desk and the phone
	judge       *donejudge.Judge // decides whether a plain done needs the user before it routes
	reads       *readTimes       // each pane's newest read report
	mirror      *daemon.Mirror   // syncs the pane each summary is written to; nil skips the sync
	webhook     *alerts.Webhook  // the POST /alerts intake that routes to router; nil without --metrics-listen
	summarizers map[tmuxctl.Server]*summary.Summarizer
	views       *doneViews       // each done's viewing check, handed from observe to the autoseen observer
	now         func() time.Time // the clock the viewing checks read; nil reads time.Now

	orrery   string                       // the controller's one name, the host of each pane notice's key
	closures *closurejudge.Judge          // decides whether a done pane's conversation is closed
	paneKeys paneKeyReader                // reads a pane's id and change time for its closure check; nil reads tmux
	verdicts atomic.Pointer[verdictStore] // stores the closure verdicts, once the store opens
	closing  sync.WaitGroup               // the closure checks, which wait returns after
	// hostFiles resolves each remote host's name to its file ops, which a remote pane's transcript, context stamp and
	// closure check read through (see remoteFiles).
	hostFiles remoteFiles
	// panes reads each remote host's newest snapshot of a pane, which a remote pane's notice text and rebuild read. It is
	// set once the Keeper is attached; nil reads the snapshot the event carried instead (see remotePanes).
	panes remotePanes
	// owned hands the Results that settle a drive's Work to the flow (see ownedRelay). startFlow sets it.
	owned ownedRelay
}

// clock returns the time the relay's viewing checks compare the tmux clients' input with: r.now's, or time.Now's when
// r.now is nil.
func (r *relay) clock() time.Time {
	if r.now == nil {
		return time.Now()
	}
	return r.now()
}

// viewTimeout bounds the viewing check of one done transition, which runs on the daemon's observer path.
const viewTimeout = 2 * time.Second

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

// viewer is the autoseen observer's Viewer: the done view the relay's observer kept for pane, or a fresh check when it
// kept none.
func (r *relay) viewer(ctx context.Context, client *tmuxctl.Client, pane string, now time.Time) (bool, error) {
	if view, ok := r.views.take(notice.Key{Pane: pane, Host: r.orrery}); ok {
		return view.viewing, view.err
	}
	viewing, err := autoseen.Viewing(ctx, client, pane, now)
	if err != nil {
		return false, fmt.Errorf("pane viewing: %w", err)
	}
	return viewing, nil
}

// viewDone checks whether a client of the transition's tmux server shows its pane with recent input, under
// viewTimeout.
func (r *relay) viewDone(ctx context.Context, transition daemon.Transition) doneView {
	client, err := tmuxClient(transition.Server)
	if err != nil {
		return doneView{err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, viewTimeout)
	defer cancel()
	viewing, err := autoseen.Viewing(ctx, client, transition.PaneID, r.clock())
	if err != nil {
		return doneView{err: fmt.Errorf("pane viewing: %w", err)}
	}
	return doneView{viewing: viewing}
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

// hookSeen returns the Seen callback of the hook socket. A hook frame names a pane alone, and each hook runs on this
// controller's own tmux, so the report is keyed with orrery, the controller's host, and never with another host's pane.
func hookSeen(ctx context.Context, router *route.Router, orrery string) func(daemon.SeenReport) {
	return func(report daemon.SeenReport) {
		router.Seen(ctx, notice.Key{Pane: report.PaneID, Host: orrery}, report.Seen)
	}
}

// hookRead returns the Read callback of the hook socket, which keys each read time with orrery, as hookSeen does.
func hookRead(reads *readTimes, orrery string) func(daemon.ReadReport) {
	return func(report daemon.ReadReport) {
		reads.note(notice.Key{Pane: report.PaneID, Host: orrery}, report.Read)
	}
}

// observe requests a summary for a pane that starts working or finishes, hands the notice for a pane that waits for
// input or finishes to the router, and otherwise tells the router the pane changed. A session's end also forgets the
// pane's summary and read time. A transition to done starts the pane's closure check.
func (r *relay) observe(ctx context.Context, transition daemon.Transition) {
	if transition.To == "" {
		r.forget(ctx, transition)
		r.reads.forget(notice.Key{Pane: transition.PaneID, Host: r.orrery})
	}
	r.checkClosure(ctx, transition)
	var summarized <-chan struct{}
	if transition.To == protocol.StateWorking || transition.To == protocol.StateDone {
		summarized = r.summarize(ctx, transition)
	}
	var view *doneView
	if transition.To == protocol.StateDone {
		checked := r.viewDone(ctx, transition)
		r.views.put(notice.Key{Pane: transition.PaneID, Host: r.orrery}, checked)
		view = &checked
	}
	if transition.To == protocol.StateWaiting || transition.To == protocol.StateDone {
		r.notify(ctx, transition, summarized, view)
		return
	}
	r.router.Changed(notice.Key{Pane: transition.PaneID, Host: r.orrery})
}

// forget ends the pane's session on the summarizer for its tmux server. The summarizer drops the pane's waiting
// request and unsets its summary and label, and a run already in flight writes nothing once it finishes.
func (r *relay) forget(ctx context.Context, transition daemon.Transition) {
	summarizer, err := r.summarizerFor(transition.Server)
	if err != nil {
		r.logger.ErrorContext(ctx, "create summarizer", "pane", transition.PaneID, "error", err)
		return
	}
	summarizer.Forget(transition.PaneID)
}

// summarize requests the summary for the transition's pane. A working request is a periodic refresh; a done
// request is the Stop run and carries the last assistant message. It returns the channel that closes once the request
// has settled (see summary.Summarizer.Request), or nil when no request was made.
func (r *relay) summarize(ctx context.Context, transition daemon.Transition) <-chan struct{} {
	summarizer, err := r.summarizerFor(transition.Server)
	if err != nil {
		r.logger.ErrorContext(ctx, "create summarizer", "error", err)
		return nil
	}
	req := summary.Request{
		PaneID:         transition.PaneID,
		BaseURL:        transition.BaseURL,
		Dir:            r.paneDir(ctx, transition),
		TranscriptPath: transition.Transcript,
	}
	if transition.To == protocol.StateDone {
		req.Stop = true
		req.LastAssistantMessage = transition.LastMessage
	}
	return summarizer.Request(ctx, req)
}

// summarizerFor returns the summarizer for the tmux server, creating it on first use.
func (r *relay) summarizerFor(server tmuxctl.Server) (*summary.Summarizer, error) {
	if s, ok := r.summarizers[server]; ok {
		return s, nil
	}
	client, err := tmuxctl.New(server)
	if err != nil {
		return nil, fmt.Errorf("tmux server: %w", err)
	}
	var onWrite func(ctx context.Context, pane string)
	if r.mirror != nil {
		onWrite = func(ctx context.Context, pane string) { r.mirror.SyncPane(ctx, server, pane) }
	}
	summarizer, err := summary.New(summary.Config{
		Claude: r.claude, Models: r.models, Home: r.home, Tmux: client, Logger: r.logger, OnWrite: onWrite,
	})
	if err != nil {
		return nil, fmt.Errorf("summarizer: %w", err)
	}
	r.summarizers[server] = summarizer
	return summarizer, nil
}

// paneText is the text a notification carries, as stored on its pane, and the pane's session and window index.
type paneText struct {
	summary, label, question string
	session                  string
	window                   int
}

// readPaneText returns the summary, label and question options of pane, and its session name and window index, in one
// tmux invocation.
func readPaneText(ctx context.Context, client *tmuxctl.Client, pane string) (paneText, error) {
	values, err := client.PaneValues(ctx, pane,
		protocol.OptionSummary, protocol.OptionLabel, protocol.OptionQuestion, "session_name", "window_index")
	if err != nil {
		return paneText{}, fmt.Errorf("read pane %s: %w", pane, err)
	}
	window, err := strconv.Atoi(values[4])
	if err != nil {
		return paneText{}, fmt.Errorf("window index %q: %w", values[4], err)
	}
	return paneText{summary: values[0], label: values[1], question: values[2], session: values[3], window: window}, nil
}

// notify hands the transition's notice to the router, with view as its first watching check when it is not nil. A
// notice whose state push.Wanted does not want is silent. Any other done is judged before it routes. A hook whose facts
// do not decode still routes, and the daemon logs its decode error. A notice that routes keeps its transition as its
// source, so a restart can resume it; a silent one never pends, so it needs none.
func (r *relay) notify(ctx context.Context, transition daemon.Transition, summarized <-chan struct{}, view *doneView) {
	incoming := r.paneNotice(transition, summarized, view)
	if incoming.Silent == "" {
		if data, err := encodePaneSource(transition); err != nil {
			r.logger.ErrorContext(ctx, "encode pane notice", "pane", transition.PaneID, "error", err)
		} else {
			incoming.Source = route.Source{Kind: paneSourceKind, Data: data}
		}
	}
	r.router.Notify(ctx, incoming)
}

// newDoneJudge returns the judge of done notices, which asks claude for each verdict under the per-context models.
func newDoneJudge(claude string, models map[string]string) *donejudge.Judge {
	return donejudge.New(enginehost.NewHaiku(enginehost.HaikuConfig{Claude: claude, Environ: os.Environ()}), models)
}

// serveRouteInputs is what serve gives routeConfig besides the viewing tracker.
type serveRouteInputs struct {
	Host       string
	JudgeDelay time.Duration
	Now        func() time.Time
	After      func(d time.Duration, f func()) (stop func() bool)
	Desk       route.DeskSink
	Phone      route.PhoneSink
	Pages      route.PageSink
	Subscribed func() (bool, error)
	Log        route.Recorder
	Logger     *slog.Logger
}

// routeConfig returns the route.Config that serve builds its router from. Its Viewing check is viewing.viewed, so a
// notice whose key the page views is held. serve and the viewing tests both build the router through it.
func routeConfig(in serveRouteInputs, viewing *viewTracker) route.Config {
	return route.Config{
		Host:       in.Host,
		Now:        in.Now,
		After:      in.After,
		JudgeDelay: in.JudgeDelay,
		Desk:       in.Desk,
		Phone:      in.Phone,
		Pages:      in.Pages,
		Viewing:    viewing.viewed,
		Subscribed: in.Subscribed,
		Log:        in.Log,
		Logger:     in.Logger,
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

// judgeDone returns the Judge of a done transition: the verdict on the Stop hook's last assistant message. The call
// runs against the URL and env of the context stamp in effect for the transition's cwd under the relay's home, or else
// against the transition's base URL, as the summarizer does, with the pane's directory named in that URL. A stamp that
// cannot be read fails the judge without a call.
func (r *relay) judgeDone(transition daemon.Transition) func(context.Context) (route.Verdict, error) {
	return r.judgeOn(transition, stamp.OSFiles{}, func(ctx context.Context) string {
		return r.paneDir(ctx, transition)
	})
}

// judgeOn returns the Judge of a done transition as judgeDone does, reading the context stamp through files, the file
// system of the transition's pane, and naming the directory dir returns.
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

// paneDir returns the directory of transition's pane: the cwd its update carried, or else the cwd the pane stores, which
// an update with no cwd leaves in place. It returns "" when neither is known, and logs a read that fails.
func (r *relay) paneDir(ctx context.Context, transition daemon.Transition) string {
	if transition.Cwd != "" {
		return transition.Cwd
	}
	client, err := tmuxClient(transition.Server)
	if err != nil {
		r.logger.ErrorContext(ctx, "read pane directory", "pane", transition.PaneID, "error", err)
		return ""
	}
	dir, _, err := client.PaneOption(ctx, transition.PaneID, protocol.OptionCwd)
	if err != nil {
		r.logger.ErrorContext(ctx, "read pane directory", "pane", transition.PaneID, "error", err)
		return ""
	}
	return dir
}

// watching reports whether the transition's pane is watched: a read report named it within readWindow, or a client of
// its tmux server shows it with recent input.
func (r *relay) watching(ctx context.Context, transition daemon.Transition) (bool, error) {
	now := r.clock()
	if r.reads.recent(notice.Key{Pane: transition.PaneID, Host: r.orrery}, now) {
		return true, nil
	}
	client, err := tmuxClient(transition.Server)
	if err != nil {
		return false, err
	}
	viewing, err := autoseen.Viewing(ctx, client, transition.PaneID, now)
	if err != nil {
		return false, fmt.Errorf("pane viewing: %w", err)
	}
	return viewing, nil
}

// deskNotice builds the desk notice for the transition. Its body is the question when the pane waits and the summary
// when it is done, and its title names the project, session and window.
func (r *relay) deskNotice(ctx context.Context, transition daemon.Transition) (deskstream.Notice, error) {
	client, err := tmuxClient(transition.Server)
	if err != nil {
		return deskstream.Notice{}, err
	}
	text, err := readPaneText(ctx, client, transition.PaneID)
	if err != nil {
		return deskstream.Notice{}, fmt.Errorf("read notification text: %w", err)
	}
	body, fallback := text.question, waitingBody
	if transition.To == protocol.StateDone {
		body, fallback = text.summary, doneBody
	}
	if body == "" {
		body = fallback
	}
	return deskstream.Notice{
		State: string(transition.To),
		Title: deskstream.PaneTitle(filepath.Base(transition.Cwd), text.session, text.window),
		Body:  body,
	}, nil
}

// pushNotification reads the pane's stored text from its tmux server and returns the Web Push notification for the
// transition. Notices sets the host, pane, session and time.
func (r *relay) pushNotification(ctx context.Context, transition daemon.Transition) (push.Notification, error) {
	client, err := tmuxClient(transition.Server)
	if err != nil {
		return push.Notification{}, err
	}
	text, err := readPaneText(ctx, client, transition.PaneID)
	if err != nil {
		return push.Notification{}, fmt.Errorf("read notification text: %w", err)
	}
	return paneNotification(transition, text), nil
}

// wait returns once every summary run and closure check has finished. It runs after Serve returns, so no observer can
// start more work.
func (r *relay) wait() {
	for _, summarizer := range r.summarizers {
		summarizer.Wait()
	}
	r.closing.Wait()
}

// controllerHosts returns the hosts the Manager runs sessions on, by orrery name: each remote host, and the controller's
// own host under opts.orrery, a holderhost.Local over stateDir that holds its sessions' holders as the Manager's own
// Local did. The work cutover replaces that Local.
func controllerHosts(
	opts options, remotes map[string]*fleethost.Host, stateDir string, environ []string,
) map[string]holderhost.Host {
	hosts := holderHosts(remotes)
	hosts[opts.orrery] = holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    opts.sessionShell,
		Claude:   opts.claude,
		Environ:  environ,
		StateDir: stateDir,
		Scope:    opts.holderScope,
		CronHook: true,
	})
	return hosts
}
