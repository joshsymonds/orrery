package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

const installedDeclaration = `version=1
[profiles.test]
argv=["run-test"]
tree="."
base="commit"
edits=[]
locality="portable"
routes=[{class="fixed",name="existing"}]
toolchain={lock="env.lock",entry="devenv",cache="attempt"}
inputs={portable=[],site_bound=[]}
outputs={paths=[],max_bytes=0,return="deny",dump="deny"}
capabilities={platform="linux-amd64", tools=["nix"]}
exclusive={host=false,device=false,resources=[]}
minimum={cpu_cores=1}
estimate={cpu_cores=1}
`

func installedArtifacts(t *testing.T) (fleetinstall.RuntimeReader, string) {
	t.Helper()
	root := t.TempDir()
	commit := strings.Repeat("b", 40)
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	descriptor := fmt.Sprintf(
		"orrery-fleet-runtime-v1 %s %d %s %s %s\n",
		system,
		ft.ProtocolVersion,
		commit,
		policyHash("worker"),
		policyHash("runner"),
	)
	for file, body := range map[string]string{"bin/orrery-fleet-worker": "worker", "libexec/orrery/bwrap": "runner", "share/orrery/commit": commit + "\n", "share/orrery/fleet-runtime": descriptor} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0555); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".", "bin", "share", "share/orrery", "libexec", "libexec/orrery"} {
		path := filepath.Join(root, name)
		if err := os.Chmod(path, 0555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(path, 0700); err != nil {
				t.Error(err)
			}
		})
	}
	return fleetinstall.RuntimeReader{
		Deployment: func(context.Context) (string, error) { return root, nil },
		Release: func(context.Context) (fleetinstall.RuntimeRelease, error) {
			return fleetinstall.RuntimeRelease{
				Output:           root,
				Commit:           commit,
				DescriptorSHA256: policyHash(descriptor),
			}, nil
		},
	}, commit
}

type installedOrigin struct{ hostexec.Host }

type installedHome struct {
	*inventorytest.Home
	services                            InstalledServices
	deployment                          fleetinstall.PolicyDeployment
	jobs                                map[string]fleetinstall.Job
	origin                              fleet.Authority
	pins                                fleet.ExecutionPins
	closure                             string
	substituted, unauthorized, replayed bool
}

// installedProfile is the fleet declaration a noncontroller project records and the argv of the one profile it
// declares.
type installedProfile struct {
	declaration string
	argv        []string
}

// defaultProfile is the profile every installed fixture declares, with the bare name run-test.
func defaultProfile() installedProfile {
	return installedProfile{declaration: installedDeclaration, argv: []string{"run-test"}}
}

func (h *installedHome) add(t *testing.T, id string, installed bool) {
	t.Helper()
	h.addProfile(t, id, installed, defaultProfile())
}

func (h *installedHome) addProfile(t *testing.T, id string, installed bool, profile installedProfile) {
	t.Helper()
	f := policyFixture{repo: t.TempDir(), host: hostexec.NewLocal()}
	f.git(t, "init", "-q", "-b", "main")
	code := f.commit(t, "env.lock", "locked")
	release := f.commit(t, fleet.DeclarationPath, profile.declaration)
	p := fleetinstall.Project{
		Origin:            h.origin,
		Repository:        f.repo,
		CommonDir:         filepath.Join(f.repo, ".git"),
		DeclarationSHA256: policyHash(profile.declaration),
		Source:            fv.FleetSource_FLEET_SOURCE_PROJECT,
	}
	if installed {
		f.git(t, "update-ref", fleet.InstalledRef, release)
		f.git(t, "checkout", "-q", "--detach", code)
		p.Source = fv.FleetSource_FLEET_SOURCE_INSTALLED
		p.Release = store.FleetRelease{
			Contract:   "unit",
			Change:     "unit/print",
			Repository: f.repo,
			Command:    "Install",
			Position:   1,
			Commit:     release,
			Version:    1,
			Plan:       1,
		}
		policyDelivery(t, h.Store, filepath.Join(h.State, "orrery.db"), p.Release)
	} else {
		code = release
	}
	sel := fleet.Selection{
		Repository:      f.repo,
		CommonDir:       p.CommonDir,
		CodeCommit:      code,
		InstalledCommit: p.Release.Commit,
		RequiredSource:  p.Source,
		RequiredProfile: "test",
	}
	limits := fleetinstall.Limits{
		Tools:   []string{"bin", "bin/env", "private"},
		Code:    []string{"env.lock", fleet.DeclarationPath},
		Outputs: h.Installed.Outputs,
	}
	argv := profile.argv
	p.Rules = []fleetinstall.Rule{{Argv: argv, Profile: "test", Limits: limits}}
	h.deployment.Projects = append(h.deployment.Projects, p)
	b := fleet.Binding{
		RequestID: id,
		Arrived:   h.At,
		Argv:      argv,
		Origin:    h.origin.Machine,
		Selection: sel,
		Checkout: fleet.Checkout{
			Host:      h.origin.Name,
			BootID:    h.origin.BootID,
			Mapping:   h.origin.Mapping,
			Directory: f.repo,
		},
		Keys: []*fv.FleetWorkKey{{Repository: f.repo, WorkId: id, Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND}},
	}
	job := fleetinstall.Job{Binding: b, Scope: fleetinstall.Scope{Outputs: limits.Outputs}}

	h.jobs[id] = job
}

