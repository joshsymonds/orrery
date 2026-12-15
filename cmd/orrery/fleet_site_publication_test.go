package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func publicationGrant(req *fv.FleetRequest, m *fv.FleetMachine) ft.Grant {
	return ft.Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{req.RequestId}}},
		},
		Ruling: &fv.FleetRecord{
			RecordId: "ruling",
			Body: &fv.FleetRecord_Ruling{
				Ruling: &fv.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fv.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		Lease: &fv.FleetRecord{
			RecordId: "lease",
			Body: &fv.FleetRecord_Lease{
				Lease: &fv.FleetLease{RulingId: "ruling", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
		Attempt: &fv.FleetRecord{
			RecordId: "attempt",
			Body: &fv.FleetRecord_Attempt{
				Attempt: &fv.FleetAttempt{LeaseId: "lease", GrantId: "grant", HolderId: "holder", Machine: m},
			},
		},
	}
}

func TestFleetR9_SitePublication(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	root := t.TempDir()
	remoteOK(t, os.Chmod(root, 0700))
	exe, installed := publicationRuntime(t, root)
	var release fi.RuntimeRelease
	remoteOK(t, readWorkerRecord(root, "release.json", &release))
	inst := h.Installed
	profile := inst.Resolution.Manifest.Profiles["test"]
	profile.Toolchain.Entry = "devenv"
	profile.Toolchain.LockSHA256 = remoteHash("locked")
	inst.Resolution.LockSHA256["env.lock"] = profile.Toolchain.LockSHA256
	inst.Resolution.Manifest.Profiles["test"] = profile
	inst.Catalog.Entries = []string{"devenv"}
	inst.Resolution.Declaration.Sha256 = remoteHash("approved")
	limit := fi.Limits{Tools: []string{"bin", "bin/devenv"}, Code: []string{"env.lock"}, Outputs: inst.Outputs}
	project := fi.Project{
		Origin:            h.Origin.Binding,
		Repository:        "/paper",
		CommonDir:         "/paper/.git",
		Source:            inst.Resolution.Source,
		DeclarationSHA256: inst.Resolution.Declaration.Sha256,
		Rules:             []fi.Rule{{Argv: profile.Argv, Profile: "test", Limits: limit}},
	}
	policy := fi.PolicyDeployment{Catalog: inst.Catalog, Projects: []fi.Project{project}}
	pins := installed.Pins
	var err error
	pins.Policy, pins.Capabilities, err = policy.Pins()
	remoteOK(t, err)
	b := h.Binding
	b.Arrived = h.Now()
	b.Keys = []*fv.FleetWorkKey{
		{Repository: project.Repository, Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, WorkId: "first"},
	}
	b.Selection = fleet.Selection{
		Repository:      project.Repository,
		CommonDir:       project.CommonDir,
		RequiredSource:  project.Source,
		CodeCommit:      inst.Resolution.Code.Commit,
		RequiredProfile: "test",
	}
	b.Runner, b.Policy, b.Capabilities = pins.Runner, pins.Policy, pins.Capabilities
	req, _, err := inst.Resolution.BindApprovedProfile(b)
	remoteOK(t, err)
	controller := h.Origin.Binding.Snapshot()
	controller.Controller = true
	peer := fi.FixedBinding{Controller: controller, Worker: h.Worker.Binding,
		Owner:   fi.ServiceIdentity{Principal: "owner", Protocol: fi.FixedOwner, Revision: "one"},
		Journal: fi.ServiceIdentity{Principal: "journal", Protocol: fi.FixedJournal, Revision: "one"}}
	record := workerRecord{Policy: policy, Binding: peer, Deployment: fi.Deployment{Pins: pins, Eligible: true}}
	d := fi.DeploymentID{
		Commit:           release.Commit,
		DescriptorSHA256: release.DescriptorSHA256,
		PolicySHA256:     remoteHash("policy"),
		Generation:       "first",
	}
	grant := publicationGrant(req, h.Worker.Binding.Machine)
	installed.Pins = pins
	b.Checkout.Directory = "/private/origin"
	scope, err := fi.NewBuildScope(req, b, installed, peer)
	remoteOK(t, err)
	input := scope.BindingSHA256
	for _, r := range []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt} {
		r.RequestId = req.RequestId
	}
	plan, err := ft.PreparationPlan(grant, input)
	remoteOK(t, err)
	reach := inst.Paths[0].Reach
	intent := ft.Intent{Grant: grant, Plan: plan, Route: reach.Route}
	digest, err := fi.RequestSHA256(req)
	remoteOK(t, err)
	e := fi.OccurrenceEvidence{
		Tools: limit.Tools, BindingSHA256: input, Protocol: fi.ApprovalProtocol,
		Deployment:    d,
		Owner:         peer.Owner,
		Journal:       peer.Journal,
		RequestID:     req.RequestId,
		RequestSHA256: digest,
		JobSHA256:     remoteHash("job"),
		Builder:       peer.Worker.Name,
		Route:         reach.Route,
		Scope: fi.Scope{
			Outputs: limit.Outputs,
			Objects: []fi.ObjectPin{
				{
					Use:    ft.Code,
					Path:   "env.lock",
					Commit: b.Selection.CodeCommit,
					Kind:   "blob", OID: "lock", Mode: 0100644,
					SHA256: profile.Toolchain.LockSHA256,
				},
			},
		},
	}
	expected, err := e.Digest(plan.Fence)
	remoteOK(t, err)
	observe := func(ch *inventorytest.Channel) fleet.Observation {
		a := ch.Binding
		return fleet.Observation{
			Host:      a.Name,
			Machine:   a.Machine,
			BootID:    a.BootID,
			Mapping:   a.Mapping,
			Freshness: ch.Status.Peer.Freshness,
		}
	}
	tool := inst.Endpoints[1].Policy.Tool
	tool.Entry, tool.TrustDomain, tool.Runner = "devenv", "local", pins.Runner
	tool.LockSHA256 = profile.Toolchain.LockSHA256
	tool.ClosureSHA256 = ""
	facts := localDeployment{
		Local:      fi.LocalPolicy{Tool: tool, Limits: limit},
		Authority:  project.Origin,
		Origin:     observe(h.Origin),
		Reach:      reach,
		Resolution: inst.Resolution,
		Builder:    h.Worker.Binding.Name,
	}
	host := workerHost{executable: func() (string, error) { return exe, nil }}
	reads := 0
	open := func() sitePublication {
		return sitePublication{
			tools: host.releaseReader(root),
			root:  root,
			read:  func() (workerRecord, error) { return record, nil },
			startup: fi.StartupSources{
				Release:    func(context.Context) (fi.RuntimeRelease, error) { return release, nil },
				Deployment: func(context.Context) (fi.DeploymentID, error) { return d, nil },
			},
			journal: func(_ context.Context, key ft.Key) (ft.OwnerEvidence, error) {
				reads++
				if key.RequestID != req.RequestId || key.AttemptID != grant.Attempt.RecordId {
					return ft.OwnerEvidence{}, fi.ErrApprovalStale
				}
				return ft.OwnerEvidence{
					Intent:         intent,
					ApprovalDigest: expected,
					Pins:           []*fv.FleetPins{req.Pins},
					History: fleet.History{
						Request: req,
						Records: []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt},
					},
				}, nil
			},
			runtime: func(call context.Context, commit string) (fi.Runtime, error) { return host.runtime(call, root, commit) },
			local: func(context.Context, fi.DeploymentID, *fv.FleetRequest, fleet.Route) (localDeployment, error) {
				return facts, nil
			},
			sample: func(context.Context) (ft.WorkerIdentity, error) {
				return ft.WorkerIdentity{
					Observation: observe(h.Worker),
					Helper:      pins.Helper,
					Runner:      pins.Runner,
					AsOf:        h.At,
				}, nil
			},
		}
	}
	refusals := 0
	refuse := func(err error) {
		t.Helper()
		if err == nil {
			t.Fatal("accepted unauthorized publication")
		}
		refusals++
	}
	pub := open()
	counters := new(publicationBuilds)
	client := counters.client(pub, peer)
	build := fi.BuildRequest{Scope: scope, Fence: plan.Fence, Route: e.Route}
	record.Deployment.Eligible = false
	_, err = client.Read(ctx, scope)
	refuse(err)
	record.Deployment.Eligible = true
	cold, err := client.Read(ctx, scope)
	remoteOK(t, err)
	if !cold.Cold || cold.Receipt != nil || reads != 0 || counters.evaluations != 0 {
		t.Fatal("inventory consulted grant or produced tools")
	}
	_, err = client.Produce(ctx, build)
	refuse(err)
	if counters.evaluations != 0 || counters.transfers != 0 {
		t.Fatal("work without site approval")
	}
	t.Logf(
		"verified cold inventory before approval, withheld evaluations=%d transfers=%d",
		counters.evaluations,
		counters.transfers,
	)
	_, err = pub.current(ctx, grant, e.Route)
	refuse(err)
	intent.CancelRequested = true
	refuse(pub.accept(ctx, peer, e, plan.Fence))
	intent.CancelRequested = false
	facts.Local.Limits.Code = nil
	refuse(pub.accept(ctx, peer, e, plan.Fence))
	facts.Local.Limits.Code = limit.Code
	wrong := e
	wrong.Route.Name = "elsewhere"
	refuse(pub.accept(ctx, peer, wrong, plan.Fence))
	other := proto.CloneOf(plan.Fence)
	other.LeaseId = "different"
	refuse(pub.accept(ctx, peer, e, other))
	bad := e
	bad.JobSHA256 = remoteHash("substitution")
	refuse(pub.accept(ctx, peer, bad, plan.Fence))
	publicationExchange(t, h, pub, peer, pins, e, plan.Fence)
	// Lose the acknowledgement. Only a fresh journal check and local read
	// can recover this receipt. No second delivery or evaluation.
	wrongBuild := build
	wrongBuild.Fence = other
	_, err = client.Produce(ctx, wrongBuild)
	refuse(err)
	receipt, err := client.Produce(ctx, build)
	remoteOK(t, err)
	protected, err := client.Protected(ctx, build)
	remoteOK(t, err)
	remoteOK(t, receipt.Verify(build, b, protected))
	client = counters.client(open(), peer)
	ready, err := client.Read(ctx, scope)
	remoteOK(t, err)
	if ready.Cold || ready.Receipt == nil {
		t.Fatal("lost publication")
	}
	remoteOK(t, ready.Receipt.Verify(build, b, protected))
	reused, err := client.Produce(ctx, build)
	remoteOK(t, err)
	remoteOK(t, reused.Verify(build, b, protected))
	if counters.evaluations != 1 || counters.transfers != 0 {
		t.Fatal("replayed production or transferred tools")
	}
	t.Logf(
		"granted build publication=%s verified restart and reuse evaluations=%d transfers=%d",
		protected,
		counters.evaluations,
		counters.transfers,
	)
	restarted := fi.GrantSite(open().current)
	restarted.Publication = host.publication(
		WorkerState{StateDir: root},
		hostrelay.FixedPeer{Binding: peer},
		&hostrelay.WorkerService{Tools: client.Exchange},
	)
	access, err := restarted.Current(ctx, grant, e.Route)
	remoteOK(t, err)
	if access.Policy.Tool.ClosureSHA256 != receipt.Evidence.ClosureSHA256 || access.Policy.BuildInput != input ||
		access.Policy.Tool.TrustDomain != "local" {
		t.Fatal("recovery lost independent pins")
	}
	// Promotion changes the manifest fence on the same attempt. It needs
	// its own approval, and still verifies the original build publication.
	preparation := expected
	intent.Plan.Manifest = &wire.Manifest{
		Pins: req.Pins,
		Tool: &wire.Tool{ClosureSha256: receipt.Evidence.ClosureSHA256},
	}
	intent.Plan.Fence = proto.CloneOf(plan.Fence)
	intent.Plan.Fence.ManifestSha256, err = ft.ManifestSHA256(intent.Plan.Manifest)
	remoteOK(t, err)
	promoted := e
	promoted.Scope.Objects = append(promoted.Scope.Objects, receipt.Evidence.Members...)
	expected, err = promoted.Digest(intent.Plan.Fence)
	remoteOK(t, err)
	_, err = restarted.Current(ctx, grant, e.Route)
	refuse(err)
	facts.Local.Limits.Tools = []string{"bin"}
	refuse(pub.accept(ctx, peer, promoted, intent.Plan.Fence))
	facts.Local.Limits.Tools = limit.Tools
	remoteOK(t, pub.accept(ctx, peer, promoted, intent.Plan.Fence))
	active, err := restarted.Current(ctx, grant, e.Route)
	remoteOK(t, err)
	if active.Policy.Tool.ClosureSHA256 != receipt.Evidence.ClosureSHA256 || counters.evaluations != 1 ||
		counters.transfers != 0 {
		t.Fatal("promotion lost original production")
	}
	t.Logf(
		"preparation=%s execution=%s separate approval verified, narrower tool disclosure denied",
		preparation,
		expected,
	)
	facts.Local.Limits.Code = nil
	_, err = restarted.Current(ctx, grant, e.Route)
	refuse(err)
	facts.Local.Limits.Code = limit.Code
	d.Generation = "second"
	_, err = restarted.Current(ctx, grant, e.Route)
	refuse(err)
	files, err := os.ReadDir(root)
	remoteOK(t, err)
	publications := 0
	for _, f := range files {
		if len(f.Name()) >= 9 && f.Name()[:9] == "approval-" {
			publications++
		}
	}
	if publications != 2 {
		t.Fatalf("published %d receipts", publications)
	}
	t.Logf(
		"granted approval=%s job=%s publications=%d journal reads=%d refusals=%d narrower local limits, route/fence substitution, lost acknowledgement recovered after restart, rotated generation refused",
		expected,
		e.JobSHA256,
		publications,
		reads,
		refusals,
	)
}

type approvalOwner struct {
	*inventorytest.Channel
	ft.OwnerHandoff
}

func publicationExchange(
	t *testing.T,
	h *inventorytest.Home,
	pub sitePublication,
	peer fi.FixedBinding,
	pins fleet.ExecutionPins,
	e fi.OccurrenceEvidence,
	fence *wire.Fence,
) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	who := new(remoteWho)
	const secret = "synthetic"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  secret,
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: peer.Worker.Name, Address: "lab.invalid:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	remoteOK(t, err)
	who.addr = relay.Addr().String()
	pin := hostrelay.FixedPeer{
		Binding: peer,
		Current: func(context.Context) (fi.FixedBinding, error) { return peer, nil },
	}
	registration := &remoteRegistration{Context: ctx, ready: make(chan struct{})}
	stopped := make(chan error, 2)
	go func() { stopped <- relay.Serve(ctx) }()
	go func() {
		stopped <- relay.ServeExchanges(pin)(registration, peer.Owner, func(context.Context, ft.EvidenceStream) error { return fi.ErrApprovalAbsent })
	}()
	defer func() {
		cancel()
		for range 2 {
			if stopErr := <-stopped; stopErr != nil {
				t.Error(stopErr)
			}
		}
	}()
	<-registration.ready
	h.Worker.Status.Installed = pins
	dest := fi.Destination{
		Installed: func(context.Context) (fleet.Authority, fleet.ExecutionPins, error) { return peer.Worker, pins, nil },
		Owner:     approvalOwner{Channel: h.Worker},
		Authority: ft.DestinationAuthority{
			Clock:    &remoteJournal{Home: h},
			Evidence: pub.journal,
			Sample:   pub.sample,
			Site:     fi.GrantSite(pub.current),
		},
	}
	var deliveries, evaluations, transfers atomic.Int32
	done := make(chan error, 1)
	service := hostrelay.WorkerService{Destination: func() *fi.Destination { return &dest },
		Approve: func(call context.Context, p fi.FixedBinding, ev fi.OccurrenceEvidence, f *wire.Fence) error {
			deliveries.Add(1)
			done <- pub.accept(call, p, ev, f)
			return io.ErrUnexpectedEOF
		},
		Build: func(context.Context, fi.BuildRequest) (fi.BuildReceipt, error) {
			evaluations.Add(1)
			return fi.BuildReceipt{}, fi.ErrApprovalAbsent
		},
		Receive: func(context.Context, ft.Execution, io.ReadWriter) error {
			transfers.Add(1)
			return fi.ErrApprovalAbsent
		},
	}
	registrations := observeWorkerRegistrations(relay.Worker(pin))
	_, err = service.Open(hostrelay.ForwardConfig{Address: who.addr, Secret: secret}, who, pin)(ctx, peer.Journal)
	remoteOK(t, err)
	registrations.await(ctx, t, 1)
	if registered := registrations.published.Load(); registered != 1 {
		t.Fatalf("worker registrations=%d before approval", registered)
	}
	t.Logf("worker registrations=%d before approval", registrations.published.Load())
	req, err := http.NewRequestWithContext(ctx, "ORRERY", "http://"+who.addr+"/private/fleet/owner?services", nil)
	remoteOK(t, err)
	req.Header.Set("Upgrade", "orrery-owner")
	req.Header.Set(protocol.HeaderHost, peer.Worker.Name)
	req.Header.Set(protocol.HeaderSecret, secret)
	resp, err := http.DefaultClient.Do(req)
	remoteOK(t, err)
	remoteOK(t, resp.Body.Close())
	if resp.StatusCode != http.StatusForbidden || deliveries.Load() != 0 {
		t.Fatal("forwarded approval accepted")
	}
	client := relay.Worker(pin)
	conn := client.Approvals(ctx)
	current, version, err := conn.Current(ctx)
	remoteOK(t, err)
	if !current.Matches(peer) || version != fi.ApprovalProtocol {
		t.Fatal("negotiation mismatch")
	}
	if err = conn.Deliver(ctx, e, fence); err == nil || deliveries.Load() != 1 {
		t.Fatalf("lost acknowledgement: deliveries=%d err=%v", deliveries.Load(), err)
	}
	remoteOK(t, <-done)
	if transfers.Load() != 0 || evaluations.Load() != 0 {
		t.Fatal("approval started work")
	}
	t.Logf(
		"forwarding denied, lost acknowledgement on restricted service deliveries=%d evaluations=%d transfers=%d",
		deliveries.Load(),
		evaluations.Load(),
		transfers.Load(),
	)
}

