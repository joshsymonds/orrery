package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/autoseen"
	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/conversation"
	"github.com/joshsymonds/orrery/internal/daemon"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostload"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hoststatus"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/panehost"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// nodeClaude is the claude binary that the agent's sessions and summaries run, as orreryd's --claude default names it.
const nodeClaude = "claude"

// buildCommitFile is where a build of orrery records the commit it was built from, under the build's output: one line,
// the full commit id, or an empty file for a build from a tree with no commit. flake.nix writes it, and a deploy command
// reads it two directories above a unit's exe, so a running binary names the commit it holds.
const buildCommitFile = "share/orrery/commit"

// reportTimeout bounds one report's call to the controller, which goes through sessions.sock: a seen, read or input
// report.
const reportTimeout = 10 * time.Second

// nodeConfig is the command line of orrery node, as parseNode reads it, with the seams that tests set. Production
// leaves every seam zero.
type nodeConfig struct {
	// Private installation ports, independent of node credentials.
	fixed        *fixedServices
	installation *fleetinstall.WorkerInstallation
	worker       workerHost
	server       tmuxctl.Server
	controller   string
	relay        string
	secretFile   string
	// sessionSocket is the absolute path of the controller's sessions.sock, which the controller form dials directly.
	// Empty is the remote form, which forwards its own sessions.sock to relay.
	sessionSocket string
	holderScope   string
	// hostStatusCmd is the absolute path of the host status command, which the health message's stats come from. Empty
	// is no command.
	hostStatusCmd string
	roots         listFlag
	// daemonSocket is the global --socket, which names the daemon socket that the local sockets lie beside when
	// serveSessions is set.
	daemonSocket string
	// serveSessions is whether the node binds the daemon socket and the notices.sock beside it, and, in the remote form,
	// the sessions.sock beside them, which it forwards to relay. runNode sets it. A node without it, as the tests that
	// start one directly are, binds none of them.
	serveSessions bool
	seams         nodeSeams
}

// nodeSeams are the test seams of orrery node. Each zero field takes the production value.
type nodeSeams struct {
	// stateDir is the state directory that holds the holders. Empty takes the directory of the store file.
	stateDir string
	// claude is the claude binary the holders run. Empty takes nodeClaude.
	claude string
	// clock times the host's heartbeats, and the forwarder's waits between two dials of a relay that cannot be reached.
	// Nil takes holder.SystemClock{}.
	clock holder.Clock
	// build is the full commit the agent reports as the build it runs. Empty takes nodeBuild.
	build string
	// runUnit runs an UpdateOrrery's install as a transient unit. Nil takes fleetagent.SystemdRunUnit at the holder scope.
	runUnit func(ctx context.Context, unit string, argv []string) error
	// unitState reads the state of a transient unit. Nil takes fleetagent.SystemdUnitState at the holder scope.
	unitState func(ctx context.Context, unit string) (string, error)
	// now is the host's clock, which stamps each health message, each pane's state change and each seen mark. Nil takes
	// time.Now.
	now func() time.Time
	// viewer is the check that a done pane's tmux clients show it, which marks the pane seen. Nil takes
	// autoseen.Viewing.
	viewer autoseen.Viewer
	// rootFS is the root of the host's filesystem, which the readings of each health message are read from. Nil takes
	// os.DirFS("/").
	rootFS fs.FS
	// gpus reads NVIDIA counters. AMD counters come from rootFS. Nil takes hostload.LocalNVIDIA.
	gpus func(ctx context.Context) (hostload.GPUs, error)
	// whois names the node's own connections to the relay, which the forwarder verifies on every dial. Nil takes
	// node.Tailnet().
	whois node.WhoIs
}

// runNode runs `orrery node`, which runs the host of the controller its flags name, until SIGINT or SIGTERM. The tmux
// server named by the global flags is the one its panes are of. It also serves the daemon socket that the global
// --socket names and the notices.sock beside it. In the remote form it serves the sessions.sock beside them, which
// forwards to --relay. In the controller form, which --session-socket names, it dials that sessions.sock directly.
func runNode(ctx context.Context, opts globals, args []string, stderr io.Writer, getenv func(string) string) error {
	cfg, err := parseNode(args)
	if err != nil {
		return err
	}
	cfg.server = opts.server
	cfg.daemonSocket = opts.daemonSocket
	cfg.serveSessions = true
	// The node uses the same interval clock as CLI retries. Its health timestamps stay on wall time.
	cfg.seams.clock = opts.clock
	return serveNode(ctx, cfg, stderr, getenv)
}