func (h *installedHome) save(t *testing.T, id string) {
	t.Helper()
	job := h.jobs[id]
	b := &job.Binding
	b.Policy, b.Capabilities, b.Runner = h.pins.Policy, h.pins.Capabilities, h.pins.Runner
	req, err := (fleet.LocalBinder{Resolver: fleet.OnOrigin(hostexec.NewLocal())}).Bind(t.Context(), *b)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.Store.SaveFleetRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	h.jobs[id] = job
}

func (h *installedHome) topology(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
	sites := make([]PolicyEndpoint, 0, len(h.Installed.Endpoints))
	for _, ep := range h.Installed.Endpoints {
		ep.Helper = h.pins.Helper
		ep.Tools = append([]fleetinventory.ToolPin(nil), ep.Tools...)
		ep.Tools[0].Chain.LockSHA256 = policyHash("locked")
		tool := ep.Policy.Tool
		tool.Runner = h.pins.Runner
		tool.Entry = "devenv"
		tool.ClosureSHA256 = h.closure
		ep.Tools[0].Chain.Entry = "devenv"
		tool.LockSHA256 = policyHash("locked")
		tool.TrustDomain = "private"
		sites = append(
			sites,
			PolicyEndpoint{
				Route: fleetinstall.RouteBinding{Endpoint: ep, Pins: h.pins},
				Local: fleetinstall.LocalPolicy{
					Limits: fleetinstall.Limits{
						Tools:   []string{"bin", "bin/env", "private"},
						Code:    []string{"env.lock", fleet.DeclarationPath},
						Outputs: h.Installed.Outputs,
					},
					Tool: tool,
				},
			},
		)
	}
	return h.Installed.Paths, sites, nil
}

func fixtureEvaluation(_ context.Context, dir string, _ fleetinstall.Runtime, _ fleetinstall.BuildInputs) error {
	bin := filepath.Join(dir, "export", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(bin, "env"), []byte("approved"), 0555)
}

func (h *installedHome) buildEvidence(req *fv.FleetRequest) fleetinstall.BuildEvidence {
	const root = "/nix/store/fixture"
	code := req.Pins.CodeRevision.Commit
	member := func(path string, mode uint32, data string) fleetinstall.ObjectPin {
		return fleetinstall.PinMaterial(
			ft.Material{
				Use:    fleetinstall.ToolMaterial,
				Object: fleet.SnapshotObject{Commit: code, Kind: "tool", Path: path, Mode: mode, Data: []byte(data)},
			},
		)
	}
	e := fleetinstall.BuildEvidence{
		Builder:       h.services.Fixed["lab"].Peer.Binding,
		ClosureSHA256: h.closure,
		Inputs: fleetinstall.BuildInputs{
			Files: []string{
				"env.lock",
			},
			Nix:       root,
			Bash:      root,
			Coreutils: root,
			Devenv:    root,
			NixSHA256: policyHash("nix"),
			Store:     map[string]string{root: policyHash("nar")},
		},
		Members: []fleetinstall.ObjectPin{
			member("bin", uint32(os.ModeDir)|0700, ""),
			member("bin/env", 0555, "approved"),
		},
	}
	if h.unauthorized {
		e.Members = append(e.Members, member("private", 0600, "secret"))
	}
	return e
}

