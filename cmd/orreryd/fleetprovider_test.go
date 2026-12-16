package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// Change facts only after reservation, inside the provider's exclusion. The
// underlying host double rejects a command outside that same exclusion.
type bindingProbe struct {
	*spotProvider
	change  func(*fleet.CapacityObservation)
	proof   fleettransport.Destruction
	hourly  *float64
	checked int
}

func (p *bindingProbe) ObserveCapacity(
	ctx context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	obs, err := p.spotProvider.ObserveCapacity(ctx, head)
	if len(obs.Provider.Instances) == 1 {
		obs.Provider.Instances[0].HourlyUSD = p.hourly
	}
	if p.guarded != nil {
		p.checked++
		if p.change != nil {
			p.change(&obs)
		}
	}
	return obs, err
}

func (p *bindingProbe) VerifyDestroyed(context.Context, *fleetv1.FleetMachine) (fleettransport.Destruction, error) {
	return p.proof, nil
}

func providerInstallation(s *spotTest) enginehost.FleetInstallation {
	return enginehost.FleetInstallation{Store: s.st, Clock: s.clock, Controller: classesWiringHost,
		StateDir: filepath.Dir(s.path), Hosts: hostexec.Map{classesWiringHost: s.spotProvider},
		Getenv: func(key string) string {
			if key == "XDG_CONFIG_HOME" {
				return s.config
			}
			return ""
		}}
}

// Exercise the factory directly against a restored ruled broker. Drive the
// controller synchronously to inject changes between observation and issue.
func bindProvider(s *spotTest) (enginehost.FleetProvider, enginehost.CapacityView) {
	s.t.Helper()
	ctx := s.t.Context()
	install := providerInstallation(s)
	provider, err := s.inputs.Provider(ctx, install)
	if err != nil || provider.Launcher == nil {
		s.t.Fatalf("provider not prepared: %v", err)
	}
	broker := grants.NewBroker(grants.Config{Host: install.Controller, Clock: s.clock, Store: s.st,
		Rulings: &grants.RulingConfig{Journal: s.st}})
	s.t.Cleanup(func() { broker.Close(); s.h = nil })
	if err := broker.Restore(ctx); err != nil {
		s.t.Fatal(err)
	}
	if err := provider.Protect(ctx, broker); err != nil {
		s.t.Fatal(err)
	}
	launcher := provider.Launcher
	s.h = &sessionHost{broker: broker, intervals: s.clock, capacity: &enginehost.CapacityController{
		Authority: launcher.Authority, Observer: launcher, Provider: launcher,
		Journal: s.st, Barrier: broker, Signals: provider.Signals,
	}}
	views, err := s.h.capacity.Resume(ctx)
	if err != nil || len(views) != 1 {
		s.t.Fatalf("resume: %v views=%d", err, len(views))
	}
	return provider, views[0]
}

func bindingRuling(view enginehost.CapacityView, action fleet.CapacityAction) fleet.CapacityRuling {
	return fleet.CapacityRuling{Board: view.Board, Target: view.Snapshot.Target, Action: action,
		RulingID: fmt.Sprintf("binding-%d", view.Board.Revision), Reason: "synthetic demand"}
}

func applyBinding(s *spotTest, view enginehost.CapacityView, action fleet.CapacityAction) enginehost.CapacityView {
	s.t.Helper()
	if !slices.Contains(view.Actions, action) {
		s.t.Fatalf("%s not offered: %v %s", action, view.Actions, view.Fault)
	}
	next, err := s.h.capacity.Apply(s.t.Context(), bindingRuling(view, action))
	if err != nil {
		s.t.Fatalf("%s: %v", action, err)
	}
	return next
}