// parseNode reads the flags of orrery node. Each refusal is a usage error that names the flag or argument it refuses.
// The remote form needs --relay, the address the sessions.sock forwarder dials, and --secret-file. The controller form,
// which runs on the controller's own machine, takes --session-socket instead, the absolute path of the controller's
// sessions.sock, which it dials directly, so it takes neither --relay nor --secret-file.
func parseNode(args []string) (nodeConfig, error) {
	flags := flag.NewFlagSet("orrery node", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	controller := flags.String("controller", "", "node name of the controller whose calls the agent serves")
	relay := flags.String("relay", "", "HOST:PORT of the controller's relay")
	secretFile := flags.String("secret-file", "", "file that holds the fleet secret each call must carry")
	sessionSocket := flags.String("session-socket", "",
		"absolute path of the controller's sessions.sock, which a node on the controller's own machine dials directly")
	holderScope := flags.String("holder-scope", "",
		"absolute path of systemd-run, which runs each holder in its own user scope")
	hostStatusCmd := flags.String("host-status-cmd", "",
		"absolute path of the command that prints the host's status stats, as serve's --host-status-cmd takes it")
	var roots listFlag
	flags.Var(&roots, "root", "absolute directory whose folders the agent reports, repeatable")
	if err := flags.Parse(args); err != nil {
		return nodeConfig{}, usagef("node: %w", err)
	}
	if flags.NArg() > 0 {
		return nodeConfig{}, usagef("node: unexpected argument %q", flags.Arg(0))
	}
	if err := checkNodeForm(*controller, *relay, *secretFile, *sessionSocket); err != nil {
		return nodeConfig{}, err
	}
	switch {
	case *holderScope != "" && !filepath.IsAbs(*holderScope):
		return nodeConfig{}, usagef("node: --holder-scope needs an absolute path, got %q", *holderScope)
	case *hostStatusCmd != "" && !filepath.IsAbs(*hostStatusCmd):
		return nodeConfig{}, usagef("node: --host-status-cmd needs an absolute path, got %q", *hostStatusCmd)
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return nodeConfig{}, usagef("node: --root needs an absolute path, got %q", root)
		}
	}
	return nodeConfig{
		controller:    *controller,
		relay:         *relay,
		secretFile:    *secretFile,
		sessionSocket: *sessionSocket,
		holderScope:   *holderScope,
		hostStatusCmd: *hostStatusCmd,
		roots:         roots,
	}, nil
}

// checkNodeForm refuses the flags that name neither form of node, or that mix the two. Each refusal is a usage error that
// names the flag it refuses. The remote form needs --relay and --secret-file, and the controller form needs an absolute
// --session-socket, which takes neither of them.
func checkNodeForm(controller, relay, secretFile, sessionSocket string) error {
	switch {
	case controller == "":
		return usagef("node: --controller is required")
	case sessionSocket == "" && relay == "":
		return usagef("node: --relay or --session-socket is required")
	case sessionSocket == "" && secretFile == "":
		return usagef("node: --secret-file is required")
	case sessionSocket != "" && !filepath.IsAbs(sessionSocket):
		return usagef("node: --session-socket needs an absolute path, got %q", sessionSocket)
	case sessionSocket != "" && relay != "":
		return usagef("node: --relay cannot be given with --session-socket, " +
			"since the controller form dials the session socket directly")
	case sessionSocket != "" && secretFile != "":
		return usagef("node: --secret-file cannot be given with --session-socket, " +
			"since the controller form dials the session socket directly")
	}
	return nil
}

// controllerForm reports whether cfg is the controller form, which runs on the controller's own machine and dials the
// controller's sessions.sock at cfg's session socket.
func (cfg nodeConfig) controllerForm() bool {
	return cfg.sessionSocket != ""
}

// whoIs returns the WhoIs that the node verifies its own connections to the relay with. A test sets it through the
// seams; the production node takes node.Tailnet().
func (cfg nodeConfig) whoIs() node.WhoIs {
	if cfg.seams.whois != nil {
		return cfg.seams.whois
	}
	return node.Tailnet()
}

// serveNode runs the node as cfg describes. The remote form reads the fleet secret first, so a secret file that is
// refused starts nothing; the controller form reads no secret and runs no forwarder. Its forwarder waits on the wall
// clock between two dials of a relay that cannot be reached, unless a test sets a clock. It binds the local sockets when
// cfg serves them, builds the agent over them, and runs until SIGINT or SIGTERM. Its reports and Take run with the
// agent as their HostWork, and its panes run alongside them, and a failure of any of them ends all.
func serveNode(ctx context.Context, cfg nodeConfig, stderr io.Writer, getenv func(string) string) error {
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	fwd, err := forwardOf(&cfg, logger)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// The gate slice takes its weight before the holders start. A failure is logged and serving goes on.
	if err := holderhost.SetGateSliceWeight(ctx); err != nil {
		logger.ErrorContext(ctx, "set gate slice weight, serving anyway", "error", err)
	}
	stateDir, err := nodeStateDirOf(cfg, getenv)
	if err != nil {
		return err
	}
	if !cfg.controllerForm() {
		if err := configureClientNode(ctx, &fwd, stateDir, getenv, logger, hostrelay.MeasureMachine); err != nil {
			return err
		}
	}
	var local localSockets
	if cfg.serveSessions {
		if local, err = listenLocal(cfg, logger, getenv); err != nil {
			return err
		}
	}
	agent, host, err := newNodeAgent(ctx, cfg, stateDir, logger, getenv, local)
	if err != nil {
		return errors.Join(err, local.close())
	}
	cfg.worker.getenv = getenv
	reports, err := nodeReports(ctx, cfg, host, local.fleet, stateDir, logger)
	if err != nil {
		return errors.Join(err, local.close())
	}
	// The agent answers the host-work Works that the controller queues for this host.
	reports.HostWork = agent
	if local.sessions != nil && fwd.Observer != nil {
		observe, err := hostrelay.ObserveClients(&fwd, reports.Host, cfg.whoIs())
		if err != nil {
			return errors.Join(err, local.close())
		}
		watch, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			observe(watch)
		}()
		defer func() { cancel(); <-done }()
	}
	return serveAgent(ctx, host, local, fwd, reports)
}