func (h *installedHome) records() InstallationRecords {
	return InstallationRecords{
		Agreements: func(context.Context, string) ([]fleetinstall.Project, error) { return h.deployment.Projects, nil },
		Catalog:    func(context.Context, string) (fleet.Catalog, error) { return h.deployment.Catalog, nil },
		Occurrence: func(_ context.Context, req *fv.FleetRequest) (Occurrence, error) {
			j := h.jobs[req.RequestId]
			return Occurrence{
				Checkout: j.Binding.Checkout,
				Limits: fleetinstall.Limits{
					Outputs: j.Scope.Outputs,
					Code:    []string{"env.lock", fleet.DeclarationPath},
					Tools:   []string{"bin", "bin/env"},
				},
			}, nil
		},
		Build: func(_ context.Context, req *fv.FleetRequest, _ fleetinstall.Runtime) (fleetinstall.BuildEvidence, error) {
			e := h.buildEvidence(req)
			if h.substituted {
				e.Inputs.Store[e.Inputs.Nix] = policyHash("forged")
			}
			return e, nil
		},
		VerifiedDigest: func(_ context.Context, req *fv.FleetRequest, r fleetinstall.Runtime) (string, error) {
			binding := h.jobs[req.RequestId].Binding
			if h.replayed {
				binding.Checkout.Comparison = binding.Selection.CodeCommit
			}
			return h.buildEvidence(req).Digest(req, r, binding)
		},
	}
}

func newInstalledHome(t *testing.T) *installedHome {
	t.Helper()
	return newInstalledHomeWith(t, defaultProfile())
}

// newInstalledHomeWith is newInstalledHome whose noncontroller project declares the given profile. The installed
// project keeps the default profile, so only the noncontroller origin's project differs.
func newInstalledHomeWith(t *testing.T, later installedProfile) *installedHome {
	t.Helper()
	h := &installedHome{Home: inventorytest.New(t), jobs: make(map[string]fleetinstall.Job)}
	h.origin = h.Origin.Binding.Snapshot()
	h.deployment.Catalog = h.Installed.Catalog
	h.deployment.Catalog.Entries = []string{"devenv"}
	h.add(t, "original", true)
	h.addProfile(t, "later", false, later)
	reader, commit := installedArtifacts(t)
	h.services = InstalledServices{
		Runtime: reader,
		Records: h.records(),
		Evaluate: func(context.Context, fleetinstall.FixedBinding) (fleetinstall.IsolatedBuild, error) {
			return fixtureEvaluation, nil
		},
		Build: fleetinstall.ExportServices{
			Root:         t.TempDir(),
			Authority:    fleetinstall.Site{},
			Restrictions: fleetinstall.Site{},
			Exchange: func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error {
				return fleet.ErrStaleRuling
			},
		},
		PrivateRoot: t.TempDir(),
		Work: ReleasePolicy{
			Store: h.Store,
			Origin: func(context.Context, string) (fleet.Authority, hostexec.Host, error) {
				return h.origin, installedOrigin{hostexec.NewLocal()}, nil
			},
			Topology: h.topology,
		},
	}
	r, err := h.services.verify(t.Context(), commit)
	if err != nil {
		t.Fatal(err)
	}
	h.pins = r.Pins
	if err = os.Chmod(h.services.Build.Root, 0700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = fixtureEvaluation(t.Context(), dir, r, fleetinstall.BuildInputs{}); err != nil {
		t.Fatal(err)
	}
	h.closure, err = ft.MeasureClosure(
		t.Context(),
		filepath.Join(dir, "export"),
		ft.ToolConfig{Runner: h.pins.Runner, LockSHA256: policyHash("locked"), Entry: "devenv"},
	)
	if err != nil {
		t.Fatal(err)
	}
	h.Worker.Status.Installed = h.pins
	h.Origin.Status.Installed = h.pins
	h.fixed(t)
	h.save(t, "original")
	return h
}

func (h *installedHome) fixed(t *testing.T) {
	t.Helper()
	ep := &h.Installed.Endpoints[1]
	ep.Node = true
	ep.Tools[0].Chain.Entry = "devenv"
	ep.Tools[0].Chain.LockSHA256 = policyHash("locked")
	identity := fleetinstall.ServiceIdentity{
		Principal: "worker",
		Protocol:  fleetinstall.FixedOwner,
		Revision:  "release",
	}
	peer := fleetinstall.ServicePeer{
		ServiceIdentity: identity,
		Name:            ep.Host.Name,
		Address:         ep.Address,
		SSHHost:         ep.SSHHost,
		Node:            true,
		Worker:          true,
		Incarnation:     ep.Host.Machine.Incarnation,
	}
	reader := fleetinstall.ServiceReader{Root: t.TempDir(), Controller: "control", Now: h.Now,
		Deployment: func(string) (fleetinstall.Deployment, error) {
			return fleetinstall.Deployment{
				Expected: peer,
				Eligible: true,
				Tools:    ep.Tools,
				Pins:     h.pins,
				MaxAge:   ep.MaxAge,
			}, nil
		},
		Authenticate: func() (fleetinstall.ServicePeer, bool) { return peer, true },
		ServiceRead: func(context.Context, hostexec.CommandCall) ([]byte, error) {
			return fmt.Appendf(
				nil,
				`{"machine":"lab","boot":"boot-lab","sample":"service","observed":%d}`,
				h.At.UnixNano(),
			), nil
		},
		Observe: h.Worker.Command,
		Runtime: func(context.Context) (fleet.ExecutionPins, error) { return h.pins, nil }}
	if err := os.Chmod(reader.Root, 0700); err != nil {
		t.Fatal(err)
	}
	measured, _, err := reader.Endpoint(t.Context(), peer.Name)
	if err != nil {
		t.Fatal(err)
	}
	ep.Host = measured.Host
	h.Worker.Binding = ep.Host.Snapshot()
	h.Worker.Status.Authority = ep.Host.Snapshot()
	binding := fleetinstall.FixedBinding{
		Worker: ep.Host.Snapshot(),
		Owner:  identity,
		Journal: fleetinstall.ServiceIdentity{
			Principal: "control",
			Protocol:  fleetinstall.FixedJournal,
			Revision:  "release",
		},
		Controller: fleet.Authority{
			Name:       "control",
			Mapping:    "private",
			Controller: true,
			BootID:     "boot",
			Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "service"},
		},
	}
	h.services.Fixed = map[string]FixedService{
		peer.Name: {
			Reader: reader,
			Peer: hostrelay.FixedPeer{
				Binding: binding,
				Current: func(context.Context) (fleetinstall.FixedBinding, error) { return binding, nil },
			},
		},
	}
	keeper := fleetctl.New(fleetctl.Config{Store: h.Store, Now: h.Now})
	beat := &fv.Heartbeat{Protocol: fleetctl.ProtocolVersion, FleetFeatures: fleet.Active{}.Advertise()}
	if _, err = keeper.Report(
		t.Context(),
		peer.Name,
		&fv.ReportRequest{Body: &fv.ReportRequest_Heartbeat{Heartbeat: beat}},
	); err != nil {
		t.Fatal(err)
	}
	h.services.Keeper = keeper
}