func TestFleetR9_ProviderBinding(t *testing.T) {
	t.Run("restore-before-issue", testProviderRestore)
	t.Run("guarded-issue-duplicate-refusal-and-drain", testProviderGuard)
	t.Run("interruption-independent-destruction", testProviderInterruption)
	t.Run("busy-at-guard", func(t *testing.T) {
		s := newSpotTest(t)
		s.inputs.guard = func(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
			return s.guard(ctx, op, func() error {
				if op.Action == fleet.CapacityRetire {
					s.h.broker.SetStoredInstances([]store.FleetHost{{Class: s.class.Name,
						Name: "unresolved-holder", State: store.FleetHostLaunching}})
				}
				return issue()
			})
		}
		_, initial := bindProvider(s)
		view := applyBinding(s, initial, fleet.CapacityLaunch)
		view = applyBinding(s, view, fleet.CapacityRetire)
		if s.retired != 0 || !view.Snapshot.Draining || len(view.Owners.Occupancy.Unresolved) != 1 {
			t.Fatalf("racing reservation ignored: %v", s.calls)
		}
		t.Logf("holder at guarded issue: %s retirements=%d", view.Owners.Occupancy.Unresolved[0].Name, s.retired)
	})
	t.Run("unbound-fixed-route-preserved", testUnboundProvider)
	t.Run("private-class-changed-at-issue", func(t *testing.T) {
		s := newSpotTest(t)
		s.inputs.guard = func(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
			return s.guard(ctx, op, func() error {
				writeRoutingFile(t, filepath.Join(s.config, "orrery", "classes.toml"), classesWiringGates)
				return issue()
			})
		}
		_, initial := bindProvider(s)
		view := applyBinding(s, initial, fleet.CapacityLaunch)
		if view.Fault == "" || view.Snapshot.Pending == nil || s.purchases != 0 {
			t.Fatalf("changed launcher or limit used: %v", s.calls)
		}
	})
	for name, change := range map[string]func(*fleet.CapacityObservation){
		"changed-positive-balance": func(obs *fleet.CapacityObservation) { obs.Provider.BudgetRemaining = proto.Float64(2) },
		"uncertain-occupancy":      func(obs *fleet.CapacityObservation) { obs.Provider.Uncertain = true },
		"pending-not-in-list": func(obs *fleet.CapacityObservation) {
			obs.Provider.Instances = []fleet.Instance{{ID: "starting", Pending: true}}
		},
		"missing-coverage": func(obs *fleet.CapacityObservation) { obs.ThroughRevision-- },
		"shutdown":         func(obs *fleet.CapacityObservation) { obs.SafetyShutdown = true },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSpotTest(t)
			p := &bindingProbe{spotProvider: s.spotProvider, change: change}
			s.inputs.facts = p
			_, initial := bindProvider(s)
			view := applyBinding(s, initial, fleet.CapacityLaunch)
			if view.Fault == "" || p.checked != 1 || s.purchases != 0 || s.retired != 0 {
				t.Fatalf("changed facts authorized an effect: %q %v", view.Fault, s.calls)
			}
			t.Logf("inside guard checks=%d purchases=%d: %s", p.checked, s.purchases, view.Fault)
		})
	}
}

// Only the provider, recovery and drive are active during this startup. Any
// attempt to execute work on the unused site or transport fails the test.
type restoreSite struct{ enginehost.FleetSite }
type restoreWork struct{ enginehost.FleetWorkAuthority }
type restoreOwner struct{ fleettransport.OwnerHandoff }
type restoreTransport struct{ enginehost.FleetTransport }

func (restoreTransport) Close() {}

type restoreCapacity struct {
	enginehost.FleetRecovery
	broker *grants.Broker
}

func (r *restoreCapacity) Restore(ctx context.Context, _ fleettransport.RecoverableController) error {
	owners, err := r.broker.CapacityOwners(spotKey)
	if err != nil || !owners.Closed || !owners.Occupancy.Complete || len(owners.Occupancy.Unresolved) != 1 ||
		owners.Occupancy.Unresolved[0].Name != "legacy-pending" {
		return errors.New("attempt recovery before reservation and barrier restore")
	}
	return r.broker.Raise(ctx, fleet.Reason{Lane: fleet.Distress, Cause: "restore", Explanation: "check holder"})
}