// forwardOf returns the forwarder of the remote form, which reads the fleet secret first, so a refused secret file
// starts nothing. Its forwarder is built on the controller's fixed peer when cfg names one, and waits on cfg's clock when
// a test sets one. The controller form reads no secret and runs no forwarder, so it returns the zero ForwardConfig.
func forwardOf(cfg *nodeConfig, logger *slog.Logger) (hostrelay.ForwardConfig, error) {
	if cfg.controllerForm() {
		return hostrelay.ForwardConfig{}, nil
	}
	secret, err := node.ReadSecret(cfg.secretFile)
	if err != nil {
		return hostrelay.ForwardConfig{}, fmt.Errorf("--secret-file: %w", err)
	}
	fwd := hostrelay.ForwardConfig{
		Address: cfg.relay,
		Dial:    (&net.Dialer{}).DialContext,
		Secret:  secret,
		Logger:  logger,
	}
	if cfg.fixed != nil && cfg.fixed.peer.Current != nil {
		service := *cfg.fixed
		service.id = service.peer.Binding.Journal
		service.open = hostrelay.OpenController(fwd, cfg.whoIs(), service.peer)
		cfg.fixed = &service
	}
	if cfg.seams.clock != nil {
		fwd.After = cfg.seams.clock.After
	}
	return fwd, nil
}

// nodeName returns the orrery name of the node that cfg describes. The controller form is the controller's own machine,
// so its name is the --controller value, which the controller knows it by. The remote form's name is the machine's host
// name. It fails when the machine's host name cannot be read.
func nodeName(cfg nodeConfig) (string, error) {
	if cfg.controllerForm() {
		return cfg.controller, nil
	}
	name, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("node: read the machine's host name: %w", err)
	}
	return name, nil
}

// nodeReports returns the Config that the host's reports and its Take run with. Its panes are the host's own panes, its
// folders are those under cfg's roots, with the roots themselves, and its build is nodeBuild's, unless a test sets one.
// Its Fleet is fleet, the controller's Fleet service through sessions.sock, so each report and each take reaches the
// relay. Its state directory is stateDir, which keeps the work the host has done. Its RunUnit and UnitState run and
// read the transient units of its installs through the holder scope, unless a test sets them. Its host is the node's
// name, which nodeName returns and panehost names each pane it serves with. Its clock is holder.SystemClock{}, unless
// a test sets one. Its health is stamped by now, which is time.Now unless a test sets one. Its HostStatus runs the
// command of cfg's --host-status-cmd, when the flag is given, and sends no stats otherwise. Its Readings are the load
// and state of the host's filesystem, which is the root of the machine unless a test sets one. It fails when the
// node's name cannot be read.
func nodeReports(
	ctx context.Context,
	cfg nodeConfig, panes node.HostPanes, fleet fleetv1connect.FleetClient, stateDir string, logger *slog.Logger,
) (fleetagent.Config, error) {
	name, err := nodeName(cfg)
	if err != nil {
		return fleetagent.Config{}, err
	}
	var clock holder.Clock = holder.SystemClock{}
	if cfg.seams.clock != nil {
		clock = cfg.seams.clock
	}
	build := cfg.seams.build
	if build == "" {
		build = nodeBuild(logger)
	}
	runUnit := fleetagent.SystemdRunUnit(cfg.holderScope)
	if cfg.seams.runUnit != nil {
		runUnit = cfg.seams.runUnit
	}
	unitState := fleetagent.SystemdUnitState(cfg.holderScope)
	if cfg.seams.unitState != nil {
		unitState = cfg.seams.unitState
	}
	now := time.Now
	if cfg.seams.now != nil {
		now = cfg.seams.now
	}
	var hostStatus func(ctx context.Context) ([]hoststatus.Stat, error)
	if cfg.hostStatusCmd != "" {
		hostStatus = hoststatus.New(cfg.hostStatusCmd, now, hoststatus.CommandLimit).Stats
	}
	initializeWorker(ctx, &cfg, name, stateDir, logger)
	return fleetagent.Config{
		Host:  name,
		Fleet: fleet,
		Panes: panes,
		Folders: func() ([]string, []string) {
			return node.FoldersUnder(cfg.roots), cfg.roots
		},
		Build:      build,
		StateDir:   stateDir,
		RunUnit:    runUnit,
		UnitState:  unitState,
		Clock:      clock,
		Logger:     logger,
		Now:        now,
		HostStatus: hostStatus,
		Readings:   nodeReadings(cfg, name, now),
		Executor:   cfg.nodeOwner(ctx, name, logger),
	}, nil
}

