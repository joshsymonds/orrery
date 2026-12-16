package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// FleetMaterial accompanies FleetInvocation.Argv (exact work) and Launch
// (private envelope, never a replacement command). Source.BaseCommit is the
// verified Git comparison, not necessarily StepBase. Only a nonempty StepBase
// sets ORRERY_GATE_BASE. Delta includes deletions; Source supplies only the
// matching explicit bytes. Recheck the stored release and its postcondition;
// neither argv nor a caller-supplied proof establishes privilege.
type FleetMaterial struct {
	StepBase string
	Delta    []fleet.Edit
	Source   fleettransport.SourceInputs
	Files    []string
	Report   string
	Release  *store.ReleaseProof
}

// FleetWorkAuthority authenticates managed occurrences and listener-stamped
// shell clients (host, PID, grant selector; verify incarnation on reclaim).
type FleetWorkAuthority interface {
	fleet.Binder
	Resolve(context.Context, FleetInvocation) (FleetProvenance, error)
	Lookup(context.Context, string, int, string) (ShellSource, error)
}

// FleetSite resolves fresh private policy and endpoints for the same candidate
// as the board. Current rechecks the exact grant immediately before contact.
type FleetSite interface {
	fleet.ActiveInventory
	fleettransport.Authority
}

// FleetProvider retains the existing slot even when authority is missing.
// Protect restores occupancy on the shared broker; no bound launcher means
// observation only. The launcher carries the private authority, facts and
// guard together so the checked guard is the one surrounding the effect.
type FleetProvider struct {
	Launcher    *CapacityLauncher
	Signals     CapacitySignals
	Destruction fleettransport.DestructionVerifier
	Protect     func(context.Context, *grants.Broker) error
}

// FleetRun is private, after admission. Match Reservation to the journal and
// revalidate before effect. Readoption observes only; never call BeforeStart
// for a reattachment. Observer sees checked progress and destination pulses.
type FleetRun struct {
	Reservation grants.Reservation
	Invocation  FleetInvocation
	Verified    FleetMaterial
	Binding     fleet.Binding
	Observer    fleettransport.Observer
}

// FleetTransport owns the managed adapter over one recoverable executor.
// Stop includes scoped dump custody and requires the winning durable claim.
// Close drains local observers, never cancels or releases a remote attempt.
type FleetTransport interface {
	fleettransport.RecoverableController
	Run(context.Context, FleetRun) (fleettransport.Committed, error)
	Readopt(context.Context, fleet.Use, fleettransport.Observer) (fleettransport.Committed, error)
	Current(context.Context, string) (fleet.RunningAttempt, error)
	Stop(context.Context, fleet.AttemptClaim) (fleet.StopOutcome, error)
	Close()
}

// FleetRecovery joins broker ownership to private intents before admitting
// work. Resolve an absent retry fence from request and grant, never by name.
type FleetRecovery interface {
	grants.FleetCompletion
	Restore(context.Context, fleettransport.RecoverableController) error
	Reoffer(context.Context, FleetRetry) (fleet.AttemptFence, error)
}

// FleetProofAdapter adds only proof operations. It cannot replace Acquire,
// negotiation, the binder or the journal used by ordinary commands.
type FleetProofAdapter interface {
	ProofQueue
	ProofAuthority(context.Context, int) (ProofCaller, error)
	OpenProof(context.Context, *v1.FleetScenarioRef, string) (ProofSession, error)
}

type fleetCommandPool struct {
	*FleetIngress
	fleet.Negotiator
	fleet.Binder
	FleetProofAdapter
}

var _ FleetExecution = (*fleetCommandPool)(nil)

// FleetInstallation contains daemon inputs only. No project selects a
// factory. Store, Clock and Controller are taken from the broker config.
type FleetInstallation struct {
	Store      *store.Store
	Clock      clock.Clock
	Controller string
	StateDir   string
	Getenv     func(string) string
	Hosts      hostexec.Hosts
}