func testProviderRestore(t *testing.T) {
	s := newSpotTest(t)
	s.timeout = "after"
	_, initial := bindProvider(s)
	pending := applyBinding(s, initial, fleet.CapacityLaunch).Snapshot.Pending
	if pending == nil || s.purchases != 1 {
		t.Fatal("missing ambiguous launch")
	}
	s.h.broker.Close()
	s.st = reopenPaneStore(t, s.st, s.path)
	if err := s.st.PutFleetHost(t.Context(), store.FleetHost{Class: s.class.Name, Name: "legacy-pending",
		State: store.FleetHostLaunching, Listed: s.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	s.calls = nil
	install := providerInstallation(s)
	recovery := &restoreCapacity{}
	before := s.head().Revision
	entered := make(chan bool, 1)
	judge := func(ctx context.Context, _ fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
		history, err := install.Store.ReadCapacity(ctx, spotKey)
		entered <- err == nil && int64(len(history.Entries)) > before
		<-ctx.Done()
		return fleet.Batch{}, ctx.Err()
	}
	cfg := enginehost.FleetCutoverConfig{
		StateDir: install.StateDir, Getenv: install.Getenv, Owner: restoreOwner{},
		Controller: enginehost.RuledControllerConfig{
			Broker: grants.Config{Store: s.st, Host: install.Controller},
			Driver: enginehost.FleetWardenConfig{Rulings: &enginehost.FleetRulingConfig{Judge: judge}},
		},
		Factories: enginehost.FleetFactories{
			Provider: s.inputs.Provider,
			Inventory: func(context.Context, enginehost.FleetInstallation, enginehost.FleetProvider) (enginehost.FleetSite, error) {
				return restoreSite{}, nil
			},
			Work: func(context.Context, enginehost.FleetInstallation, enginehost.FleetSite) (enginehost.FleetWorkAuthority, error) {
				return restoreWork{}, nil
			},
			Completion: func(_ context.Context, _ enginehost.FleetAdapters, broker *grants.Broker) (enginehost.FleetRecovery, error) {
				recovery.broker = broker
				return recovery, nil
			},
			Transport: func(context.Context, enginehost.FleetAdapters, grants.FleetCompletion) (enginehost.FleetTransport, error) {
				return restoreTransport{}, nil
			},
		},
	}
	s.h = &sessionHost{controllerHosts: install.Hosts, intervals: s.clock}
	controller, err := s.h.OpenFleetRuntime(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	if !<-entered {
		t.Fatal("judgment before recovered capacity was journaled")
	}
	head := s.head()
	if recovery.broker != controller.Broker || head.Pending == nil || head.Pending.OperationID != pending.OperationID ||
		!slices.Equal(s.calls, []string{"reattach", "reattach", "list"}) || s.purchases != 1 || s.retired != 0 {
		t.Fatalf("lost holder or replayed ambiguous purchase: %v", s.calls)
	}
	t.Logf(
		"shared broker restored legacy reservation and pending launch before judgment: %v purchases=%d",
		s.calls,
		s.purchases,
	)
}

func testProviderGuard(t *testing.T) {
	s := newSpotTest(t)
	p := &bindingProbe{spotProvider: s.spotProvider}
	s.inputs.facts = p
	// Supply the boot and ceiling independently, not by copying a list result.
	s.inputs.authority.Inventory = fleetinventory.Reader{
		Getenv: providerInstallation(s).Getenv, Store: store.NewReader(s.path),
		Trust: fleetinventory.Trust{BudgetsUSD: map[string]float64{"gates": 5},
			Bindings: []fleet.Authority{{Name: "route", Worker: true, LaunchedClass: "gates",
				Machine: &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "boot-1"}}}},
	}
	var duplicates int
	var redelivery bool
	s.inputs.guard = func(ctx context.Context, op fleet.CapacityOperation, issue func() error) error {
		if redelivery {
			s.guarded = &op
			defer func() { s.guarded = nil }()
			return issue()
		}
		return s.guard(ctx, op, func() error {
			err := issue()
			if !errors.Is(issue(), fleet.ErrCapacityUnavailable) {
				t.Fatal("guard callback issued twice")
			}
			duplicates++
			return err
		})
	}
	provider, initial := bindProvider(s)
	view := applyBinding(s, initial, fleet.CapacityLaunch)
	instances := view.Snapshot.Observation.Provider.Instances
	if view.Snapshot.Target.ProviderID != "spot-1" || len(instances) != 1 || instances[0].HourlyUSD != nil ||
		!provider.Launcher.CanBind() || s.purchases != 1 || s.guarded != nil {
		t.Fatal("lost identity, price uncertainty or guard lifetime")
	}
	_, err := s.h.capacity.Apply(t.Context(), bindingRuling(initial, fleet.CapacityLaunch))
	if !errors.Is(err, fleet.ErrCapacityUnavailable) {
		t.Fatalf("duplicate ruling: %v", err)
	}
	p.hourly = proto.Float64(0.42)
	view = applyBinding(s, view, fleet.CapacityReuse)
	if view.Snapshot.PlacementOpen || view.Fault == "" {
		t.Fatal("changed quote opened placement without new judgment")
	}
	view = applyBinding(s, view, fleet.CapacityReuse)
	if !view.Snapshot.PlacementOpen {
		t.Fatal("fresh reuse decision did not open placement")
	}
	view = applyBinding(s, view, fleet.CapacityDrain)
	owners, err := s.h.broker.CapacityOwners(spotKey)
	if err != nil || !owners.Closed || !view.Snapshot.Draining || view.Snapshot.PlacementOpen {
		t.Fatal("drain did not close shared placement")
	}
	p.change = func(obs *fleet.CapacityObservation) { obs.Target.ProviderID = "other-provider-id" }
	view = applyBinding(s, view, fleet.CapacityRetire)
	if s.retired != 0 || view.Snapshot.Pending == nil || !view.Snapshot.Draining || p.checked != 2 || duplicates != 2 {
		t.Fatalf("retirement after identity changed, or callback replay: %v", s.calls)
	}
	redelivery, p.change = true, nil
	_, err = provider.Launcher.Dispatch(t.Context(), *view.Snapshot.Pending, *view.Snapshot.Observation)
	if !errors.Is(err, fleet.ErrCapacityUnavailable) || s.retired != 0 || p.checked != 2 {
		t.Fatalf("superseded intent issued: %v", err)
	}
	t.Logf("guard checks=%d duplicate callbacks refused=%d peak=%d changed identity left drain=%t retirements=%d",
		p.checked, duplicates, s.peak, view.Snapshot.Draining, s.retired)
}

func testProviderInterruption(t *testing.T) {
	s := newSpotTest(t)
	p := &bindingProbe{spotProvider: s.spotProvider}
	s.inputs.destruction = p
	provider, initial := bindProvider(s)
	view := applyBinding(s, initial, fleet.CapacityLaunch)
	machine := view.Snapshot.Target.Machine
	now := s.clock.Now()
	p.proof = fleettransport.Destruction{Machine: machine,
		Freshness: fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Hour), Authenticated: true},
		Evidence:  &fleetv1.FleetEvidence{ArtifactId: "provider-receipt", Sha256: strings.Repeat("a", 64)}}
	refuse := func() {
		t.Helper()
		_, err := provider.Destruction.VerifyDestroyed(t.Context(), machine)
		if !errors.Is(err, fleet.ErrCapacityUnavailable) {
			t.Fatalf("accepted unsupported disposal: %v", err)
		}
	}
	s.hidden = true
	check := enginehost.CapacityCheck{Slot: spotKey}
	uncertain, err := s.h.capacity.View(t.Context(), check)
	if err != nil || uncertain.Fault == "" || len(uncertain.Snapshot.Fenced) != 0 {
		t.Fatal("empty list alone fenced the boot")
	}
	refuse()
	s.box = fleet.CapacityIdentity{}
	lost, err := s.h.capacity.View(t.Context(), check)
	if err != nil || len(lost.Snapshot.Fenced) != 1 || lost.Snapshot.Target.Machine != nil {
		t.Fatal("covered interruption did not fence the boot")
	}
	p.proof.Machine = &fleetv1.FleetMachine{MachineId: machine.MachineId, Incarnation: "replacement"}
	refuse()
	p.proof.Machine = machine
	proof, err := provider.Destruction.VerifyDestroyed(t.Context(), machine)
	if err != nil || proof.Evidence.GetArtifactId() != "provider-receipt" || s.purchases != 1 || s.retired != 0 {
		t.Fatalf("proof or effect count: %v %v", err, s.calls)
	}
	s.clock.seconds.Add(3600)
	refuse()
	t.Logf(
		"empty list inconclusive; fenced %s with independent %s; wrong boot and expired proof refused",
		machine.Incarnation,
		proof.Evidence.ArtifactId,
	)
}