// nodeReadings owns a baseline for this node only. A legacy read error
// leaves independently readable counters available to the reporter.
func nodeReadings(
	cfg nodeConfig,
	name string,
	now func() time.Time,
) func(context.Context) (fleetagent.Readings, error) {
	rootFS := cfg.seams.rootFS
	if rootFS == nil {
		rootFS = os.DirFS("/")
	}
	gpuRead := cfg.seams.gpus
	if gpuRead == nil {
		gpuRead = hostload.LocalNVIDIA
	}
	cpus := runtime.NumCPU()
	cpuSampler := hostload.NewCPUSampler(cpus)
	var samples nodeSamples
	return func(ctx context.Context) (fleetagent.Readings, error) {
		raw := hostload.NodeFiles(rootFS, name, now(), cpus)
		gpus, gpuErr := gpuRead(ctx)
		var partial fleetagent.Readings
		if raw.BootID != "" {
			current, err := samples.read(raw, gpus)
			if err != nil {
				return partial, err
			}
			partial.State.Sample = current
		}
		gpus.AddAMD(rootFS, partial.State.Sample)
		load, err := hostload.Read(rootFS, cpus)
		if err != nil {
			return partial, fmt.Errorf("node: read the host's load: %w", err)
		}
		state, err := hostload.ReadState(rootFS, hostload.GateSliceDir(os.Getuid()), cpus)
		if err != nil {
			return partial, fmt.Errorf("node: read the host's state: %w", err)
		}
		state.Sample = partial.State.Sample
		if state.Sample != nil {
			state.BusyCPUs = state.Sample.GetBusyCores()
		} else {
			state.BusyCPUs, err = cpuSampler.Read(rootFS)
			if err != nil {
				return partial, fmt.Errorf("node: read the host's busy CPUs: %w", err)
			}
		}
		if gpuErr != nil {
			return partial, fmt.Errorf("node: read the host's GPUs: %w", gpuErr)
		}
		state.GPUs, state.GPUBusy = gpus.Count, gpus.Busy
		state.VRAMBytes, state.VRAMUsed = gpus.VRAMTotal, gpus.VRAMUsed
		return fleetagent.Readings{Load: load, State: state}, nil
	}
}

type nodeSamples struct {
	linux hostload.Linux
	prev  *fleetv1.FleetSample
}

func (n *nodeSamples) read(raw fleet.RawSample, gpus hostload.GPUs) (*fleetv1.FleetSample, error) {
	raw.Files["nvidia-smi"] = []byte(gpus.Report)
	current, err := n.linux.Normalize(raw, n.prev)
	if err != nil {
		return nil, fmt.Errorf("node: normalize counters: %w", err)
	}
	if current.Missing["interval_usec"] == "" {
		n.prev = current
	}
	return current, nil
}

// nodeBuild returns the full commit that the running orrery was built from. A build records it in buildCommitFile, two
// directories above its executable. It returns "" when the executable or that file cannot be read, so that a host whose
// build records no commit reports none.
func nodeBuild(logger *slog.Logger) string {
	exe, err := os.Executable()
	if err != nil {
		logger.Debug("read the executable", "error", err)
		return ""
	}
	path := filepath.Join(filepath.Dir(filepath.Dir(exe)), buildCommitFile)
	text, err := os.ReadFile(path)
	if err != nil {
		logger.Debug("read the build commit", "path", path, "error", err)
		return ""
	}
	return strings.TrimSpace(string(text))
}

// localSockets are the sockets that serve this host's verbs: the daemon socket that protocol.SocketPath resolves, the
// notices.sock beside it, and, in the remote form, the sessions.sock beside them, which forwards to the relay. The zero
// value binds none of them. The calls that the daemon socket and the notices socket make to the controller go through
// the controller's sessions.sock, as the CLI's calls do: in the remote form that is the sessions.sock beside them, and
// in the controller form it is the one the node was given, so each reaches the controller as this host.
type localSockets struct {
	daemon   net.Listener
	notices  net.Listener
	sessions net.Listener
	// fleet is the controller's Fleet service, which each call reaches through the controller's sessions.sock.
	fleet  fleetv1connect.FleetClient
	logger *slog.Logger
}

