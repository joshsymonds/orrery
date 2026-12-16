package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// controllerOpener builds the controller's services from the daemon's state
// and live connections. Production binds NewProductionController; tests bind
// productionController with a test executable, the only other route in.
type controllerOpener func(context.Context, ControllerState, ProductionConnections) (ControllerServices, error)

// fleetRuntimeSeam is the test seam of the installed runtime an activated fleet verifies (see options.fleetRuntime). Its
// opener is NewProductionController's wiring with the seam's executable and release in place of the running binary's
// and the installed profile's, so the controller verifies the runtime the test installed.
type fleetRuntimeSeam struct {
	executable func() (string, error)
	release    func(context.Context) (fi.RuntimeRelease, error)
	// judge, when set, rules the activated fleet's reasons and waiting requests in place of the fleet's Steps judge. Nil
	// is the production default, which leaves the ruled config's judge unset.
	judge fleet.Judge
}

// fleetRulingsOf is the ruling config a test seam sets on the activated fleet's driver, or nil when the seam sets no
// judge, which leaves the driver's rulings to the production default.
func fleetRulingsOf(opts options) *enginehost.FleetRulingConfig {
	if opts.fleetRuntime == nil || opts.fleetRuntime.judge == nil {
		return nil
	}
	return &enginehost.FleetRulingConfig{Judge: opts.fleetRuntime.judge}
}

// open wires the controller as NewProductionController does, and verifies the seam's runtime.
func (s *fleetRuntimeSeam) open(
	ctx context.Context, state ControllerState, connections ProductionConnections,
) (ControllerServices, error) {
	if connections.Channel == nil && state.Relay != nil {
		connections.Channel = originPort(state)
	}
	if state.Relay != nil && connections.ClientRelay == nil && connections.Clients.Consume == nil {
		clients, err := installedClients(state, nil)
		if err != nil {
			return ControllerServices{}, err
		}
		connections.Clients = clients
	}
	connections.Release = s.release
	return productionController(ctx, state, connections, s.executable)
}

// controllerOpenerOf is the opener a fleet activation calls: NewProductionController, which verifies the running binary's
// output and the installed profile, or with a test seam, the seam's opener.
func controllerOpenerOf(opts options) controllerOpener {
	if opts.fleetRuntime == nil {
		return NewProductionController
	}
	return opts.fleetRuntime.open
}

// ActivateFleet is the single daemon path that brings fleet services up:
// NewProductionController, then ControllerServices.Configure, then
// OpenFleetRuntime. It must run before the legacy broker is published.
//
// The broker's store, host and clock come from the daemon's state, not from
// ruled. ruled carries only the judge, driver and workers. Steps are left to
// the controller's default, Barrier stays nil outside tests, and the owner
// fills in Configure. Missing daemon inputs refuse before any service is built.
func ActivateFleet(
	ctx context.Context,
	h *sessionHost,
	state ControllerState,
	connections ProductionConnections,
	ruled enginehost.RuledControllerConfig,
) (*enginehost.RuledController, error) {
	return activateFleet(ctx, h, NewProductionController, state, connections, ruled)
}

func activateFleet(
	ctx context.Context,
	h *sessionHost,
	open controllerOpener,
	state ControllerState,
	connections ProductionConnections,
	ruled enginehost.RuledControllerConfig,
) (*enginehost.RuledController, error) {
	if h == nil || open == nil {
		return nil, errors.New("missing daemon or fleet service constructor")
	}
	if h.broker != nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	cfg, err := fleetCutoverInputs(state, ruled)
	if err != nil {
		return nil, err
	}
	if err := ensureFleetPrivateRoot(state.StateDir); err != nil {
		return nil, err
	}
	// The discovery that open starts outlives this call, so open receives a child context. The daemon ends it at shutdown
	// (see stopFleetDiscovery), and a failed activation ends it here.
	discovery, stop := context.WithCancel(ctx)
	services, err := open(discovery, state, connections)
	if err != nil {
		stop()
		return nil, fmt.Errorf("construct fleet services: %w", err)
	}
	if err := services.Configure(ctx, &cfg); err != nil {
		return nil, abandonFleet(ctx, stop, services, fmt.Errorf("configure fleet services: %w", err))
	}
	controller, err := h.OpenFleetRuntime(ctx, cfg, fixedPeers(services)...)
	if err != nil {
		return nil, abandonFleet(ctx, stop, services, err)
	}
	h.fixedServices, h.fixedStop = services, stop
	return controller, nil
}