// FleetAdapters supplies the same installation and authorities to each
// attempt consumer. Owner is an existing checked connection, not a worker
// factory on the controller. Executor hooks permit signal-driven barriers.
type FleetAdapters struct {
	// Capacity is available to the proof factory only after restoration.
	Capacity CapacityControl
	FleetInstallation
	Site     FleetSite
	Work     FleetWorkAuthority
	Provider FleetProvider
	Owner    fleettransport.OwnerHandoff
	Hooks    fleettransport.Hooks
	// Reviewed is zero until composition supplies the proof adapters; the zero
	// value refuses reviewed work before any callback runs.
	Reviewed ReviewedPorts
}

// FleetFactories are independent construction seams. Construction performs
// no dispatch. Only Protect and Restore may begin recovery. Proof is optional;
// an absent adapter leaves the ordinary managed ingress intact.
type FleetFactories struct {
	Provider   func(context.Context, FleetInstallation) (FleetProvider, error)
	Inventory  func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error)
	Work       func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error)
	Completion func(context.Context, FleetAdapters, *grants.Broker) (FleetRecovery, error)
	Transport  func(context.Context, FleetAdapters, grants.FleetCompletion) (FleetTransport, error)
	Proof      func(context.Context, FleetAdapters, *CommandRuns, FleetRecovery) (FleetProofAdapter, error)
}

// FleetCutoverConfig is private to service construction, not a mode inferred
// from settings. The zero value has no authority, including on the origin.
type FleetCutoverConfig struct {
	Clients    FleetClientPorts
	Controller RuledControllerConfig
	StateDir   string
	Getenv     func(string) string
	Owner      fleettransport.OwnerHandoff
	Barrier    func(context.Context, fleettransport.Key, fleettransport.Boundary) error
	Factories  FleetFactories
	// Reviewed is copied to FleetAdapters.Reviewed. Its callbacks must be safe before composition completes their authority.
	Reviewed ReviewedPorts
}

type fleetCutover struct {
	ports     FleetAdapters
	factories FleetFactories
	recovery  FleetRecovery
}

// A failed factory may return a typed nil. Do not publish it as authority.
func missingFleetPort(port any) bool {
	value := reflect.ValueOf(port)
	switch value.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return value.IsNil()
	default:
		return false
	}
}

// OpenFleetCutover is the explicit, unselected daemon constructor. Validate
// dependencies before building anything, then use the existing single-broker
// restore and driver lifetime. No caller sees an intermediate controller.
func OpenFleetCutover(ctx context.Context, input FleetCutoverConfig) (*RuledController, error) {
	cfg, factories := input.Controller, input.Factories
	if cfg.Broker.Store == nil || missingFleetPort(cfg.Broker.Clock) || missingFleetPort(input.Owner) ||
		factories.Provider == nil || factories.Inventory == nil || factories.Work == nil ||
		factories.Completion == nil || factories.Transport == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	install := FleetInstallation{Store: cfg.Broker.Store, Clock: cfg.Broker.Clock, Controller: cfg.Broker.Host,
		StateDir: input.StateDir, Getenv: input.Getenv, Hosts: cfg.Driver.Hosts}
	provider, err := factories.Provider(ctx, install)
	if err != nil {
		return nil, fmt.Errorf("prepare protected fleet slot: %w", err)
	}
	if provider.Protect == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	site, err := factories.Inventory(ctx, install, provider)
	if err != nil {
		return nil, fmt.Errorf("prepare fleet inventory: %w", err)
	}
	if missingFleetPort(site) {
		return nil, fleet.ErrRulingsUnavailable
	}
	work, err := factories.Work(ctx, install, site)
	if err != nil {
		return nil, fmt.Errorf("prepare fleet binding: %w", err)
	}
	if missingFleetPort(work) {
		return nil, fleet.ErrRulingsUnavailable
	}
	cfg.cutover = &fleetCutover{factories: factories, ports: FleetAdapters{
		FleetInstallation: install, Site: site, Work: work, Provider: provider, Owner: input.Owner,
		Hooks: fleettransport.Hooks{Clock: install.Clock, Barrier: input.Barrier}, Reviewed: input.Reviewed,
	}}
	cfg.Ingress = FleetIngress{Binder: work, Resolve: work.Resolve, Background: cfg.Ingress.Background}
	cfg.Shell.configureCutover(&input.Clients)
	cfg.Inventory, cfg.PreStart = site.Inventory, site.BeforeUse
	return OpenRuledController(ctx, cfg)
}