// listenLocal binds the local sockets beside the daemon socket that protocol.SocketPath resolves from cfg.daemonSocket
// and getenv. It binds the notices socket, then, in the remote form, the sessions.sock, then the daemon socket, so a
// client that finds the daemon socket finds the others listening. Each socket is mode 0600, and a stale socket file is
// replaced only when nothing answers on it. A failure closes what was bound and names the socket that failed. Its Fleet
// client dials the controller's sessions.sock: cfg's session socket in the controller form, and the sessions.sock
// beside the daemon socket in the remote form.
func listenLocal(cfg nodeConfig, logger *slog.Logger, getenv func(string) string) (localSockets, error) {
	socket, err := protocol.SocketPath(cfg.daemonSocket, getenv)
	if err != nil {
		return localSockets{}, fmt.Errorf("node: %w", err)
	}
	local := localSockets{logger: logger}
	if local.notices, err = daemon.Listen(deskstream.SocketPath(socket)); err != nil {
		return localSockets{}, fmt.Errorf("node: notices socket: %w", err)
	}
	sessionSocket := cfg.sessionSocket
	if !cfg.controllerForm() {
		sessionSocket = protocol.SessionSocketPath(socket)
		if local.sessions, err = enginehost.Listen(sessionSocket); err != nil {
			return localSockets{}, errors.Join(fmt.Errorf("node: sessions socket: %w", err), local.close())
		}
	}
	if local.daemon, err = daemon.Listen(socket); err != nil {
		return localSockets{}, errors.Join(fmt.Errorf("node: daemon socket: %w", err), local.close())
	}
	sessionsHTTP := cli.SessionHTTPClient(sessionSocket)
	local.fleet = fleetv1connect.NewFleetClient(sessionsHTTP, cli.SessionBaseURL)
	return local, nil
}

// close closes each local socket that is bound, and returns the errors of those that fail to close.
func (l localSockets) close() error {
	var errs []error
	for _, ln := range []net.Listener{l.daemon, l.notices, l.sessions} {
		if ln == nil {
			continue
		}
		if err := ln.Close(); err != nil {
			errs = append(errs, fmt.Errorf("node: close a local socket: %w", err))
		}
	}
	return errors.Join(errs...)
}

// nodeStateDirOf returns the state directory the agent keeps its state in: the one a test sets, or else the directory
// that nodeStateDir returns.
func nodeStateDirOf(cfg nodeConfig, getenv func(string) string) (string, error) {
	if cfg.seams.stateDir != "" {
		return cfg.seams.stateDir, nil
	}
	return nodeStateDir(getenv)
}

// newNodeAgent returns the agent that cfg describes, and the panes of this machine that it serves, which report their
// seen marks through local. Its holders are a holderhost.Local over stateDir, with the environment, shell and scope
// that orreryd's local holders run with, so a restart finds the holders a previous run left.
func newNodeAgent(
	ctx context.Context, cfg nodeConfig, stateDir string, logger *slog.Logger, getenv func(string) string,
	local localSockets,
) (*node.Agent, *panehost.Host, error) {
	claude := cfg.seams.claude
	if claude == "" {
		claude = nodeClaude
	}
	shell := getenv("SHELL")
	if !filepath.IsAbs(shell) {
		return nil, nil, fmt.Errorf("node: SHELL %q is not an absolute path", shell)
	}
	environ, err := enginehost.GradleEnviron(
		ctx, hostexec.NewLocal(), os.Environ(), stateDir, enginehost.UserGradleHome(getenv),
		enginehost.MachineGradleDir(getenv), logger)
	if err != nil {
		return nil, nil, fmt.Errorf("node: session environment: %w", err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    shell,
		Claude:   claude,
		Socket:   cfg.daemonSocket,
		Environ:  environ,
		StateDir: stateDir,
		Scope:    cfg.holderScope,
		CronHook: true,
	})
	panes, err := nodePanes(ctx, cfg, claude, logger, getenv, local)
	if err != nil {
		return nil, nil, err
	}
	configDir, claudeDir, err := nodeHostDirs(getenv)
	if err != nil {
		return nil, nil, err
	}
	agent, err := node.NewAgent(node.AgentConfig{
		Spot:      cfg.spotOrigin(stateDir),
		Holders:   holders,
		StateDir:  stateDir,
		Scope:     cfg.holderScope,
		Panes:     panes,
		Roots:     cfg.roots,
		ConfigDir: configDir,
		ClaudeDir: claudeDir,
		Local:     hostexec.NewLocal(),
		WakePane:  cli.WakePane,
		Logger:    logger,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("node: %w", err)
	}
	return agent, panes, nil
}

// nodePanes returns the panes of this machine that the agent serves: a panehost.Host over the session registry under
// HOME, which is made if it is missing, and over the default tmux server cfg names. Its panes are named by nodeName.
// Its summaries run claude. Its auto-seen check views a done pane with cfg's viewer, and each seen mark it writes is
// reported to the controller through local's fleet when local has one, as local's daemon socket reports its own. Its
// echo marking reads each pane's sends through local's fleet when local has one. Its clock is the seams' now, which is
// time.Now unless a test sets one. Its watch runs once serveAgent runs it.
func nodePanes(
	ctx context.Context, cfg nodeConfig, claude string, logger *slog.Logger, getenv func(string) string,
	local localSockets,
) (*panehost.Host, error) {
	home := getenv("HOME")
	if home == "" {
		return nil, errors.New("node: HOME is not set, so there is no session registry")
	}
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("node: create session registry: %w", err)
	}
	name, err := nodeName(cfg)
	if err != nil {
		return nil, err
	}
	var seen func(pane string, at int64)
	var reportSeen func(pane string, at int64) error
	var reportRead func(pane string, at int64)
	if local.fleet != nil {
		seen = func(pane string, at int64) {
			// The host calls seen while it holds its lock, so the report goes out on a goroutine of its own.
			go local.reportSeen(ctx, daemon.SeenReport{PaneID: pane, Seen: at})
		}
		reportSeen = func(pane string, at int64) error {
			go local.reportSeen(ctx, daemon.SeenReport{PaneID: pane, Seen: at})
			return nil
		}
		reportRead = func(pane string, at int64) {
			go local.reportRead(ctx, daemon.ReadReport{PaneID: pane, Read: at})
		}
	}
	host, err := panehost.New(panehost.Config{
		Name:          name,
		Dir:           dir,
		Home:          home,
		Proc:          paneregistry.SystemProc(),
		DefaultServer: cfg.server,
		Claude:        claude,
		Viewer:        cfg.seams.viewer,
		Seen:          seen,
		Sends:         nodeSends(local.fleet),
		ReportSeen:    reportSeen,
		ReportRead:    reportRead,
		Now:           cfg.seams.now,
		Logger:        logger,
	})
	if err != nil {
		return nil, fmt.Errorf("node: panes: %w", err)
	}
	return host, nil
}

