package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// gatedHost holds a peer's probes until its gate opens, so a discovery pass
// cannot publish before the test has configured the controller-only generation.
type gatedHost struct {
	hostexec.Host
	gate <-chan struct{}
}

func (g gatedHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.Host.ReadFile(ctx, path)
}

func (g gatedHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	select {
	case <-g.gate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return g.Host.Command(ctx, call)
}

// TestFleetLiveConfigureFollowsPublishedGeneration configures the first,
// controller-only generation before discovery publishes the verified fixed
// generation. The configured factories must then resolve the published policy
// on each use. The first generation's reader rejects once policy.json rotates.
func TestFleetLiveConfigureFollowsPublishedGeneration(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	repo, code, _, _ := publicationProjects(t, h)
	checkout := policyFixture{repo: repo, host: hostexec.NewLocal()}
	checkout.git(t, "checkout", "-q", "--detach", code)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	h.Files["hosts.toml"] = strings.ReplaceAll(h.Files["hosts.toml"], "lab.invalid", "127.0.0.2")
	check(os.WriteFile(filepath.Join(h.Config, "hosts.toml"), []byte(h.Files["hosts.toml"]), 0600))
	machines, err := hosts.Load(h.Getenv)
	check(err)
	runtime, commit := installedArtifacts(t)
	accepted, err := runtime.Release(ctx)
	check(err)
	exe := func() (string, error) { return filepath.Join(accepted.Output, "bin/orreryd"), nil }
	release := func(call context.Context) (fi.RuntimeRelease, error) {
		return fi.ReleaseOutput(call, accepted.Output, commit)
	}

	gate := make(chan struct{})
	worker := publicationHost{&productionOrigin{Host: hostexec.NewLocal(), machine: "lab", boot: "boot-lab"}, h}
	state := ControllerState{
		Machines: machines,
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Controller: "control",
			Clock:      heldClock{at: h.At},
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts: hostexec.Map{
				"lab": gatedHost{Host: worker, gate: gate},
				"desk": &productionOrigin{
					Host:    hostexec.NewLocal(),
					machine: h.Origin.Binding.Machine.MachineId,
					boot:    h.Origin.Binding.BootID,
				},
				"control": &productionOrigin{Host: hostexec.NewLocal(), machine: "control", boot: "controller-boot"},
			},
		},
	}
	connections := ProductionConnections{
		Release: release,
		Channel: func(_ context.Context, name string) (fleetinventory.Channel, error) {
			if name == "desk" {
				return h.Origin, nil
			}
			return nil, fi.ErrApprovalAbsent
		},
	}
	live, cancel := context.WithCancel(ctx)
	who := new(publicationWho)
	relay, err := hostrelay.Listen(live, hostrelay.Config{
		WhoIs:   who,
		Secret:  "synthetic-service-secret",
		Address: "127.0.0.1:0",
		Hosts:   machines.Hosts,
		Handler: http.NotFoundHandler(),
	})
	check(err)
	state.Relay = relay
	who.address = relay.Addr().String()
	stopped := make(chan error, 1)
	go func() { stopped <- relay.Serve(live) }()
	t.Cleanup(func() { cancel(); check(<-stopped) })

	first, err := productionController(live, state, connections, exe)
	check(err)
	if len(first.Fixed) != 0 || len(first.Tools) != 0 {
		t.Fatalf("first generation is not controller-only: fixed=%d tools=%d", len(first.Fixed), len(first.Tools))
	}
	cfg := enginehost.FleetCutoverConfig{Getenv: h.Getenv, StateDir: h.State}
	cfg.Controller.Broker.Store = h.Store
	cfg.Controller.Broker.Clock = heldClock{at: h.At}
	check(first.Configure(ctx, &cfg))
	close(gate)
	settled := awaitControllerSettled(t, first)
	if len(settled.Fixed) != 1 {
		t.Fatalf("published generation lacks the verified peer: unavailable=%v", settled.Unavailable)
	}
	if _, err = first.Runtime.Release(ctx); err == nil {
		t.Fatal("superseded generation still serves its release")
	}

	origin, _, err := settled.Work.Origin(ctx, "desk")
	check(err)
	deployment, _, err := settled.InstalledServices.deployment(ctx)
	check(err)
	project, err := deployment.Project(origin, repo)
	check(err)
	policy, capabilities, err := deployment.Pins()
	check(err)
	verified, err := settled.Runtime.Verify(ctx, commit)
	check(err)
	authority, err := cfg.Factories.Work(ctx, state.FleetInstallation, nil)
	check(err)
	binding := fleet.Binding{
		RequestID:    "probe",
		Arrived:      h.At,
		Argv:         []string{"run-test"},
		Origin:       origin.Machine,
		Runner:       verified.Pins.Runner,
		Policy:       policy,
		Capabilities: capabilities,
		Selection: fleet.Selection{
			Repository:      repo,
			CommonDir:       project.CommonDir,
			CodeCommit:      code,
			InstalledCommit: project.Release.Commit,
			RequiredSource:  project.Source,
			RequiredProfile: "test",
		},
		Checkout: fleet.Checkout{
			Host:      "desk",
			BootID:    origin.BootID,
			Mapping:   origin.Mapping,
			Directory: repo,
		},
		Keys: []*fv.FleetWorkKey{{
			Repository: repo,
			WorkId:     "probe",
			Kind:       fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND,
		}},
	}
	if _, err = authority.Bind(ctx, binding); err != nil {
		t.Fatalf("configured work authority did not resolve the published generation: %v", err)
	}
	superseded := settled
	superseded.Work.Origin = func(context.Context, string) (fleet.Authority, hostexec.Host, error) {
		return fleet.Authority{}, nil, fleet.ErrStaleRuling
	}
	first.live.publish(superseded)
	if _, err = authority.Bind(ctx, binding); err == nil {
		t.Fatal("superseded generation still authorizes the configured work")
	}
}