const (
	relayAddress = "127.0.0.2:7443"
	relaySSHHost = "lab.invalid"
)

// relayWorker is the scoped fixed worker lab as the relay registers it. Its site carries the remote route the installed
// policy gives it (protected address and SSH target, Node set, Local clear), and its registration retains that route. Its
// live reading is the local FixedEquipment reading of the same worker: Address is the worker's name and Local is set. mutate
// may change the local reading to model a substituted measurement.
func (h *installedHome) relayWorker(
	t *testing.T,
	mutate func(*fleetinstall.ServicePeer),
) (FixedService, PolicyEndpoint) {
	t.Helper()
	tools := h.Installed.Endpoints[1].Tools
	return h.relayWorkerTools(t, mutate, tools, tools)
}

// relayWorkerTools is relayWorker whose live reading reports the live tools, and whose site carries the site tools.
func (h *installedHome) relayWorkerTools(
	t *testing.T,
	mutate func(*fleetinstall.ServicePeer),
	live, site []fleetinventory.ToolPin,
) (FixedService, PolicyEndpoint) {
	t.Helper()
	ep := h.Installed.Endpoints[1]
	name := ep.Host.Name
	identity := fleetinstall.ServiceIdentity{
		Principal: "worker",
		Protocol:  fleetinstall.FixedOwner,
		Revision:  "release",
	}
	local := fleetinstall.ServicePeer{
		ServiceIdentity: identity,
		Name:            name,
		Address:         name,
		Node:            true,
		Local:           true,
		Worker:          true,
		Incarnation:     ep.Host.Machine.Incarnation,
	}
	if mutate != nil {
		mutate(&local)
	}
	reader := fleetinstall.ServiceReader{Root: t.TempDir(), Controller: "control", Now: h.Now,
		Deployment: func(string) (fleetinstall.Deployment, error) {
			return fleetinstall.Deployment{
				Scoped:   true,
				Expected: local,
				Eligible: true,
				Tools:    live,
				Pins:     h.pins,
				MaxAge:   ep.MaxAge,
			}, nil
		},
		Authenticate: func() (fleetinstall.ServicePeer, bool) { return local, true },
		ServiceRead: func(context.Context, hostexec.CommandCall) ([]byte, error) {
			return fmt.Appendf(
				nil,
				`{"machine":"lab","boot":"boot-lab","sample":"service","observed":%d}`,
				h.At.UnixNano(),
			), nil
		},
		Observe: h.Worker.Command,
		Runtime: func(context.Context) (fleet.ExecutionPins, error) { return h.pins, nil }}
	if err := os.Chmod(reader.Root, 0700); err != nil {
		t.Fatal(err)
	}
	measured, _, err := reader.Endpoint(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	h.Worker.Binding = measured.Host.Snapshot()
	h.Worker.Status.Authority = measured.Host.Snapshot()
	remote := fleetinventory.Endpoint{
		Host:    measured.Host,
		Address: relayAddress,
		SSHHost: relaySSHHost,
		Node:    true,
		MaxAge:  ep.MaxAge,
		Tools:   site,
		Helper:  h.pins.Helper,
		Channel: h.Worker,
	}
	binding := fleetinstall.FixedBinding{
		Worker: measured.Host.Snapshot(),
		Owner:  identity,
		Journal: fleetinstall.ServiceIdentity{
			Principal: "control",
			Protocol:  fleetinstall.FixedJournal,
			Revision:  "release",
		},
		Controller: fleet.Authority{
			Name:       "control",
			Mapping:    "private",
			Controller: true,
			BootID:     "boot",
			Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "service"},
		},
	}
	service := FixedService{
		Reader: reader,
		Peer: hostrelay.FixedPeer{
			Binding: binding,
			Current: func(context.Context) (fleetinstall.FixedBinding, error) { return binding, nil },
		},
		Route: &ServiceRoute{Address: relayAddress, SSHHost: relaySSHHost, Node: true},
	}
	return service, PolicyEndpoint{Route: fleetinstall.RouteBinding{Endpoint: remote, Pins: h.pins}}
}