func testUnboundProvider(t *testing.T) {
	s := newSpotTest(t)
	writeRoutingFile(t, filepath.Join(s.config, "orrery", "hosts.toml"), classesWiringHosts+`
[[hosts]]
name = "fixed"
address = "fixed.example.test:7443"
`)
	writeRoutingFile(t, filepath.Join(s.config, "orrery", "classes.toml"), classesWiringGates+`
[[classes]]
name = "workstations"
address = "{name}.example.test:7443"
hosts = ["fixed"]
reach = ["ultraviolet"]
`)
	install := providerInstallation(s)
	unbound, err := productionFleetInputs().Provider(t.Context(), install)
	if err != nil || unbound.Launcher != nil || unbound.Destruction != nil {
		t.Fatalf("manufactured a slot from configured launch argv: %v", err)
	}
	// The configured class now permits two. The private pin permits only one.
	provider, view := bindProvider(s)
	status := s.h.broker.Status()
	if provider.Launcher.Guard != nil || !view.Owners.Closed || len(s.calls) != 0 || len(status.Classes) != 2 ||
		!slices.Equal(status.Classes[1].Hosts, []string{"fixed"}) {
		t.Fatal("invalid binding opened placement or removed fixed route")
	}
	t.Logf(
		"configured most=%d slot closed=%t fixed=%v effects=%d",
		status.Classes[0].Most,
		view.Owners.Closed,
		status.Classes[1].Hosts,
		len(s.calls),
	)
}