// nodeSends returns the sends reader of a node's panes. It reads the sends to a pane in a range of unix seconds through
// fleet's PaneSends, which the controller answers with the sends of this host. A refusal as unavailable or unimplemented
// is an error matching store.ErrUnavailable, which a controller of an older build gives, and so does a store that
// cannot be read, so the echo marking of the read marks nothing. Any other error is returned as it is. A nil fleet has
// no sends to read, so it returns nil.
func nodeSends(
	fleet fleetv1connect.FleetClient,
) func(ctx context.Context, pane string, from, to int64) ([]conversation.Send, error) {
	if fleet == nil {
		return nil
	}
	return func(ctx context.Context, pane string, from, to int64) ([]conversation.Send, error) {
		resp, err := fleet.PaneSends(ctx, connect.NewRequest(&fleetv1.PaneSendsRequest{
			Pane: pane, From: from, To: to,
		}))
		if err != nil {
			if code := connect.CodeOf(err); code == connect.CodeUnavailable || code == connect.CodeUnimplemented {
				return nil, fmt.Errorf("%w: %w", store.ErrUnavailable, err)
			}
			return nil, fmt.Errorf("fleet pane sends: %w", err)
		}
		sends := make([]conversation.Send, 0, len(resp.Msg.GetSends()))
		for _, send := range resp.Msg.GetSends() {
			sends = append(sends, conversation.Send{
				Text: send.GetText(), Client: send.GetClient(), At: send.GetAt(), Message: send.GetMessage(),
			})
		}
		return sends, nil
	}
}

// serveAgent runs host's panes, forwards sessions to the relay as fwd describes, serves the local sockets, and runs the
// host's reports and holds its Take stream as reports describes, until ctx ends. The panes start once the reports have
// joined the panes' watch. A failure of any of them ends the others too, and the error of each is returned. Forward
// closes sessions, and the local sockets close once ctx ends.
func serveAgent(
	ctx context.Context, host *panehost.Host, local localSockets, fwd hostrelay.ForwardConfig,
	reports fleetagent.Config,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The panes publish a transition only to the watches that have joined, so the reporter joins before the panes run: a
	// pane update applied before the join would reach no controller. The reporter's watch sends its listing once it has
	// joined, and the panes start at that listing. A node with no Fleet client has no watch to join.
	var joined chan struct{}
	if reports.Fleet != nil {
		joined = make(chan struct{})
		reports.Panes = joinSignal{HostPanes: reports.Panes, joined: sync.OnceFunc(func() { close(joined) })}
	}
	reportErr := goServe(cancel, func() error { return reportHost(ctx, reports) })
	takeErr := goServe(cancel, func() error { return takeHost(ctx, reports) })
	if joined != nil {
		select {
		case <-joined:
		case <-ctx.Done():
		}
	}
	panesErr := goServe(cancel, func() error { return host.Run(ctx) })
	forwardErr := goServe(cancel, func() error { return forwardSessions(ctx, local.sessions, fwd) })
	daemonErr := goServe(cancel, func() error { return local.serveDaemon(ctx) })
	noticesErr := goServe(cancel, func() error { return local.serveDeskStream(ctx) })
	<-ctx.Done()
	return errors.Join(<-panesErr, <-forwardErr, <-daemonErr, <-noticesErr, <-reportErr, <-takeErr)
}

// joinSignal is the panes a reporter reads, with its watch calling joined when the watch's first event goes out. A watch
// sends its full listing first, and it has joined the panes by then, so that event marks the join.
type joinSignal struct {
	node.HostPanes
	joined func()
}

// Watch is the panes' Watch, which calls joined before each event it sends.
func (p joinSignal) Watch(ctx context.Context, send func(node.PaneEvent) error) error {
	err := p.HostPanes.Watch(ctx, func(event node.PaneEvent) error {
		p.joined()
		return send(event)
	})
	if err != nil {
		return fmt.Errorf("node: watch the panes: %w", err)
	}
	return nil
}