// TestFleetR9_CeilingFollowsGeneration publishes two successive snapshots, each with its own transfer ceiling. The
// configured service was bound to the first generation's ceiling. After the release rotates, reads of the newest generation
// must see the second ceiling, not the stale first one.
func TestFleetR9_CeilingFollowsGeneration(t *testing.T) {
	ctx := t.Context()
	const commit = "installed-commit"
	ceiling := func(profile string) func(context.Context, string) ([]fi.TransferRule, error) {
		return func(context.Context, string) ([]fi.TransferRule, error) {
			return []fi.TransferRule{{Profile: profile}}, nil
		}
	}
	snapshot := func(c func(context.Context, string) ([]fi.TransferRule, error)) ControllerServices {
		return ControllerServices{InstalledServices: InstalledServices{Work: ReleasePolicy{Ceiling: c}}}
	}
	first := ceiling("first")
	live := newControllerLive(snapshot(first))
	s := InstalledServices{
		current: func() ControllerServices { return live.load() },
		Work:    ReleasePolicy{Ceiling: first},
	}
	live.publish(snapshot(ceiling("second")))

	got, err := s.generation().Work.Ceiling(ctx, commit)
	if err != nil || len(got) != 1 || got[0].Profile != "second" {
		t.Fatalf("newest generation read stale ceiling: rules=%+v err=%v", got, err)
	}

	// Configure binds the method, as it binds origin: the bound copy keeps the first reader and reads the newest one.
	configured := s
	configured.Work.Ceiling = configured.ceiling
	got, err = configured.Work.Ceiling(ctx, commit)
	if err != nil || len(got) != 1 || got[0].Profile != "second" {
		t.Fatalf("configured ceiling read stale generation: rules=%+v err=%v", got, err)
	}
	live.publish(ControllerServices{InstalledServices: InstalledServices{Work: ReleasePolicy{}}})
	if got, err = configured.Work.Ceiling(ctx, commit); err == nil || got != nil {
		t.Fatalf("rotated generation without a ceiling granted rules=%+v err=%v", got, err)
	}

	// Without a live handle the bound method reads its own configured reader and does not recurse into itself.
	solo := InstalledServices{Work: ReleasePolicy{Ceiling: first}}
	solo.Work.Ceiling = solo.ceiling
	got, err = solo.Work.Ceiling(ctx, commit)
	if err != nil || len(got) != 1 || got[0].Profile != "first" {
		t.Fatalf("no-live ceiling read: rules=%+v err=%v", got, err)
	}
}

// TestFleetR9_PublisherFollowsGeneration publishes two successive snapshots, each with its own occurrence publisher. The
// configured service was bound to the first generation's publisher, whose approval goes stale once the release rotates. A
// publication must reach the newest generation's publisher. An unconfigured service keeps a nil publisher, and a rotated
// generation without one fails closed rather than dropping the publication.
func TestFleetR9_PublisherFollowsGeneration(t *testing.T) {
	ctx := t.Context()
	var reached string
	publisher := func(name string) enginehost.FleetPublisher {
		return func(context.Context, fleet.Binding, *fv.FleetRequest, []byte) error {
			reached = name
			return nil
		}
	}
	snapshot := func(p enginehost.FleetPublisher) ControllerServices {
		return ControllerServices{InstalledServices: InstalledServices{Work: ReleasePolicy{Publish: p}}}
	}
	first := publisher("first")
	live := newControllerLive(snapshot(first))
	s := InstalledServices{
		current: func() ControllerServices { return live.load() },
		Work:    ReleasePolicy{Publish: first},
	}
	live.publish(snapshot(publisher("second")))

	// Configure binds the publisher as it binds origin and ceiling: the bound copy keeps the first publisher and publishes
	// through the newest generation.
	configured := s.bindPublish()
	if err := configured.Work.Publish(ctx, fleet.Binding{}, nil, nil); err != nil || reached != "second" {
		t.Fatalf("configured publication reached %q, not the newest generation: err=%v", reached, err)
	}

	live.publish(ControllerServices{InstalledServices: InstalledServices{Work: ReleasePolicy{}}})
	reached = ""
	if err := configured.Work.Publish(ctx, fleet.Binding{}, nil, nil); err == nil || reached != "" {
		t.Fatalf("rotated generation without a publisher accepted the publication: reached=%q err=%v", reached, err)
	}

	// Without a live handle the bound method publishes through its own configured publisher and does not recurse.
	solo := InstalledServices{Work: ReleasePolicy{Publish: first}}
	solo = solo.bindPublish()
	reached = ""
	if err := solo.Work.Publish(ctx, fleet.Binding{}, nil, nil); err != nil || reached != "first" {
		t.Fatalf("no-live publication reached %q: err=%v", reached, err)
	}

	// An unconfigured service keeps its nil publisher, so no late binding is installed for it.
	if unset := (InstalledServices{}).bindPublish(); unset.Work.Publish != nil {
		t.Fatal("an unconfigured service gained a publisher it was never given")
	}
}