// TestFleetR9_RelayRouteBinding binds a scoped registered worker whose installed route is remote while its live reading is the
// local FixedEquipment reading. Only the route retained at registration, with the same identity, owner, peer, pins, node and
// canonical local reading, binds, and the measured endpoint keeps that remote route. Every other change refuses.
func TestFleetR9_RelayRouteBinding(t *testing.T) {
	t.Run("retained route binds and keeps the remote route", func(t *testing.T) {
		h := newInstalledHome(t)
		service, site := h.relayWorker(t, nil)
		if err := service.bind(t.Context(), &site); err != nil {
			t.Fatalf("bind refused the retained route: %v", err)
		}
		ep := site.Route.Endpoint
		if ep.Address != relayAddress || ep.SSHHost != relaySSHHost || ep.Local || !ep.Node || ep.Host.Name != "lab" {
			t.Fatalf("measured endpoint address=%q ssh=%q local=%v node=%v name=%q; want the remote route %q %q",
				ep.Address, ep.SSHHost, ep.Local, ep.Node, ep.Host.Name, relayAddress, relaySSHHost)
		}
	})
	refused := []struct {
		name   string
		local  func(*fleetinstall.ServicePeer)
		change func(*FixedService, *PolicyEndpoint)
	}{
		{name: "changed address", change: func(_ *FixedService, s *PolicyEndpoint) {
			s.Route.Endpoint.Address = "127.0.0.3:7443"
		}},
		{name: "changed SSH host", change: func(_ *FixedService, s *PolicyEndpoint) {
			s.Route.Endpoint.SSHHost = "other.invalid"
		}},
		{name: "local substitution of the site route", change: func(_ *FixedService, s *PolicyEndpoint) {
			s.Route.Endpoint.Address, s.Route.Endpoint.SSHHost, s.Route.Endpoint.Local = "lab", "", true
		}},
		{name: "reading names the remote address", local: func(p *fleetinstall.ServicePeer) {
			p.Address = relayAddress
		}},
		{name: "reading identity changed", local: func(p *fleetinstall.ServicePeer) {
			p.Principal = "impostor"
		}},
		{name: "owner changed", change: func(f *FixedService, _ *PolicyEndpoint) {
			f.Peer.Binding.Owner.Principal = "impostor"
		}},
		{name: "node changed", change: func(_ *FixedService, s *PolicyEndpoint) {
			s.Route.Endpoint.Node = false
		}},
		{name: "pins changed", change: func(_ *FixedService, s *PolicyEndpoint) {
			s.Route.Pins = fleet.ExecutionPins{}
		}},
		{name: "no retained route", change: func(f *FixedService, _ *PolicyEndpoint) {
			f.Route = nil
		}},
	}
	for _, tc := range refused {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			h := newInstalledHome(t)
			service, site := h.relayWorker(t, tc.local)
			if tc.change != nil {
				tc.change(&service, &site)
			}
			if err := service.bind(t.Context(), &site); !errors.Is(err, fleet.ErrStaleRuling) {
				t.Fatalf("bind %s: err=%v, want the stale refusal", tc.name, err)
			}
		})
	}
}