func (p *ShellPools) configureCutover(clients *FleetClientPorts) {
	p.Lookup = nil
	if clients.Controller != "" {
		p.Clients = clients
	}
}

// bind runs before broker restore, while no consumer can use these ports.
func (c *fleetCutover) bind(ctx context.Context, controller *RuledController, rules *grants.RulingConfig) error {
	recovery, err := c.factories.Completion(ctx, c.ports, controller.Broker)
	if err != nil {
		return fmt.Errorf("bind fleet completion: %w", err)
	}
	if missingFleetPort(recovery) {
		return fleet.ErrRulingsUnavailable
	}
	transport, err := c.factories.Transport(ctx, c.ports, recovery)
	if err != nil {
		if !missingFleetPort(transport) {
			transport.Close()
		}
		return fmt.Errorf("bind fleet transport: %w", err)
	}
	if missingFleetPort(transport) {
		return fleet.ErrRulingsUnavailable
	}
	c.recovery = recovery
	controller.Managed.Transport, controller.Managed.Reoffer = transport, recovery.Reoffer
	rules.Stop, rules.Current = transport.Stop, transport.Current
	return nil
}

// restore runs after durable broker restore and before either driver resumes.
func (c *fleetCutover) restore(ctx context.Context, controller *RuledController, cfg *RuledControllerConfig) error {
	provider := c.ports.Provider
	if err := provider.Protect(ctx, controller.Broker); err != nil {
		return fmt.Errorf("restore fleet slot: %w", err)
	}
	cfg.Driver.ObserveOnly, cfg.Driver.Capacity, cfg.Driver.CapacitySlot = true, nil, ""
	if c.ports.StateDir != "" {
		cfg.Driver.LaunchDir = filepath.Join(c.ports.StateDir, "fleet-launches")
	}
	if launcher := provider.Launcher; launcher != nil && launcher.Authority.Slot != "" {
		// Even with no permission, reconcile reserved sessions and retain
		// legacy placeholders. Neither a missing guard nor an absent worker
		// binding can delegate this class to the names-only reconciler.
		cfg.Driver.ManagedClass, cfg.Driver.LaunchDir = launcher.Authority.Class.Name, launcher.LaunchDir
		launcher.control = &CapacityController{
			Authority: launcher.Authority, Observer: launcher, Provider: launcher, Signals: provider.Signals,
			Barrier: controller.Broker, Journal: c.ports.Store,
		}
		cfg.Driver.Capacity = launcher.control
		cfg.Driver.CapacitySlot = launcher.Authority.Slot
		cfg.Driver.ObserveOnly = !launcher.CanBind()
	}
	managed := controller.Managed
	if err := c.recovery.Restore(ctx, managed.Transport); err != nil {
		return fmt.Errorf("restore fleet attempts: %w", err)
	}
	if c.factories.Proof != nil {
		c.ports.Capacity = cfg.Driver.Capacity
		proof, proofErr := c.factories.Proof(ctx, c.ports, controller.Commands, c.recovery)
		if proofErr != nil {
			return fmt.Errorf("bind fleet proof: %w", proofErr)
		}
		if !missingFleetPort(proof) {
			controller.Commands.cfg.Pools = &fleetCommandPool{managed, c.ports.Site, c.ports.Work, proof}
		}
	}
	return nil
}