// abandonFleet ends the discovery of services that a failed activation does not keep, and waits for its pass to end, so
// no discovery outlives the failure. It returns err.
func abandonFleet(ctx context.Context, stop context.CancelFunc, services ControllerServices, err error) error {
	stop()
	return errors.Join(err, services.Join(context.WithoutCancel(ctx)))
}

// fleetCutoverInputs derives the cutover config from the daemon's own values
// and refuses anything it cannot derive. It does not guess a store, clock or
// host, and it does not accept a broker identity that differs from the daemon.
func fleetCutoverInputs(
	state ControllerState, ruled enginehost.RuledControllerConfig,
) (enginehost.FleetCutoverConfig, error) {
	if err := checkFleetCutoverInputs(state, ruled); err != nil {
		return enginehost.FleetCutoverConfig{}, err
	}
	cfg := enginehost.FleetCutoverConfig{StateDir: state.StateDir, Getenv: state.Getenv, Controller: ruled}
	cfg.Controller.Broker.Store = state.Store
	cfg.Controller.Broker.Host = state.Controller
	cfg.Controller.Broker.Clock = state.Clock
	if fi.Missing(cfg.Controller.Driver.Hosts) {
		cfg.Controller.Driver.Hosts = state.Hosts
	}
	// The warden runs its steps on the controller, in a home under the state directory, through the daemon's host resolver
	// and environment. Without a home each of its steps is refused.
	watch := &cfg.Controller.Watchdog
	if fi.Missing(watch.Hosts) {
		watch.Hosts = state.Hosts
	}
	if watch.Controller == "" {
		watch.Controller = state.Controller
	}
	if watch.Getenv == nil {
		watch.Getenv = state.Getenv
	}
	if watch.Home == nil {
		watch.Home = wardenHome(state.Hosts, state.Controller, filepath.Join(state.StateDir, "warden"))
	}
	return cfg, nil
}

// checkFleetCutoverInputs refuses the daemon values the cutover cannot derive, and the broker values it must not take
// from the ruled config.
func checkFleetCutoverInputs(state ControllerState, ruled enginehost.RuledControllerConfig) error {
	switch {
	case state.Store == nil:
		return errors.New("missing daemon store")
	case fi.Missing(state.Clock):
		return errors.New("missing daemon clock")
	case state.Controller == "":
		return errors.New("missing controller host")
	case !filepath.IsAbs(state.StateDir) || state.Getenv == nil:
		return errors.New("missing daemon home")
	case fi.Missing(state.Hosts):
		return errors.New("missing daemon host resolver")
	case state.Relay == nil:
		return errors.New("missing controller relay")
	case ruled.Broker.Store != nil || ruled.Broker.Clock != nil || ruled.Broker.Host != "":
		return errors.New("broker store, clock and host come from the daemon")
	}
	return nil
}