// reportHost runs the host's reports until ctx ends, and fails when the host's pane watch ends with an error. A node that
// serves no local sockets, as a test that starts an agent directly does, has no Fleet client to report through, so it
// returns nil at once.
func reportHost(ctx context.Context, reports fleetagent.Config) error {
	if reports.Fleet == nil {
		return nil
	}
	if err := fleetagent.Report(ctx, reports); err != nil {
		return fmt.Errorf("node: report to the controller: %w", err)
	}
	return nil
}

// takeHost holds the host's Take stream until ctx ends, and fails when the take cannot run. A node that serves no
// local sockets, as a test that starts an agent directly does, has no Fleet client to take through, so it returns nil
// at once.
func takeHost(ctx context.Context, takes fleetagent.Config) error {
	if takes.Fleet == nil {
		return nil
	}
	if err := fleetagent.Take(ctx, takes); err != nil {
		return fmt.Errorf("node: take from the controller: %w", err)
	}
	return nil
}

// goServe runs run on a goroutine of its own and returns the channel that receives its error. A run that fails calls
// cancel, so that the others stop too.
func goServe(cancel context.CancelFunc, run func() error) <-chan error {
	errs := make(chan error, 1)
	go func() {
		err := run()
		if err != nil {
			cancel()
		}
		errs <- err
	}()
	return errs
}

// forwardSessions forwards sessions to the relay as fwd describes until ctx ends. A node that binds no sessions.sock,
// as a test that starts an agent directly does, has none to forward, so it returns nil at once.
func forwardSessions(ctx context.Context, sessions net.Listener, fwd hostrelay.ForwardConfig) error {
	if sessions == nil {
		return nil
	}
	if err := hostrelay.Forward(ctx, sessions, fwd); err != nil {
		return fmt.Errorf("node: forward the sessions socket: %w", err)
	}
	return nil
}

// serveDaemon serves the daemon socket until ctx ends, with the answers of a node. A sessions question is answered on,
// since a node runs sessions. Each seen, read and input report goes to the controller's Fleet service: the seen report
// to Fleet.ReportSeen, the read report to Fleet.ReportRead and the input report to Fleet.ReportInput. A nil daemon
// socket serves nothing.
func (l localSockets) serveDaemon(ctx context.Context) error {
	if l.daemon == nil {
		return nil
	}
	err := daemon.Serve(ctx, l.daemon, daemon.Config{
		Sessions: true,
		Seen:     func(report daemon.SeenReport) { l.reportSeen(ctx, report) },
		Read:     func(report daemon.ReadReport) { l.reportRead(ctx, report) },
		Viewing:  func(report daemon.ViewReport) { l.reportInput(ctx, report) },
		Logger:   l.logger,
	})
	if err != nil {
		return fmt.Errorf("node: serve the daemon socket: %w", err)
	}
	return nil
}

// reportSeen sends a seen report to the controller's Fleet.ReportSeen through sessions.sock. The hook that wrote the
// report has gone by then, so a call that fails is logged, not returned.
func (l localSockets) reportSeen(ctx context.Context, report daemon.SeenReport) {
	callCtx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	_, err := l.fleet.ReportSeen(callCtx, connect.NewRequest(&fleetv1.ReportSeenRequest{
		Pane: report.PaneID,
		Seen: report.Seen,
	}))
	if err != nil {
		l.logger.WarnContext(ctx, "report seen", "pane", report.PaneID, "error", err)
	}
}

// reportRead sends a read report to the controller's Fleet.ReportRead through sessions.sock. The hook that wrote the
// report has gone by then, so a call that fails is logged, not returned.
func (l localSockets) reportRead(ctx context.Context, report daemon.ReadReport) {
	callCtx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	_, err := l.fleet.ReportRead(callCtx, connect.NewRequest(&fleetv1.ReportReadRequest{
		Pane: report.PaneID,
		Read: report.Read,
	}))
	if err != nil {
		l.logger.WarnContext(ctx, "report read", "pane", report.PaneID, "error", err)
	}
}

// reportInput sends an input report to the controller's Fleet.ReportInput through sessions.sock, with the view key the
// report carries. The hook that wrote the report has gone by then, so a call that fails is logged, not returned.
func (l localSockets) reportInput(ctx context.Context, report daemon.ViewReport) {
	callCtx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	_, err := l.fleet.ReportInput(callCtx, connect.NewRequest(&fleetv1.ReportInputRequest{
		Input:       report.Input,
		ViewPane:    report.View.Pane,
		ViewSession: report.View.Session,
		ViewEpic:    report.View.Epic,
	}))
	if err != nil {
		l.logger.WarnContext(ctx, "report input", "input", report.Input, "error", err)
	}
}

// serveDeskStream serves the notices socket until ctx ends: each connection gets its own desk stream, and the listener
// closes once ctx ends. A nil notices socket serves nothing.
func (l localSockets) serveDeskStream(ctx context.Context) error {
	if l.notices == nil {
		return nil
	}
	var conns sync.WaitGroup
	defer conns.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	context.AfterFunc(ctx, func() {
		if err := l.notices.Close(); err != nil {
			l.logger.ErrorContext(ctx, "close the notices socket", "error", err)
		}
	})
	for {
		conn, err := l.notices.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("node: accept on the notices socket: %w", err)
		}
		conns.Add(1)
		go func() {
			defer conns.Done()
			l.streamDesk(ctx, conn)
		}()
	}
}