func TestFleetR9_InstalledAuthority(t *testing.T) {
	h := newInstalledHome(t)
	ctx := t.Context()
	cfg := enginehost.FleetCutoverConfig{Getenv: h.Getenv, StateDir: h.State}
	cfg.Controller.Broker.Store = h.Store
	cfg.Controller.Broker.Clock = heldClock{at: h.At}
	if err := h.services.Configure(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	factories := cfg.Factories
	if factories.Proof != nil || cfg.Owner == nil || factories.Completion == nil || factories.Transport == nil {
		t.Fatal("wrong service ports")
	}
	in := enginehost.FleetInstallation{
		Store:      h.Store,
		Controller: "control",
		Clock:      cfg.Controller.Broker.Clock,
		Getenv:     h.Getenv,
		StateDir:   h.State,
		Hosts:      hostexec.Map{},
	}
	provider, err := factories.Provider(ctx, in)
	if err != nil || provider.Launcher != nil {
		t.Fatalf("unprotected launcher: %v", err)
	}
	site, err := factories.Inventory(ctx, in, provider)
	if err != nil {
		t.Fatal(err)
	}
	work, err := factories.Work(ctx, in, site)
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, id string, want bool) {
		t.Helper()
		b := h.jobs[id].Binding
		contacts := h.Worker.Owners + h.Worker.Reads
		_, bindErr := work.Bind(ctx, b)
		result, readErr := site.Inventory(ctx, b, h.At)
		delta := h.Worker.Owners + h.Worker.Reads - contacts
		eligible := len(result.Routes) == 1
		if eligible != want || want && (bindErr != nil || readErr != nil || delta == 0) ||
			!want && (bindErr == nil || readErr == nil || delta != 0) {
			t.Fatalf(
				"eligible=%t contacts=%d bind=%v read=%v findings=%v",
				eligible,
				delta,
				bindErr,
				readErr,
				result.Findings,
			)
		}
		t.Logf("%s eligible=%t contacts=%d refusal=%v", id, eligible, delta, readErr)
	}
	t.Run("installed-ref", func(t *testing.T) {
		sel := h.jobs["original"].Binding.Selection
		if sel.CodeCommit == sel.InstalledCommit || sel.InstalledCommit == "" {
			t.Fatal("missing independent pin")
		}
		t.Logf("code=%s installed=%s", sel.CodeCommit, sel.InstalledCommit)
		check(t, "original", true)
	})
	h.save(t, "later")
	t.Run("later-project", func(t *testing.T) {
		check(t, "later", true)
		forged := h.jobs["later"].Binding
		forged.RequestID = "original"
		contacts := h.Worker.Owners + h.Worker.Reads
		if _, err := site.Inventory(ctx, forged, h.At); err == nil || h.Worker.Owners+h.Worker.Reads != contacts {
			t.Fatal("cross-project selection reached worker")
		}
		t.Log("cross-project substitution refused contacts=0")
		check(t, "original", true)
	})
	p := &h.deployment.Projects[0]
	t.Run("missing-pin", func(t *testing.T) {
		saved := p.Release
		defer func() { p.Release = saved }()
		p.Release = store.FleetRelease{}
		check(t, "original", false)
	})
	t.Run("changed-policy", func(t *testing.T) {
		rule := &p.Rules[0]
		saved := rule.Report
		defer func() { rule.Report = saved }()
		rule.Report = "other"
		check(t, "original", false)
	})
	t.Run("unauthorized-mapping", func(t *testing.T) {
		saved := h.origin.Mapping
		defer func() { h.origin.Mapping = saved }()
		h.origin.Mapping = "substitute"
		check(t, "original", false)
	})
	for name, flag := range map[string]*bool{
		"replayed-comparison": &h.replayed,
		"substituted-NAR":     &h.substituted,
		"unauthorized-member": &h.unauthorized,
	} {
		t.Run(name, func(t *testing.T) {
			*flag = true
			defer func() { *flag = false }()
			contacts := h.Worker.Owners + h.Worker.Reads
			_, err := site.Inventory(ctx, h.jobs["original"].Binding, h.At)
			if err == nil || h.Worker.Owners+h.Worker.Reads != contacts {
				t.Fatalf("unexpected build acceptance: %v", err)
			}
			t.Logf("refused contacts=0 reason=%v", err)
		})
	}
	t.Run("fixed-substitution", func(t *testing.T) {
		service := h.services.Fixed["lab"]
		defer func() { h.services.Fixed["lab"] = service }()
		stale := service
		stale.Peer.Binding.Owner.Principal = "other"
		h.services.Fixed["lab"] = stale
		contacts := h.Worker.Owners + h.Worker.Reads
		if _, err := site.Inventory(
			ctx,
			h.jobs["original"].Binding,
			h.At,
		); err == nil ||
			h.Worker.Owners+h.Worker.Reads != contacts {
			t.Fatal("substituted fixed worker contacted")
		}
		t.Log("changed fixed principal refused contacts=0")
	})
	t.Run("protected-spot", func(t *testing.T) { h.spot(t, cfg) })
	t.Run("stale-ref", func(t *testing.T) {
		f := policyFixture{repo: p.Repository, host: hostexec.NewLocal()}
		f.git(t, "update-ref", fleet.InstalledRef, h.jobs["original"].Binding.Selection.CodeCommit)
		defer f.git(t, "update-ref", fleet.InstalledRef, p.Release.Commit)
		check(t, "original", false)
		check(t, "later", true)
	})
	t.Run("changed-artifact", func(t *testing.T) {
		root, readErr := h.services.Runtime.Deployment(ctx)
		if readErr != nil {
			t.Fatal(readErr)
		}
		helper := filepath.Join(root, "bin/orrery-fleet-worker")
		if err := os.Chmod(helper, 0700); err != nil {
			t.Fatal(err)
		}
		check(t, "original", false)
	})
	t.Run("unchanged-settings", func(t *testing.T) {
		for file, want := range h.Files {
			data, err := os.ReadFile(filepath.Join(h.Config, file))
			if err != nil || string(data) != want {
				t.Fatalf("settings changed %s: %v", file, err)
			}
		}
	})
}