// guestLauncher is the synthetic launcher host for one pending launch. It answers
// the class list, the operation record and the box sample, and nothing else.
type guestLauncher struct {
	hostexec.Host
	listArgv []string
	names    string
	record   spotRecord
	sample   spotSample
}

func (g *guestLauncher) Command(_ context.Context, c hostexec.CommandCall) ([]byte, error) {
	switch {
	case slices.Equal(c.Argv, g.listArgv):
		return []byte(g.names + "\n"), nil
	case len(c.Argv) == 3 && c.Argv[1] == "operation" && c.Argv[2] == g.record.Operation:
		return json.Marshal(g.record)
	case len(c.Argv) > 0 && c.Argv[0] == "bash":
		return json.Marshal(g.sample)
	}
	return nil, fleet.ErrCapacityUnavailable
}

// A pending guest is measured only through the measurement the installed services
// publish. It is read when the launcher observes, not when the provider is built.
func TestFleetSpotPremeasureThroughConfigure(t *testing.T) {
	const machine = "0123456789abcdef0123456789abcdef"
	const boot = "11111111-2222-3333-4444-555555555555"
	good := coldOrigin{Machine: machine, KernelBoot: boot, Incarnation: "us-west-2/i-1"}
	ctx := t.Context()

	b := newSpotBoundary(t)
	install := providerInstallation(b.spotTest)
	file, err := hosts.Load(install.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	classes, err := hosts.LoadClasses(install.Getenv, file)
	if err != nil {
		t.Fatal(err)
	}
	class := classes[0]
	// A real pending launch: the operation names the guest, but no machine is bound yet.
	coldCommitOn(t, b.st, spotKey, class.Name, class.Launcher, "launch-1", coldR9Launch)
	history, err := b.st.ReadCapacity(ctx, spotKey)
	if err != nil || len(history.Entries) != 1 {
		t.Fatalf("journal: %v entries=%d", err, len(history.Entries))
	}
	head := history.Entries[0].After
	if head.Pending == nil || head.Target.Machine != nil {
		t.Fatalf("journal head is not a pending unbound launch: %+v", head)
	}
	name := head.Target.Name
	guest := pendingGuest(good, good)
	launcher := &guestLauncher{
		listArgv: class.List, names: name,
		record: spotRecord{Operation: head.Pending.OperationID, Action: "launch", Events: []spotEvent{
			{phaseIssuing, "us-west-2", name, "", "tok"},
			{phaseLaunched, "us-west-2", name, "i-1", "tok"},
			{phaseReady, "us-west-2", name, "i-1", ""},
		}},
		sample: spotSample{Limit: "5", Spent: "2", Boxes: []spotBox{
			{
				Region:   "us-west-2",
				Name:     name,
				Instance: "i-1",
				Token:    "tok",
				State:    stateRunning,
				Market:   "spot",
				Price:    "1.5",
			},
		}},
	}
	install.Hosts = hostexec.Map{class.Launcher: launcher}

	// Configure the installed services, build the provider as the daemon does,
	// then publish the snapshot and observe. snapshot stands in for ControllerServices.
	observe := func(t *testing.T, publish func(*ControllerServices)) fleet.CapacityObservation {
		t.Helper()
		h := newInstalledHome(t)
		s := h.services
		s.Provider = fleetinstall.Provider{Slot: spotKey, Class: class, Inventory: b.spotProvider,
			BudgetUSD: 5, MaxAge: time.Minute}
		s.SSHExecutable = "/service/ssh"
		s.Spot = func(context.Context, fleet.Authority) (*fleetinstall.SpotRoute, error) {
			return nil, fleet.ErrCapacityUnavailable
		}
		// The first generation is the installed services as production publishes
		// them. Only the measurement is withheld until publish adds it.
		var snapshot ControllerServices
		snapshot.InstalledServices = s
		s.current = func() ControllerServices { return snapshot }
		cfg := enginehost.FleetCutoverConfig{}
		cfg.Controller.Broker.Store = b.st
		cfg.Controller.Broker.Clock = install.Clock
		if err := s.Configure(ctx, &cfg); err != nil {
			t.Fatal(err)
		}
		provider, err := cfg.Factories.Provider(ctx, install)
		if err != nil || provider.Launcher == nil {
			t.Fatalf("provider: %v", err)
		}
		broker := grants.NewBroker(grants.Config{Host: install.Controller, Clock: b.clock, Store: b.st,
			Rulings: &grants.RulingConfig{Journal: b.st}})
		t.Cleanup(broker.Close)
		if err := broker.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		if err := provider.Protect(ctx, broker); err != nil {
			t.Fatalf("protect: %v", err)
		}
		publish(&snapshot)
		obs, err := provider.Launcher.ObserveCapacity(ctx, head)
		if err != nil {
			t.Fatalf("observe: %v", err)
		}
		return obs
	}

	t.Run("unpublished-stays-held", func(t *testing.T) {
		obs := observe(t, func(*ControllerServices) {})
		if obs.OwnershipVerified || obs.Target.Machine != nil ||
			len(guest.probes) != 0 || len(guest.workers) != 0 {
			t.Fatalf("guest owned without a published measurement: %+v probes=%d", obs, len(guest.probes))
		}
	})
	t.Run("published-after-provider-is-measured", func(t *testing.T) {
		guest = pendingGuest(good, good)
		obs := observe(t, func(snapshot *ControllerServices) {
			snapshot.measure = &spotPremeasure{Measure: guest.measure, Workers: guest.worker}
		})
		if !obs.OwnershipVerified || obs.Provider.Uncertain || obs.Target.Machine.GetMachineId() != machine ||
			obs.Target.Name != name || obs.Target.Machine.GetIncarnation() != "us-west-2/i-1" {
			t.Fatalf("published measurement did not bind the guest: %+v", obs)
		}
		if len(guest.probes) != 2 || guest.probes[0] != guest.probes[1] ||
			guest.probes[0].JournalRevision != head.Revision ||
			guest.probes[0].LaunchOperation != head.Pending.OperationID {
			t.Fatalf("probe identity %+v", guest.probes)
		}
		if len(guest.workers) != 1 || guest.workers[0].Name != name || guest.workers[0].LaunchedClass != class.Name ||
			guest.workers[0].Machine.GetMachineId() != machine {
			t.Fatalf("inventory not supplied with the measured machine: %+v", guest.workers)
		}
	})
}