type publicationBuilds struct{ evaluations, transfers int }

func (c *publicationBuilds) client(pub sitePublication, peer fi.FixedBinding) fi.BuildClient {
	site := fi.GrantSite(pub.current)
	install := fi.BuildInstallation{
		Root:         pub.root,
		Runtime:      pub.tools,
		Current:      func(context.Context) (fi.FixedBinding, error) { return peer, nil },
		Evidence:     pub.journal,
		Authority:    site,
		Restrictions: site,
		Exchange: func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error {
			c.transfers++
			return fi.ErrApprovalAbsent
		},
	}
	evaluate := fi.IsolatedBuild(func(_ context.Context, dir string, _ fi.Runtime, _ fi.BuildInputs) error {
		c.evaluations++
		data, err := os.ReadFile(filepath.Join(dir, "work/env.lock"))
		if err != nil || string(data) != "locked" {
			return fi.ErrApprovalStale
		}
		bin := filepath.Join(dir, "export/bin")
		if mkdirErr := os.MkdirAll(bin, 0700); mkdirErr != nil {
			return mkdirErr
		}
		return os.WriteFile(filepath.Join(bin, "devenv"), []byte("tool"), 0700)
	})
	return fi.BuildClient{
		Builder: peer,
		Runtime: pub.tools,
		Exchange: func(ctx context.Context, call fi.BuildCall) (fi.BuildReply, error) {
			service, cold, err := openWorkerBuild(ctx, install, &pub, call, nil)
			if err != nil || cold {
				return fi.BuildReply{Cold: cold}, err
			}
			service.Exports, err = evaluate.Exports(service.Exports.ExportServices)
			if err != nil {
				return fi.BuildReply{}, err
			}
			return service.Handle(ctx, call)
		},
	}
}