// streamDesk writes the controller's desk stream to conn until the stream or conn ends. Each message of the stream is
// written as the deskstream JSON line that a desk reads. The lines the desk sends back are read and discarded, as the
// deskstream hub does, and the desk's end of the connection ends the stream.
func (l localSockets) streamDesk(ctx context.Context, conn net.Conn) {
	defer func() {
		if err := conn.Close(); err != nil {
			l.logger.DebugContext(ctx, "close the notices stream", "error", err)
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
		if _, err := io.Copy(io.Discard, conn); err != nil {
			l.logger.DebugContext(ctx, "read the notices stream", "error", err)
		}
	}()
	stream, err := l.fleet.WatchDesk(ctx, connect.NewRequest(&fleetv1.WatchDeskRequest{}))
	if err != nil {
		l.logger.WarnContext(ctx, "watch desk", "error", err)
		return
	}
	defer func() {
		if err := stream.Close(); err != nil {
			l.logger.DebugContext(ctx, "close the desk stream", "error", err)
		}
	}()
	for stream.Receive() {
		if err := writeDeskLine(conn, stream.Msg()); err != nil {
			l.logger.DebugContext(ctx, "write the notices stream", "error", err)
			return
		}
	}
	if err := stream.Err(); err != nil && ctx.Err() == nil {
		l.logger.WarnContext(ctx, "watch desk", "error", err)
	}
}

// writeDeskLine writes msg to out as the deskstream JSON line that a desk reads, newline included.
func writeDeskLine(out io.Writer, msg *fleetv1.WatchDeskResponse) error {
	line, err := json.Marshal(deskstream.Line{
		Kind:  deskKindName(msg.GetLineKind()),
		Host:  msg.GetHost(),
		State: noticeStateName(msg.GetNoticeState()),
		Title: msg.GetTitle(),
		Body:  msg.GetBody(),
		Quiet: msg.GetQuiet(),
	})
	if err != nil {
		return fmt.Errorf("encode desk line: %w", err)
	}
	if _, err = out.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write desk line: %w", err)
	}
	return nil
}

// deskKindName returns the kind a desk line carries on the deskstream JSON line, hello or notice, or "" when kind names
// none.
func deskKindName(kind fleetv1.DeskLineKind) string {
	switch kind {
	case fleetv1.DeskLineKind_DESK_LINE_KIND_HELLO:
		return deskstream.KindHello
	case fleetv1.DeskLineKind_DESK_LINE_KIND_NOTICE:
		return deskstream.KindNotice
	default:
		return ""
	}
}

// noticeStateName returns the state a desk line carries on the deskstream JSON line, or "" when state names none.
func noticeStateName(state fleetv1.NoticeState) string {
	switch state {
	case fleetv1.NoticeState_NOTICE_STATE_WAITING:
		return string(protocol.StateWaiting)
	case fleetv1.NoticeState_NOTICE_STATE_DONE:
		return string(protocol.StateDone)
	case fleetv1.NoticeState_NOTICE_STATE_LIMITED:
		return "limited"
	case fleetv1.NoticeState_NOTICE_STATE_FIRING:
		return "firing"
	case fleetv1.NoticeState_NOTICE_STATE_FAILED:
		return "failed"
	case fleetv1.NoticeState_NOTICE_STATE_INTERRUPTED:
		return "interrupted"
	case fleetv1.NoticeState_NOTICE_STATE_LOST:
		return "lost"
	default:
		return ""
	}
}

// nodeHostDirs returns the orrery config directory, $XDG_CONFIG_HOME/orrery or else $HOME/.config/orrery, and Claude's
// directory, $HOME/.claude. The agent's git, file, gate and leftover ops may name paths under them, beside its roots and
// its state directory. The Claude directory is empty when HOME is not set. It fails when neither XDG_CONFIG_HOME nor HOME
// is set, since then there is no config directory.
func nodeHostDirs(getenv func(string) string) (configDir, claudeDir string, err error) {
	home := getenv("HOME")
	configHome := getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		if home == "" {
			return "", "", errors.New("node: neither XDG_CONFIG_HOME nor HOME is set, so there is no config directory")
		}
		configHome = filepath.Join(home, ".config")
	}
	if home != "" {
		claudeDir = filepath.Join(home, ".claude")
	}
	return filepath.Join(configHome, "orrery"), claudeDir, nil
}

// nodeStateDir returns the absolute directory that the store file lies in, which is the state directory orreryd's
// sessions use.
func nodeStateDir(getenv func(string) string) (string, error) {
	storePath, err := store.Path(getenv)
	if err != nil {
		return "", fmt.Errorf("node: state directory: %w", err)
	}
	dir, err := filepath.Abs(filepath.Dir(storePath))
	if err != nil {
		return "", fmt.Errorf("node: state directory: %w", err)
	}
	return dir, nil
}
