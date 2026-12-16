package main

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// Provider is the FleetFactories.Provider method value. Only the installation
// supplies commands; only the private provider supplies authority. In particular
// a classes file is not evidence that the launcher serializes external actors.
func (inputs capacityInputs) Provider(
	ctx context.Context,
	install enginehost.FleetInstallation,
) (enginehost.FleetProvider, error) {
	if install.Store == nil || install.Clock == nil || install.Getenv == nil {
		return enginehost.FleetProvider{}, fleet.ErrCapacityUnavailable
	}
	file, err := loadHostsFile(install.Getenv)
	if err != nil {
		return enginehost.FleetProvider{}, fleet.ErrCapacityUnavailable
	}
	classes, reason := loadClassesOf(install.Getenv, file)
	return inputs.prepare(ctx, install, classes, reason), nil
}

// Construction is passive. Protect runs once, after grants restore, before
// either driver resumes. Keep the broker private to this installation.
type privateCapacity struct {
	install enginehost.FleetInstallation
	inputs  capacityInputs
	class   hosts.Class
	broker  *grants.Broker
}

func (p *privateCapacity) protect(ctx context.Context, broker *grants.Broker, classes []hosts.Class,
	reason string, head fleet.CapacitySnapshot,
) error {
	if broker == nil || p.broker != nil {
		return fleet.ErrCapacityUnavailable
	}
	stored, err := p.install.Store.FleetHosts(ctx)
	if err != nil {
		return fleet.ErrCapacityUnavailable
	}
	broker.SetStoredInstances(stored)
	if head.Slot != "" {
		// Other factories and broker restoration ran since preparation. Close
		// on the latest durable target, never an earlier permit or name.
		history, readErr := p.install.Store.ReadCapacity(ctx, head.Slot)
		if readErr != nil {
			return fleet.ErrCapacityUnavailable
		}
		if n := len(history.Entries); n != 0 {
			head = history.Entries[n-1].After
		}
		owners, closeErr := broker.CloseCapacity(head)
		if closeErr != nil || !owners.Occupancy.Complete || !owners.Closed {
			return fleet.ErrCapacityUnavailable
		}
	}
	broker.SetClasses(classes, reason)
	p.broker = broker
	return nil
}

func (inputs capacityInputs) prepare(ctx context.Context, install enginehost.FleetInstallation,
	classes []hosts.Class, reason string,
) enginehost.FleetProvider {
	histories, err := install.Store.ReclaimCapacity(ctx)
	head, ok := restoreBinding(&inputs, histories, classes)
	if err != nil || !ok {
		classes = slices.DeleteFunc(slices.Clone(classes), hosts.Class.Launched)
		reason = "capacity restoration unavailable; launched classes closed"
		head = fleet.CapacitySnapshot{}
	}
	class, _ := classNamed(classes, head.Class)
	// Preparation has no controller relay, so no authorized origin can open the
	// equipment exchange here. The guest stays unmeasured and held, never probed
	// through an unauthenticated route.
	bindSpotReader(&inputs, install, class, nil)
	binding := &privateCapacity{install: install, inputs: inputs, class: class}
	provider := enginehost.FleetProvider{
		Signals: enginehost.CapacitySignals{Now: install.Clock.Now, Publish: binding.publish},
		Protect: func(ctx context.Context, broker *grants.Broker) error {
			return binding.protect(ctx, broker, classes, reason, head)
		},
	}
	if head.Slot == "" {
		return provider
	}
	pin := inputs.authority
	launcher := &enginehost.CapacityLauncher{Authority: pin, Class: class, Hosts: install.Hosts,
		Now: install.Clock.Now, Facts: inputs.facts, Guard: inputs.guard}
	if install.StateDir != "" {
		launcher.LaunchDir = filepath.Join(install.StateDir, "fleet-launches")
	}
	provider.Launcher = launcher
	// An incomplete binding still protects the saved identity and holder. Do
	// not join partial or mismatched authority to a persisted slot.
	if reason != "" || !launcher.CanBind() {
		launcher.Authority.Inventory, launcher.Facts, launcher.Guard = nil, nil, nil
		return provider
	}
	// Pin values, not pointers into a mutable provider report.
	budget, most := *pin.Class.BudgetUSD, class.Most
	launcher.Authority.Class.BudgetUSD, launcher.Authority.Class.Most = &budget, &most
	launcher.Authority.Class.Reach = slices.Clone(class.Reach)
	launcher.Facts, launcher.Guard = binding, binding.guard
	if inputs.source != nil {
		launcher.BeforeIssue = binding.beforeIssue
		launcher.InterventionGuard = inputs.guard
	}
	if inputs.destruction != nil {
		provider.Destruction = binding
	}
	return provider
}