func publicationRuntime(t *testing.T, root string) (string, fi.Runtime) {
	t.Helper()
	exe, _ := remoteRuntime(t, root)
	var release fi.RuntimeRelease
	remoteOK(t, readWorkerRecord(root, "release.json", &release))
	share := filepath.Join(release.Output, "share/orrery")
	remoteOK(t, os.Chmod(share, 0700))
	const store = "/nix/store/tool"
	selector := map[string]any{
		"System": map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH],
		"Lock":   remoteHash("locked"),
		"Entry":  "devenv",
	}
	selector["Inputs"] = fi.BuildInputs{
		Files: []string{"env.lock"}, FileSHA256: map[string]string{"env.lock": remoteHash("locked")},
		Nix: store, Bash: store, Devenv: store, Coreutils: store, Store: map[string]string{store: remoteHash("nar")},
		NixSHA256: remoteHash("nix"), RegistrationSHA256: remoteHash("db"),
	}
	bootstrap, err := json.Marshal(selector)
	remoteOK(t, err)
	delete(selector, "Inputs")
	selector["Members"] = []fi.ObjectPin{
		{Use: fi.ToolMaterial, Kind: "tool", Path: "bin", Mode: uint32(os.ModeDir | 0700), SHA256: remoteHash("")},
		{Use: fi.ToolMaterial, Kind: "tool", Path: "bin/devenv", Mode: 0700, SHA256: remoteHash("tool")},
	}
	disclosure, err := json.Marshal(selector)
	remoteOK(t, err)
	path := filepath.Join(share, "fleet-runtime")
	desc, err := os.ReadFile(path)
	remoteOK(t, err)
	remoteOK(t, os.Remove(path))
	descriptor := string(desc) + remoteHash(string(bootstrap)) + " " + remoteHash(string(disclosure)) + "\n"
	remoteOK(t, os.Mkdir(filepath.Join(share, "entry"), 0700))
	for name, data := range map[string]string{"fleet-runtime": descriptor, "fleet-bootstrap": string(bootstrap), "fleet-disclosure": string(disclosure), "entry/env.lock": "locked"} {
		remoteOK(t, os.WriteFile(filepath.Join(share, name), []byte(data), 0555))
	}
	remoteOK(t, os.Chmod(share, 0555))
	release.DescriptorSHA256 = remoteHash(descriptor)
	remoteWrite(t, filepath.Join(root, "release.json"), release)
	host := workerHost{executable: func() (string, error) { return exe, nil }}
	installed, err := host.runtime(t.Context(), root, release.Commit)
	remoteOK(t, err)
	return exe, installed
}
