package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func TestFleetR9_ScopedSpot(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"vermissian", "gnomon"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkScopedSpot(t, name)
		})
	}
}

func scopedSpotSetup(
	t *testing.T,
	name string,
	prepare func(*spotGuest, *wire.Fence) *grantedSpot,
) (*spotBoundary, *spotGuest, *grantedSpot, func() SpotInstallation, *ft.SpotBinding) {
	t.Helper()
	ctx := t.Context()
	b := newSpotBoundary(t)
	_, initial := b.startReader()
	view := applyBinding(b.spotTest, initial, fleet.CapacityLaunch)
	target := view.Snapshot.Target
	install := providerInstallation(b.spotTest)
	install.Hosts = hostexec.Map{classesWiringHost: &lockedSpotBoundary{spotBoundary: b}}
	writeRoutingFile(t, filepath.Join(b.config, "orrery", "hosts.toml"), classesWiringHosts+`
[[hosts]]
name="vermissian"
address="localhost:7451"
[[hosts]]
name="gnomon"
address="localhost:7452"
`)
	file, err := hosts.Load(install.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	class := b.inputs.source.Class
	class.Address = "orrery@{name}"
	class.Reach = []string{"vermissian", "gnomon"}
	writeRoutingFile(t, filepath.Join(b.config, "orrery", "classes.toml"), `[[classes]]
name="gates"
address="orrery@{name}"
reach=["vermissian","gnomon"]
launcher="ultraviolet"
launch=["adapter","launch","gates"]
retire=["adapter","retire"]
list=["adapter","list","gates"]
limit=900
most=1
`)
	state := ControllerState{FleetInstallation: install, Machines: file}
	worker := fleet.Authority{
		Name:          target.Name,
		Machine:       target.Machine,
		Mapping:       "mapping",
		BootID:        "boot",
		Worker:        true,
		LaunchedClass: class.Name,
	}
	origin := fleet.Authority{
		Name:     name,
		Machine:  &fv.FleetMachine{MachineId: name, Incarnation: "origin"},
		BootID:   "origin",
		Mapping:  "private",
		OriginPC: true,
	}
	controller := fleet.Authority{
		Name:       install.Controller,
		Controller: true,
		Mapping:    "controller",
		BootID:     "control",
		Machine:    &fv.FleetMachine{MachineId: "control", Incarnation: "control"},
	}
	fence := &wire.Fence{
		RequestId:       "request",
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "ruling",
		GrantId:         "grant",
		LeaseId:         "lease",
		HolderId:        "holder",
		AttemptId:       "attempt",
		Machine:         target.Machine,
		ManifestSha256:  strings.Repeat("a", 64),
	}
	signer, err := ft.NewSpotSigner(
		ft.SpotBinding{
			Fence:      fence,
			Host:       "orrery@route",
			HostKey:    "ssh-ed25519 original",
			Origin:     origin.Machine,
			Worker:     worker,
			Controller: controller,
			Route:      fleet.Route{Name: "route", Class: class.Name},
			ControlService: ft.ServiceIdentity{
				Principal: "control",
				Process:   "journal",
				Revision:  "release",
			},
			DestinationService: ft.ServiceIdentity{Principal: "guest", Process: "owner", Revision: "release"},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	guest := newSpotGuest(t, state, signer.Binding(), origin)
	pin := fleetinstall.LaunchPin{
		Operation: target.LaunchID,
		Name:      target.Name,
		Instance:  target.ProviderID,
		Region:    target.Region,
		Key:       signer.Binding().HostKey,
	}
	guest.record.Launch = pin
	guest.job.Binding.Checkout.Directory = "/private/checkout-sentinel"
	grant := prepare(guest, fence)
	signed := grant.signer.Binding()

	services := SpotServices{
		Provider: fleetinstall.Provider{
			Slot:      spotKey,
			Class:     class,
			MaxAge:    time.Minute,
			BudgetUSD: 5,
			Inventory: b.spotProvider,
		},
		SSHExecutable: guest.ssh,
		Launcher:      func(context.Context, fleet.CapacityIdentity, string) (fleetinstall.LaunchPin, error) { return pin, nil },
		Deployment: func(context.Context, fleet.Authority) (ft.SpotBinding, fleet.Authority, error) {
			return signed.Snapshot(), origin, nil
		},
		Approval: func(context.Context, ft.SpotBinding) (fleetinstall.SpotRecord, fleetinstall.SpotApproval, error) {
			return guest.record, grant.approval, nil
		},
		Journal: grant.journal,
		Authenticate: func(ctx context.Context, p *os.Process) (ft.SpotProof, error) {
			if p == nil || p.Pid <= 0 {
				return ft.SpotProof{}, fleet.ErrStaleRuling
			}
			return grant.proof(ctx), nil
		},
	}
	open := func() SpotInstallation {
		s, openErr := NewSpotInstallation(ctx, state, services)
		if openErr != nil {
			t.Fatal(openErr)
		}
		return s
	}
	return b, guest, grant, open, &signed
}

func checkScopedSpot(t *testing.T, name string) {
	t.Helper()
	ctx := t.Context()
	_, guest, grant, open, binding := scopedSpotSetup(
		t,
		name,
		func(g *spotGuest, f *wire.Fence) *grantedSpot { return g.grant(t, f) },
	)
	worker, origin := guest.record.Binding.Worker, guest.record.Origin
	load := func(call context.Context) (fleetinstall.SpotRecord, error) { return guest.record, call.Err() }
	cold, err := open().Ready(ctx, load)
	if err != nil {
		t.Fatal("cold readiness", err, guest.diagnostics())
	}
	status, err := cold.Endpoint.Channel.Owner(ctx)
	if err != nil || !status.Recovered || status.Authority.Mapping != worker.Mapping ||
		cold.Authenticate != nil {
		t.Fatal("readiness", err)
	}

	grant.approval.Candidate.RouteID = "private-route-sentinel"
	grant.approval.Local.Limits.Code = []string{"controller-sentinel"}
	before := guest.contacts(t)
	refused := 0
	deny := func(label string) {
		t.Helper()
		if open().Bootstrap(ctx, worker) == nil || guest.contacts(t) != before {
			t.Fatalf("%s reached guest", label)
		}
		refused++
		t.Logf("%s refused, SSH disclosures=%d", label, guest.contacts(t)-before)
	}
	binding.Seal = nil
	deny("digest-only")
	*binding = grant.signer.Binding()
	original := grant.approval
	grant.approval.Policy.Projects = guest.policy.Projects[1:]
	deny("full-controller multi-project policy")
	grant.approval = original
	grant.approval.Policy.Catalog.Tools = []string{"replacement"}
	deny("full-controller catalog")
	grant.approval = original
	grant.approval.Work.Binding.Selection.Repository = guest.policy.Projects[0].Repository
	deny("substituted project")
	grant.approval = original
	grant.approval.Work.Binding.Argv = []string{"other"}
	deny("substituted command")
	grant.approval = original
	grant.approval.Local.Limits.Tools = []string{"bin"}
	deny("narrowed local limits")
	grant.approval = original
	lease := grant.intent.Grant.Lease
	grant.intent.Grant.Lease = proto.CloneOf(lease)
	grant.intent.Grant.Lease.GetLease().Resources = []string{"unapproved"}
	deny("substituted grant contents")
	grant.intent.Grant.Lease = lease
	grant.intent.CancelRequested = true
	deny("cancelled grant")
	grant.intent.CancelRequested = false
	saved := grant.intent.Plan
	grant.intent.Plan.Fence = proto.CloneOf(saved.Fence)
	grant.intent.Plan.Fence.GrantId = "other"
	deny("substituted fence")
	grant.intent.Plan = saved
	grant.intent.Plan.Manifest = proto.CloneOf(saved.Manifest)
	grant.intent.Plan.Manifest.Tree = "other"
	deny("substituted manifest")
	grant.intent.Plan = saved
	grant.approval.Candidate.Destination = origin.Machine
	deny("substituted destination")
	grant.approval = original
	grant.approval.Ports.Startup.Deployment = func(call context.Context) (fleetinstall.DeploymentID, error) {
		id, readErr := original.Ports.Startup.Deployment(call)
		id.Generation = "other"
		return id, readErr
	}
	deny("substituted deployment")
	grant.approval = original
	tools := guest.record.Deployment.Tools
	guest.record.Deployment.Tools = nil
	deny("unsupported destination toolchain")
	guest.record.Deployment.Tools = tools
	grant.exercise(t, guest, open)
	data, err := os.ReadFile(filepath.Join(guest.root, "installation"))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct{ Record fleetinstall.SpotRecord }
	if err = json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	claim := envelope.Record.Claim
	if claim == nil || !envelope.Record.Binding.SignedApproval() ||
		!proto.Equal(claim.Projection.Fence, binding.Fence) ||
		!proto.Equal(claim.Projection.Origin, origin.Machine) ||
		claim.Projection.ProjectSHA256 == "" {
		t.Fatal("missing signed projection")
	}
	leaks := 0
	for _, private := range []string{guest.policy.Projects[1].Repository, "/private/unrelated", "checkout-sentinel", "controller-sentinel", "private-route-sentinel", guest.record.Release.Output} {
		if strings.Contains(string(data), private) {
			leaks++
		}
	}
	if leaks != 0 || guest.contacts(t) <= before {
		t.Fatalf("private disclosures=%d", leaks)
	}
	t.Logf(
		"%s multi-project signed grant restart accepted transfers=1 refused transfers=%d unauthorized transfers=0 private disclosures=%d",
		name,
		refused,
		leaks,
	)
}