// Re-read the private class even under the guard. Inventory also checks the
// live reach, budget, boot and provider against independent controller records;
// it does not contain argv, address or the launch time limit.
func (p *privateCapacity) ObserveCapacity(
	ctx context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	if p.broker == nil || ctx.Err() != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	file, err := hosts.Load(p.install.Getenv)
	if err != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	classes, err := hosts.LoadClasses(p.install.Getenv, file)
	current, found := classNamed(classes, head.Class)
	if err != nil || !found || !reflect.DeepEqual(p.class, current) {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	obs, err := p.inputs.facts.ObserveCapacity(ctx, head)
	if err != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	obs.DenialReason = ""
	return obs, nil
}

// The journal reserves this slot across disconnects. Manual users of the
// launcher do not participate in the controller barrier.
func (p *privateCapacity) guard(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
	if p.broker == nil || ctx.Err() != nil {
		return fleet.ErrCapacityUnavailable
	}
	return p.inputs.guard(ctx, op, func() error {
		if !enginehost.CurrentCapacityIntent(ctx, p.install.Store, p.broker, op) {
			return fleet.ErrCapacityUnavailable
		}
		return issue()
	})
}

// The inventory read may itself have taken time. Recheck the journal and
// broker after it, and veto a purchase if an independent caller has already
// occupied the slot. The remote launcher compares retirement coordinates.
func (p *privateCapacity) beforeIssue(ctx context.Context, op fleet.CapacityOperation) bool {
	if op.Action != fleet.CapacityRetire {
		names, err := (enginehost.LauncherLister{Hosts: p.install.Hosts}).List(ctx, p.class)
		if err != nil || len(names) != 0 {
			return false
		}
	}
	return enginehost.CurrentCapacityIntent(ctx, p.install.Store, p.broker, op)
}

// A transport failure is not a destruction receipt. Require both a controller
// fence for this owned boot and independent fresh disposal evidence for it.
func (p *privateCapacity) VerifyDestroyed(
	ctx context.Context,
	machine *fleetv1.FleetMachine,
) (fleettransport.Destruction, error) {
	var none fleettransport.Destruction
	if !p.fenced(ctx, machine) {
		return none, fleet.ErrCapacityUnavailable
	}
	proof, err := p.inputs.destruction.VerifyDestroyed(ctx, proto.CloneOf(machine))
	fresh, now := proof.Freshness, p.install.Clock.Now()
	if err != nil || !proto.Equal(machine, proof.Machine) || !fresh.Authenticated || fresh.ObservedAt.IsZero() ||
		now.Before(fresh.ObservedAt) || !now.Before(fresh.ValidUntil) || proof.Evidence.GetArtifactId() == "" {
		return none, fleet.ErrCapacityUnavailable
	}
	return proof, nil
}

func (p *privateCapacity) fenced(ctx context.Context, machine *fleetv1.FleetMachine) bool {
	if p.broker == nil || machine.GetMachineId() == "" || machine.GetIncarnation() == "" {
		return false
	}
	history, err := p.install.Store.ReadCapacity(ctx, p.inputs.authority.Slot)
	if err != nil || len(history.Entries) == 0 {
		return false
	}
	head := history.Entries[len(history.Entries)-1].After
	return head.Class == p.class.Name && head.Launcher == p.class.Launcher && slices.ContainsFunc(head.Fenced,
		func(id fleet.CapacityIdentity) bool { return id.ProviderID != "" && proto.Equal(id.Machine, machine) })
}

// spotPremeasure is the production reach to a launched guest whose machine is
// not yet known. Measure reads the guest through an authorized origin, and
// Workers supplies the inventory for the machine it measured. Both are set
// together, or neither is used.
type spotPremeasure struct {
	Measure func(context.Context, fleetinstall.PremeasureIdentity) (coldOrigin, error)
	Workers func(fleet.Authority) fleet.InventoryReader
}

// bindSpotReader installs the spot reader for the class. Premeasure is nil
// unless the caller holds a controller relay and an authorized origin, in which
// case the reader keeps its journal-only binding and stays unmeasured.
func bindSpotReader(
	inputs *capacityInputs,
	install enginehost.FleetInstallation,
	class hosts.Class,
	premeasure *spotPremeasure,
) {
	if source := inputs.source; source != nil && inputs.guard != nil && inputs.authority.Class.BudgetUSD != nil &&
		reflect.DeepEqual(source.Class, class) && install.Hosts != nil {
		host, hostErr := install.Hosts.Host(class.Launcher)
		if hostErr == nil && host != nil {
			reader := &spotAuthority{
				spotSource: *source,
				Host:       host,
				Now:        install.Clock.Now,
				Journal:    install.Store,
				inventory:  inputs.authority.Inventory,
				slot:       inputs.authority.Slot,
				budget:     *inputs.authority.Class.BudgetUSD,
			}
			if premeasure != nil && premeasure.Measure != nil && premeasure.Workers != nil {
				reader.measure, reader.workers = premeasure.Measure, premeasure.Workers
			}
			reader.measureNow = inputs.measure
			inputs.facts, inputs.destruction = reader, reader
		}
	}
}