// fleetSessions is the part of the manager of sessions the fleet's steps stop their sessions through. *enginehost.Manager
// satisfies it, as the legacy steps' sessions do.
type fleetSessions interface {
	StartStep(ctx context.Context, step enginehost.StepSession) error
	Interrupt(ctx context.Context, id string) error
	Continue(ctx context.Context, id string, prompt enginehost.StepPrompt) error
	Release(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
}

// fleetPorts are the daemon's own ports, which the activated controller is built with before its service begins. The
// writer stores the ends of the fleet's steps, and the sessions stop the steps' sessions. hostLoad reads each host's load
// for the fleet's steps, checks and warden. owner is the warden's owner, which its notices go through, and evidence is the
// late-bound captures and gatherers the warden asks through (see lateEvidence). A nil port is left unset.
type fleetPorts struct {
	writer   *enginehost.Writer
	sessions fleetSessions
	hostLoad func(context.Context, string) (node.Load, error)
	owner    enginehost.WardenOwner
	evidence *lateEvidence
	// reviewed is the late-bound reviewed authority the activated fleet is built over (see reviewedSource).
	reviewed *reviewedSource
}

// lateEvidence hands the activated warden its captures and gatherers before startEvidence builds them. The fleet's warden
// is activated and resumed before the evidence runners exist, so a ruling that reaches a runner not yet bound is refused
// with errEvidenceUnbound instead of calling a nil runner. bind publishes the runners once they are built.
type lateEvidence struct {
	captures  atomic.Pointer[enginehost.Captures]
	gatherers atomic.Pointer[enginehost.Gatherers]
}

// errEvidenceUnbound refuses a warden ruling that needs a capture or gatherer before the evidence runners are built.
var errEvidenceUnbound = errors.New("evidence runners not built yet")

// Cancel ends the capture through the bound captures, or is refused while none are bound.
func (e *lateEvidence) Cancel(ctx context.Context, capture, reason string) error {
	captures := e.captures.Load()
	if captures == nil {
		return errEvidenceUnbound
	}
	if err := captures.Cancel(ctx, capture, reason); err != nil {
		return fmt.Errorf("cancel capture: %w", err)
	}
	return nil
}

// Ask asks the epic's gatherer through the bound gatherers, or is refused while none are bound.
func (e *lateEvidence) Ask(ctx context.Context, epic string, briefs []string, text string) error {
	gatherers := e.gatherers.Load()
	if gatherers == nil {
		return errEvidenceUnbound
	}
	if err := gatherers.Ask(ctx, epic, briefs, text); err != nil {
		return fmt.Errorf("ask gatherer: %w", err)
	}
	return nil
}

// bind publishes the captures and gatherers that startEvidence built. A nil runner stays unbound.
func (e *lateEvidence) bind(captures *enginehost.Captures, gatherers *enginehost.Gatherers) {
	e.captures.Store(captures)
	e.gatherers.Store(gatherers)
}

// fleetStartupRuled is the ruled config of the daemon's fleet start. It carries the driver's logger and the daemon's ports
// (see fleetPorts), so the fleet's steps, checks and warden are built over the same ports as the legacy ones. The judge is
// left unset, so the fleet's Steps judge the rulings (see enginehost.FleetRulingConfig.Judge), and the broker and commands
// come from the daemon's state and the cutover.
func fleetStartupRuled(logger *slog.Logger, ports fleetPorts) enginehost.RuledControllerConfig {
	ruled := enginehost.RuledControllerConfig{Driver: enginehost.FleetWardenConfig{Logger: logger}}
	if ports.writer != nil {
		ruled.Steps.Writer = ports.writer
	}
	if ports.sessions != nil {
		ruled.Steps.Sessions = ports.sessions
	}
	if ports.hostLoad != nil {
		ruled.Steps.HostLoad, ruled.Checks.HostLoad, ruled.Watchdog.HostLoad = ports.hostLoad, ports.hostLoad, ports.hostLoad
	}
	if ports.owner != nil {
		ruled.Watchdog.Owner = ports.owner
	}
	if ports.evidence != nil {
		ruled.Watchdog.Captures, ruled.Watchdog.Gatherers = ports.evidence, ports.evidence
	}
	return ruled
}

// fleetActivationRuled is the ruled config of an activated fleet: fleetStartupRuled, with its steps on the controller and
// resolving each host through hosts, the hosts that also resolve the controller's own name (see controllerOwnHostsOf).
// Each read-only step's worktree is under the step-worktrees directory of stateDir, as the legacy steps are built (see
// newSteps). Left unset, a step's host and worktree would be the local machine's and the process's own.
func fleetActivationRuled(
	logger *slog.Logger, ports fleetPorts, controller, stateDir string, hosts hostexec.Hosts,
) enginehost.RuledControllerConfig {
	ruled := fleetStartupRuled(logger, ports)
	ruled.Steps.Host, ruled.Steps.Hosts = controller, hosts
	ruled.Steps.Worktrees = filepath.Join(stateDir, "step-worktrees")
	return ruled
}

// fleetKeeper returns the fleetctl.Keeper that fleet holds, which attachHostKeeper sets, or nil when fleet is nil or holds
// no fleetctl.Keeper. The activation's connections take it, so the fleet's services reach the same Keeper as the Fleet
// service does.
func fleetKeeper(fleet *enginehost.Fleet) *fleetctl.Keeper {
	if fleet == nil {
		return nil
	}
	keeper, _ := fleet.Keeper.(*fleetctl.Keeper)
	return keeper
}

// startFleetService starts the fleet of the daemon's start. With a configured relay it activates the fleet in place of the
// legacy broker (see startActivatedFleet), with the Keeper of opts.fleet as its connection, and builds none of the legacy
// broker's node checks or steps, which the activated fleet supplies itself. With no relay it starts the legacy broker
// through startFleet, then builds its node checks and steps. host.pools is nil when the broker's restore failed, which
// leaves the gates no pools to run under. The node checks are the first component the pass reaches, so they are given the
// one value every such component gets. A failed activation is an error, and nothing falls back to the legacy broker.
func (h *sessionHost) startFleetService(
	ctx context.Context,
	opts options,
	hostName string,
	st *store.Store,
	stateDir string,
	environ []string,
	getenv func(string) string,
	hosts hostexec.Hosts,
	remotes map[string]*fleethost.Host,
	placement *enginehost.Placement,
	haiku *enginehost.Haiku,
	router enginehost.Router,
	logger *slog.Logger,
) error {
	if h.prepared.relay != nil {
		connections := ProductionConnections{Keeper: fleetKeeper(opts.fleet)}
		ports := h.daemonFleetPorts(router, remotes, logger)
		// The interpreter's pass and the fleet resolve the controller's own name through the same hosts, its Local wrapped by
		// the options, so the pass is never left without hosts.
		own := controllerOwnHostsOf(hostName, controllerLocal(opts, hostName), hosts)
		h.passHostsOf(ctx, logger, own)
		return h.startActivatedFleetOn(
			ctx, controllerOpenerOf(opts), st, hostName, stateDir, getenv, own, connections, ports,
			fleetRulingsOf(opts), logger,
		)
	}
	h.startFleet(ctx, hostName, st, stateDir, getenv, productionFleetInputs(), logger)
	h.newNodeChecks(
		st, stateDir, opts, environ, h.passHostsOf(ctx, logger, hosts), hostName,
		hostLoadOf(remotes), rootListers(remotes), logger,
	)
	h.steps = h.newSteps(
		st, opts, stateDir, environ, haiku, hostName, h.passHosts, placement, remotes, getenv, logger,
	)
	return nil
}

// startActivatedFleet starts the fleet in place of startFleet, through the relay that startSessions prepared (see
// allocateRelay). It activates the fleet through open, which is NewProductionController as ActivateFleet passes it, with
// connections, and then wires the machines of the broker and live runs that the activation published (see wireMachines).
// The fleet's services register on the prepared relay before it binds, and startRelay binds it afterwards. A failed
// activation is an error that fails the start. Nothing falls back to the legacy broker.
func (h *sessionHost) startActivatedFleet(
	ctx context.Context,
	open controllerOpener,
	st *store.Store,
	controller, stateDir string,
	getenv func(string) string,
	hosts hostexec.Hosts,
	connections ProductionConnections,
	ports fleetPorts,
	logger *slog.Logger,
) error {
	own := controllerOwnHostsOf(controller, controllerLocal(options{}, controller), hosts)
	return h.startActivatedFleetOn(ctx, open, st, controller, stateDir, getenv, own, connections, ports, nil, logger)
}

// startActivatedFleetOn is startActivatedFleet with hosts already resolving the controller's own name (see
// controllerOwnHostsOf), which startFleetService passes so the interpreter's pass and the fleet share one resolution.
// rulings, when set, replaces the driver's rulings (see fleetRulingsOf); nil leaves the driver's production default.
func (h *sessionHost) startActivatedFleetOn(
	ctx context.Context,
	open controllerOpener,
	st *store.Store,
	controller, stateDir string,
	getenv func(string) string,
	hosts hostexec.Hosts,
	connections ProductionConnections,
	ports fleetPorts,
	rulings *enginehost.FleetRulingConfig,
	logger *slog.Logger,
) error {
	if h.prepared.relay == nil {
		return errors.New("activate fleet: no relay of the hosts.toml agents is prepared")
	}
	clk := h.intervals
	if clk == nil {
		clk = clock.System{}
	}
	state := ControllerState{
		FleetInstallation: enginehost.FleetInstallation{
			Store: st, Clock: clk, Controller: controller, StateDir: stateDir, Getenv: getenv, Hosts: hosts,
		},
		Machines: h.prepared.file,
		Relay:    h.prepared.relay.Relay(),
		Reviewed: ports.reviewed,
	}
	ruled := fleetActivationRuled(logger, ports, controller, stateDir, hosts)
	if rulings != nil {
		ruled.Driver.Rulings = rulings
	}
	if _, err := activateFleet(ctx, h, open, state, connections, ruled); err != nil {
		return fmt.Errorf("activate fleet: %w", err)
	}
	h.wireMachines(st, logger)
	return nil
}

// daemonFleetPorts returns the daemon's ports for the activated fleet. The writer, the manager, the router and the remote
// hosts are all set before the fleet starts (see startSessions), so the fleet's steps, checks and warden receive the ones
// the legacy ones are built over. The warden's captures and gatherers are bound later, by startEvidence, through the
// evidence port this returns and records on h (see lateEvidence).
func (h *sessionHost) daemonFleetPorts(
	router enginehost.Router, remotes map[string]*fleethost.Host, logger *slog.Logger,
) fleetPorts {
	ports := fleetPorts{
		writer:   h.writer,
		hostLoad: hostLoadOf(remotes),
		owner:    wardenOwner{router: router, alerts: h.wardenAlerts, logger: logger},
		evidence: new(lateEvidence),
		reviewed: new(reviewedSource),
	}
	if h.manager != nil {
		ports.sessions = h.manager
	}
	h.fleetEvidence = ports.evidence
	h.reviewed = ports.reviewed
	return ports
}

// ensureFleetPrivateRoot creates the fleet's private root under stateDir, mode 0700, before the managed executor binds it.
// It never chmods an existing root: an insecure root stays as it is, and the executor's own check refuses it.
func ensureFleetPrivateRoot(stateDir string) error {
	if !filepath.IsAbs(stateDir) {
		return errors.New("create fleet private root: state directory is not absolute")
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "fleet"), 0o700); err != nil {
		return fmt.Errorf("create fleet private root: %w", err)
	}
	return nil
}