func (h *installedHome) spot(t *testing.T, cfg enginehost.FleetCutoverConfig) {
	t.Helper()
	b := newSpotBoundary(t)
	install := providerInstallation(b.spotTest)
	path := filepath.Join(b.config, "orrery", "classes.toml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeRoutingFile(t, path, strings.Replace(string(data), "{name}.example.ts.net:7443", "orrery@{name}", 1))
	file, err := hosts.Load(install.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	classes, err := hosts.LoadClasses(install.Getenv, file)
	if err != nil {
		t.Fatal(err)
	}
	s := h.services
	s.Provider = fleetinstall.Provider{
		Slot:      spotKey,
		Class:     classes[0],
		Inventory: b.spotProvider,
		BudgetUSD: 5,
		MaxAge:    time.Minute,
	}
	s.SSHExecutable = "/service/ssh"
	route, binding, obs := h.ownedSpot(t, s.Provider)
	s.Spot = func(context.Context, fleet.Authority) (*fleetinstall.SpotRoute, error) { return route, nil }
	cfg.Controller.Broker.Store = install.Store
	cfg.Controller.Broker.Clock = install.Clock
	if err = s.Configure(t.Context(), &cfg); err != nil {
		t.Fatal(err)
	}
	provider, err := cfg.Factories.Provider(t.Context(), install)
	if err != nil || provider.Launcher == nil || !provider.Launcher.CanBind() || provider.Destruction == nil {
		t.Fatalf("protected provider unavailable: %v", err)
	}
	key, err := s.pin(t.Context(), binding.Host, binding.Worker)
	if err != nil || key.Key != binding.HostKey || key.Session != binding.SessionID() {
		t.Fatalf("missing scoped launcher pin: %v", err)
	}
	if _, err = s.pin(t.Context(), "other@"+binding.Worker.Name, binding.Worker); err == nil {
		t.Fatal("substituted login")
	}
	obs.OwnershipVerified = false
	if _, err = s.pin(t.Context(), binding.Host, binding.Worker); err == nil || len(b.calls) != 0 {
		t.Fatal("revoked ownership or provider effect")
	}
	t.Logf(
		"protected spot binding=%s scoped key verified, revoked reconnect refused, provider operations=%d",
		binding.Host,
		len(b.calls),
	)
}

func (h *installedHome) ownedSpot(
	t *testing.T,
	p fleetinstall.Provider,
) (*fleetinstall.SpotRoute, ft.SpotBinding, *fleet.CapacityObservation) {
	t.Helper()
	worker := h.Worker.Binding.Snapshot()
	worker.LaunchedClass = p.Class.Name
	controller := fleet.Authority{
		Name:       "control",
		Controller: true,
		Mapping:    "mapping",
		BootID:     "boot",
		Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "one"},
	}
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	binding := ft.SpotBinding{
		Host:       "orrery@" + worker.Name,
		Worker:     worker,
		Controller: controller,
		Origin:     h.origin.Machine,
		HostKey: strings.TrimSpace(
			string(ssh.MarshalAuthorizedKey(key)),
		),
		Verifier: pub,
		Route:    fleet.Route{Name: "authorized", Class: p.Class.Name},
		ControlService: fleetinstall.ServiceIdentity{
			Principal: "control",
			Process:   "controller",
			Revision:  "release",
		},
		DestinationService: fleetinstall.ServiceIdentity{Principal: "owner", Process: "worker", Revision: "release"},
		Fence: &wire.Fence{
			RequestId:       "original",
			BoardGeneration: proto.Uint64(1),
			BoardId:         "board",
			RulingId:        "ruling",
			GrantId:         "grant",
			LeaseId:         "lease",
			HolderId:        "holder",
			AttemptId:       "attempt",
			ManifestSha256:  policyHash("manifest"),
			Machine:         worker.Machine,
		},
	}
	target := fleet.CapacityIdentity{
		Generation: 1,
		LaunchID:   "launch",
		ProviderID: "instance",
		Name:       worker.Name,
		Machine:    worker.Machine,
	}
	snapshot := fleet.CapacitySnapshot{
		Slot:     p.Slot,
		Class:    p.Class.Name,
		Launcher: p.Class.Launcher,
		Target:   target,
		Revision: 1,
	}
	obs := fleet.CapacityObservation{
		Slot:              p.Slot,
		Target:            target,
		Presence:          fleet.CapacityPresent,
		Permission:        fleet.CapacityAuthorized,
		OwnershipVerified: true,
		SerializedGuard:   true,
		CoveredOperation:  "launch",
		ThroughRevision:   1,
		Provider: fleet.Provider{
			Launcher:  p.Class.Launcher,
			Class:     p.Class.Name,
			Freshness: h.Worker.Status.Peer.Freshness,
			Instances: []fleet.Instance{{ID: worker.Name, Machine: worker.Machine, Spot: true}},
		},
	}
	a := fleetinstall.SpotAuthority{
		Root:            t.TempDir(),
		Now:             h.Now,
		Current:         func(context.Context) (fleet.CapacitySnapshot, string, error) { return snapshot, "west", nil },
		ObserveCapacity: func(context.Context, fleet.CapacitySnapshot) (fleet.CapacityObservation, error) { return obs, nil },
		Launcher: func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error) {
			return fleetinstall.LaunchPin{
				Operation: "launch",
				Instance:  "instance",
				Region:    "west",
				Name:      worker.Name,
				Key:       binding.HostKey,
			}, nil
		},
		Deployment: func(context.Context) (ft.SpotBinding, error) { return binding, nil },
	}
	if err = os.Chmod(a.Root, 0700); err != nil {
		t.Fatal(err)
	}
	route, err := a.Bind(t.Context(), binding)
	if err != nil {
		t.Fatal(err)
	}
	return route, binding, &obs
}
