package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

type productionOrigin struct {
	hostexec.Host
	machine, boot string
	reads         atomic.Int64
}

func (o *productionOrigin) ReadFile(ctx context.Context, path string) ([]byte, error) {
	switch path {
	case "/etc/machine-id":
		o.reads.Add(1)
		return []byte(o.machine), nil
	case "/proc/sys/kernel/random/boot_id":
		o.reads.Add(1)
		return []byte(o.boot), nil
	default:
		return o.Host.ReadFile(ctx, path)
	}
}

type productionHome struct {
	*installedHome
	root, output               string
	accepted                   acceptedRelease
	originHost                 *productionOrigin
	state                      ControllerState
	connections                ProductionConnections
	receipts                   map[string]fleetinstall.BuildReceipt
	protected                  map[string]string
	deployments, reads, proofs int
}

func (h *productionHome) publish(t *testing.T, name string, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(h.root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	return policyHash(string(data))
}

func (h *productionHome) approve(t *testing.T, id string) string {
	t.Helper()
	history, err := h.Store.ReadFleetHistory(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	req := history.Request
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	digest := policyHash(string(data))
	b := h.jobs[id].Binding
	b.Arrived = req.Arrived.AsTime()

	evidence := h.buildEvidence(req)
	scope, err := fleetinstall.NewBuildScope(
		req,
		b,
		fleetinstall.Runtime{Commit: h.accepted.Runtime.Commit, Pins: h.pins},
		evidence.Builder,
	)
	if err != nil {
		t.Fatal(err)
	}
	fence := &wire.Fence{RequestId: id, AttemptId: "approved", Machine: h.Worker.Binding.Machine}
	route := h.Installed.Paths[0].Reach.Route
	receipt := fleetinstall.BuildReceipt{
		Production: fleetinstall.BuildRequest{Scope: scope, Fence: fence, Route: route},
		Evidence:   evidence,
	}
	h.receipts[id] = receipt
	h.protected[id], err = receipt.Digest()
	if err != nil {
		t.Fatal(err)
	}
	name := "work-" + digest + ".json"
	h.publish(t, name, approvedOccurrence{
		RequestSHA256: digest,
		PolicySHA256:  h.accepted.PolicySHA256,
		Builder:       h.Worker.Binding.Name,
		Fence:         fence,
		Route:         route,
		Occurrence: Occurrence{
			Checkout: b.Checkout,
			Limits: fleetinstall.Limits{
				Code:    []string{"env.lock", fleet.DeclarationPath},
				Tools:   []string{"bin", "bin/env"},
				Outputs: h.Installed.Outputs,
			},
		},
	})
	return name
}

func (h *productionHome) tools(
	_ context.Context,
	_ ControllerState,
	f FixedService,
) (fleetinstall.DeploymentPorts, error) {
	return fleetinstall.DeploymentPorts{
		Builder: f.Peer.Binding, Current: f.Peer.Current,
		Read: func(_ context.Context, s fleetinstall.BuildScope) (fleetinstall.ToolReadiness, error) {
			h.reads++
			receipt, ok := h.receipts[s.Request.RequestId]
			if !ok {
				return fleetinstall.ToolReadiness{Cold: true}, nil
			}
			return fleetinstall.ToolReadiness{Receipt: &receipt}, nil
		},
		Protected: func(_ context.Context, b fleetinstall.BuildRequest) (string, error) {
			h.proofs++
			return h.protected[b.Scope.Request.RequestId], nil
		},
		Authorize: func(context.Context, fleetinstall.BuildRequest) (ft.Grant, error) { panic("unexpected grant") },
		Produce: func(context.Context, fleetinstall.BuildRequest) (fleetinstall.BuildReceipt, error) {
			panic("unexpected production")
		},
		Restrictions: fleetinstall.Site{},
		Exchange: func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error {
			panic("unexpected transfer")
		},
		Stage: func(context.Context, ft.Intent, ft.Access) error { panic("unexpected staging") },
	}, nil
}

func productionFixture(t *testing.T) *productionHome {
	t.Helper()
	return productionFixtureOn(t, newInstalledHome(t))
}

// productionFixtureOn is productionFixture over the given installed home, so a test can choose the profile its
// noncontroller project declares before the policy is published.
func productionFixtureOn(t *testing.T, installed *installedHome) *productionHome {
	t.Helper()
	ctx := t.Context()
	h := &productionHome{
		installedHome: installed,
		receipts:      make(map[string]fleetinstall.BuildReceipt),
		protected:     make(map[string]string),
	}
	h.root = filepath.Join(h.State, "fleet-authority")
	if err := os.Mkdir(h.root, 0700); err != nil {
		t.Fatal(err)
	}
	paths, sites, err := h.topology(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	control := h.services.Fixed["lab"].Peer.Binding
	policy := servicePolicy{
		PolicyDeployment: h.deployment,
		Paths:            paths,
		Controller:       control.Controller,
		Journal:          control.Journal,
	}
	for _, site := range sites {
		ep := site.Route.Endpoint
		var measurement fleetinstall.Deployment
		if ep.Host.Worker {
			measurement, err = h.services.Fixed[ep.Host.Name].Reader.Deployment(ep.Host.Name)
			if err != nil {
				t.Fatal(err)
			}
		}
		policy.Sites = append(
			policy.Sites,
			deployedSite{
				Measurement: measurement,
				Endpoint:    ep,
				Local:       site.Local,
			},
		)
	}
	h.accepted.PolicySHA256 = h.publish(t, "policy.json", policy)
	h.accepted.Runtime, err = h.services.Runtime.Release(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.output = h.accepted.Runtime.Output
	h.publish(t, "release.json", h.accepted)
	machines, err := hosts.Load(h.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	h.originHost = &productionOrigin{
		Host:    hostexec.NewLocal(),
		machine: h.origin.Machine.MachineId,
		boot:    h.origin.BootID,
	}
	h.state = ControllerState{
		Machines: machines,
		Relay:    &hostrelay.Relay{},
		FleetInstallation: enginehost.FleetInstallation{
			Store:      h.Store,
			Controller: machines.Name,
			Clock:      heldClock{at: h.At},
			StateDir:   h.State,
			Getenv:     h.Getenv,
			Hosts: hostexec.Map{
				h.origin.Name: h.originHost,
				machines.Name: &productionOrigin{
					machine: control.Controller.Machine.MachineId,
					boot:    control.Controller.BootID,
				},
			},
		},
	}
	h.connections = ProductionConnections{Keeper: h.services.Keeper, Tools: h.tools,
		Channel: func(_ context.Context, name string) (fleetinventory.Channel, error) {
			switch name {
			case h.origin.Name:
				return h.Origin, nil
			case h.Worker.Binding.Name:
				return h.Worker, nil
			default:
				return nil, errors.New("unknown channel")
			}
		},
		Register: func(_ context.Context, _ *hostrelay.Relay, p hostrelay.FixedPeer) (FixedService, error) {
			raw := h.services.Fixed[p.Binding.Worker.Name].Reader
			return FixedService{
				Peer: p,
				Reader: fleetinstall.ServiceReader{
					Authenticate: raw.Authenticate,
					ServiceRead:  raw.ServiceRead,
					Observe:      raw.Observe,
					Runtime:      raw.Runtime,
				},
			}, nil
		}}
	return h
}

func (h *productionHome) executable() (string, error) {
	h.deployments++
	return filepath.Join(h.output, "bin/orreryd"), nil
}

func (h *productionHome) open(t *testing.T) enginehost.FleetSite {
	t.Helper()
	ctx := t.Context()
	out, err := productionController(ctx, h.state, h.connections, h.executable)
	out = awaitControllerSettled(t, out)
	if err != nil || out.Unavailable["spot"] == nil || len(out.Tools) != 1 || out.Proof != nil {
		t.Fatalf("installation: %v unavailable=%v", err, out.Unavailable)
	}
	cfg := enginehost.FleetCutoverConfig{Getenv: h.Getenv, StateDir: h.State}
	cfg.Controller.Broker.Store = h.Store
	cfg.Controller.Broker.Clock = h.state.Clock
	if err = out.Configure(ctx, &cfg); err != nil {
		t.Fatal(err)
	}
	provider, err := cfg.Factories.Provider(ctx, h.state.FleetInstallation)
	if err != nil {
		t.Fatal(err)
	}
	site, err := cfg.Factories.Inventory(ctx, h.state.FleetInstallation, provider)
	if err != nil {
		t.Fatal(err)
	}
	return site
}

func (h *productionHome) check(t *testing.T, site enginehost.FleetSite, id string, want bool) {
	t.Helper()
	before := h.Worker.Owners + h.Worker.Reads + h.reads
	origin, deployed, reads, proofs := h.originHost.reads.Load(), h.deployments, h.reads, h.proofs
	b := h.jobs[id].Binding
	inv, err := site.Inventory(t.Context(), b, h.At)
	contacts := h.Worker.Owners + h.Worker.Reads + h.reads - before
	if want &&
		(err != nil || len(inv.Routes) != 1 || h.originHost.reads.Load() <= origin || h.deployments <= deployed || h.reads <= reads || h.reads-reads != h.proofs-proofs || contacts <= h.reads-reads) {
		t.Fatalf("routes=%d contacts=%d err=%v findings=%v", len(inv.Routes), contacts, err, inv.Findings)
	}
	if !want && (err == nil || len(inv.Routes) != 0 || contacts != 0 || proofs != h.proofs) {
		t.Fatalf("refusal err=%v contacts=%d", err, contacts)
	}
	t.Logf(
		"eligible=%t deployment reads=%d origin reads=%d readiness reads=%d verified receipts=%d worker contacts=%d",
		want,
		h.deployments-deployed,
		h.originHost.reads.Load()-origin,
		h.reads-reads,
		h.proofs-proofs,
		contacts,
	)
}

func (h *productionHome) missingOperations(t *testing.T) {
	t.Helper()
	connections := h.connections
	connections.Tools = nil
	out, err := productionController(t.Context(), h.state, connections, h.executable)
	out = awaitControllerSettled(t, out)
	if err != nil || len(out.Fixed) != 1 || out.Unavailable["tools/lab"] == nil || out.Unavailable["spot"] == nil ||
		len(out.Tools) != 0 {
		t.Fatalf("missing tools disabled registration or opened route: %v", err)
	}
	if err = os.Remove(filepath.Join(h.root, "release.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = productionController(t.Context(), h.state, h.connections, h.executable); err == nil {
		t.Fatal("running output supplied its own authority")
	}
	h.publish(t, "release.json", h.accepted)
}

func TestFleetR9_ProductionReaders(t *testing.T) {
	h := productionFixture(t)
	t.Run("missing-operations", h.missingOperations)
	site := h.open(t)
	const id = "original"
	t.Run("absent-authority", func(t *testing.T) { h.check(t, site, id, false) })
	original := h.approve(t, id)
	t.Run("fixed-older-code", func(t *testing.T) {
		sel := h.jobs[id].Binding.Selection
		if sel.InstalledCommit == "" || sel.InstalledCommit == sel.CodeCommit {
			t.Fatal("lost installed declaration")
		}
		h.check(t, site, id, true)
		t.Logf(
			"code=%s installed=%s runtime=%s policy=%s",
			sel.CodeCommit,
			sel.InstalledCommit,
			h.accepted.Runtime.Commit,
			h.pins.Policy.Sha256,
		)
	})
	h.save(t, "later")
	later := h.approve(t, "later")
	t.Run("later-project", func(t *testing.T) { h.check(t, site, "later", true) })
	t.Run("restart", func(t *testing.T) { h.check(t, h.open(t), id, true) })
	t.Run("substituted-receipt", func(t *testing.T) {
		old := h.protected[id]
		h.protected[id] = h.protected["later"]
		before, reads := h.Worker.Owners+h.Worker.Reads, h.proofs
		inv, err := site.Inventory(t.Context(), h.jobs[id].Binding, h.At)
		if err == nil || len(inv.Routes) != 0 || h.proofs <= reads || h.Worker.Owners+h.Worker.Reads != before {
			t.Fatal("receipt substitution bypassed independent verification")
		}
		t.Logf("protected reads=%d execution contacts=%d", h.proofs-reads, h.Worker.Owners+h.Worker.Reads-before)
		h.protected[id] = old
	})
	t.Run("stale-workspace", func(t *testing.T) {
		path := filepath.Join(h.jobs[id].Binding.Checkout.Directory, "unapproved")
		if err := os.WriteFile(path, []byte("edited"), 0600); err != nil {
			t.Fatal(err)
		}
		h.check(t, site, id, false)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("swapped-release", func(t *testing.T) {
		h.output = t.TempDir()
		h.check(t, site, id, false)
		h.output = h.accepted.Runtime.Output
		swapped := h.accepted
		swapped.Runtime.DescriptorSHA256 = policyHash("substitute")
		h.publish(t, "release.json", swapped)
		h.check(t, site, id, false)
		h.publish(t, "release.json", h.accepted)
	})
	t.Run("swapped-mapping", func(t *testing.T) {
		mapping := h.Worker.Binding.Mapping
		h.Worker.Binding.Mapping = "substitute"
		h.check(t, site, id, false)
		h.Worker.Binding.Mapping = mapping
		h.Origin.Binding.Mapping = "substitute"
		h.check(t, site, id, false)
		h.Origin.Binding.Mapping = h.origin.Mapping
		h.originHost.boot = "other"
		h.check(t, site, id, false)
		h.originHost.boot = h.origin.BootID
	})
	t.Run("substituted-occurrence", func(t *testing.T) {
		if err := os.Rename(filepath.Join(h.root, later), filepath.Join(h.root, original)); err != nil {
			t.Fatal(err)
		}
		h.check(t, site, id, false)
		h.approve(t, id)
	})
	t.Run("changed-policy", func(t *testing.T) {
		h.publish(t, "policy.json", servicePolicy{PolicyDeployment: h.deployment})
		h.check(t, site, id, false)
	})
	t.Run("unchanged-files", func(t *testing.T) {
		for name, expected := range h.Files {
			data, err := os.ReadFile(filepath.Join(h.Config, name))
			if err != nil || string(data) != expected {
				t.Fatal("service settings changed", name)
			}
		}
	})
}

func TestFleetR9_ProductionColdReadiness(t *testing.T) {
	h := productionFixture(t)
	const id = "original"
	name := h.approve(t, id)
	var approved approvedOccurrence
	if _, err := protectedRecord(filepath.Join(h.state.StateDir, "fleet-authority"), name, &approved); err != nil {
		t.Fatal(err)
	}
	approved.Fence = nil
	h.publish(t, name, approved)
	delete(h.receipts, id)
	delete(h.protected, id)
	site := h.open(t)
	for range 2 {
		inv, err := site.Inventory(t.Context(), h.jobs[id].Binding, h.At)
		if err != nil || len(inv.Routes) != 1 || len(inv.Findings) == 0 || inv.Findings[0].Code != "cold" {
			t.Fatalf("production cold routes=%d findings=%v err=%v", len(inv.Routes), inv.Findings, err)
		}
	}
	if h.reads < 2 || h.proofs != 0 {
		t.Fatalf("reads=%d proofs=%d", h.reads, h.proofs)
	}
}