// controllerOwnHosts resolves the controller's own name to this machine's Local, which is the host the controller runs on
// (see startSessions), and every other name through hosts, the routed hosts of the hosts file.
type controllerOwnHosts struct {
	controller string
	local      hostexec.Host
	hosts      hostexec.Hosts
}

// controllerLocal is this machine as the controller's own host, wrapped by opts (see wrapHost), so administrative
// operations on the controller pass the same seam as every other host. It is the one production place the controller's
// Local is made. Options with no wrap leave it unwrapped.
func controllerLocal(opts options, controller string) hostexec.Host {
	return opts.wrapHost(controller, hostexec.NewLocal())
}

// controllerOwnHostsOf resolves the controller's name to local and every other name through hosts. A nil hosts stays nil.
func controllerOwnHostsOf(controller string, local hostexec.Host, hosts hostexec.Hosts) hostexec.Hosts {
	if hosts == nil {
		return nil
	}
	return controllerOwnHosts{controller: controller, local: local, hosts: hosts}
}

// Host returns this machine for the controller's name, and otherwise the Host that hosts gives the name.
func (h controllerOwnHosts) Host(name string) (hostexec.Host, error) {
	if name == h.controller {
		return h.local, nil
	}
	host, err := h.hosts.Host(name)
	if err != nil {
		return host, fmt.Errorf("resolve host: %w", err)
	}
	return host, nil
}

// fixedPeers lists the fixed services' peers in name order, so the daemon
// publishes the same peers on every activation.
func fixedPeers(services ControllerServices) []hostrelay.FixedPeer {
	names := make([]string, 0, len(services.Fixed))
	for name := range services.Fixed {
		names = append(names, name)
	}
	slices.Sort(names)
	peers := make([]hostrelay.FixedPeer, 0, len(names))
	for _, name := range names {
		peers = append(peers, services.Fixed[name].Peer)
	}
	return peers
}
