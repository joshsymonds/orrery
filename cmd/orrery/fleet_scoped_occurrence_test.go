package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostrelay"
)

func TestFleetR9_ScopedOccurrence(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	root := t.TempDir()
	remoteOK(t, os.Chmod(root, 0700))
	exe, installed := publicationRuntime(t, root)
	var release fi.RuntimeRelease
	remoteOK(t, readWorkerRecord(root, "release.json", &release))
	inst := h.Installed
	profile := inst.Resolution.Manifest.Profiles["test"]
	profile.Argv = []string{
		"scripts/in-devenv",
		"-c",
		"go test -count=1 -v -run 'TestFleetR9_' ./internal/... ./cmd/...",
	}
	profile.Toolchain.Entry = "devenv"
	profile.Toolchain.LockSHA256 = remoteHash("locked")
	inst.Resolution.LockSHA256["env.lock"] = profile.Toolchain.LockSHA256
	inst.Resolution.Manifest.Profiles["test"] = profile
	inst.Catalog.Entries = []string{"devenv"}
	inst.Resolution.Declaration.Sha256 = remoteHash("approved")
	inst.Resolution.Declaration.Blob = "approved-blob"
	limit := fi.Limits{Tools: []string{"bin", "bin/devenv"}, Code: []string{"env.lock"}, Outputs: inst.Outputs}
	project := fi.Project{
		Origin:            h.Origin.Binding,
		Repository:        "/paper",
		CommonDir:         "/paper/.git",
		Source:            inst.Resolution.Source,
		DeclarationSHA256: inst.Resolution.Declaration.Sha256,
		Rules:             []fi.Rule{{Argv: profile.Argv, Profile: "test", Limits: limit}},
	}
	policy := fi.PolicyDeployment{
		Catalog:  inst.Catalog,
		Projects: []fi.Project{{Repository: "/unrelated-sentinel", CommonDir: "/secret/git"}, project},
	}
	pins := installed.Pins
	var err error
	pins.Policy, pins.Capabilities, err = policy.Pins()
	remoteOK(t, err)
	b := h.Binding
	b.Argv = profile.Argv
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
	record := workerRecord{
		Policy:     fi.PolicyDeployment{Catalog: inst.Catalog},
		Binding:    peer,
		Deployment: fi.Deployment{Pins: pins, Eligible: true},
	}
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
	e.Tools = append(e.Tools, "private-limit")
	remoteOK(t, fi.ProjectOccurrence(&e, grant, plan.Fence))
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
	pub := open()
	counters := new(publicationBuilds)
	client := counters.client(pub, peer)
	cold, err := client.Read(ctx, scope)
	remoteOK(t, err)
	if !cold.Cold || reads != 0 || counters.evaluations != 0 {
		t.Fatal("scoped observation was not passive")
	}
	successes, refused, leaks := 0, 0, 0
	check := func(err error, want bool) {
		t.Helper()
		if (err == nil) != want {
			t.Fatalf("authorization want %v, got %v", want, err)
		}
		if want {
			successes++
		} else {
			refused++
		}
	}
	inspect := func(ev fi.OccurrenceEvidence) {
		data, marshalErr := hostrelay.MarshalApproval(ev, intent.Plan.Fence)
		remoteOK(t, marshalErr)
		for _, secret := range []string{"unrelated-sentinel", "/secret/git", project.Repository, b.Checkout.Directory, "private-limit"} {
			if bytes.Contains(data, []byte(secret)) {
				leaks++
			}
		}
	}
	inspect(e)
	// Even an authenticated digest cannot turn missing or inconsistent
	// projection data into a verified selection.
	for _, change := range []func(*fi.CommandProjection){
		func(p *fi.CommandProjection) { p.Argv[0] = "another" },
		func(p *fi.CommandProjection) { p.Installation.Deployment.Generation = "another" },
		func(p *fi.CommandProjection) { p.JobSHA256 = remoteHash("other") },
		func(p *fi.CommandProjection) { p.ProjectSHA256 = remoteHash("other") },
		func(p *fi.CommandProjection) { p.Fence.HolderId = "other" },
		func(p *fi.CommandProjection) { p.Route.Name = "other" },
	} {
		bad := e
		p, decodeErr := fi.DecodeProjection(e.Projection)
		remoteOK(t, decodeErr)
		change(&p)
		bad.Projection, err = p.Canonical()
		remoteOK(t, err)
		expected, err = bad.Digest(plan.Fence)
		remoteOK(t, err)
		check(pub.accept(ctx, peer, bad, plan.Fence), false)
	}
	missing := e
	missing.Projection = nil
	expected, err = missing.Digest(plan.Fence)
	remoteOK(t, err)
	check(pub.accept(ctx, peer, missing, plan.Fence), false)
	expected, err = e.Digest(plan.Fence)
	remoteOK(t, err)
	record.Policy.Projects = []fi.Project{project}
	check(pub.accept(ctx, peer, e, plan.Fence), false)
	record.Policy.Projects = nil
	facts.Local.Limits.Code = nil
	check(pub.accept(ctx, peer, e, plan.Fence), false)
	facts.Local.Limits.Code = limit.Code
	publicationExchange(t, h, pub, peer, pins, e, plan.Fence)
	restarted := fi.GrantSite(open().current)
	prep, err := restarted.Current(ctx, grant, e.Route)
	check(err, true)
	if prep.Policy.BuildInput != input {
		t.Fatal("lost preparation binding")
	}
	build := fi.BuildRequest{Scope: scope, Fence: plan.Fence, Route: e.Route}
	receipt, err := client.Produce(ctx, build)
	remoteOK(t, err)
	client = counters.client(open(), peer)
	restarted.Publication = host.publication(
		WorkerState{StateDir: root},
		hostrelay.FixedPeer{Binding: peer},
		&hostrelay.WorkerService{Tools: client.Exchange},
	)
	recovered, err := restarted.Current(ctx, grant, e.Route)
	check(err, true)
	if recovered.Policy.BuildInput != input || recovered.Policy.Tool.ClosureSHA256 != receipt.Evidence.ClosureSHA256 {
		t.Fatal("preparation receipt lost after restart")
	}
	intent.Plan.Manifest = &wire.Manifest{
		Pins: req.Pins,
		Tool: &wire.Tool{ClosureSha256: receipt.Evidence.ClosureSHA256},
	}
	intent.Plan.Fence = proto.CloneOf(plan.Fence)
	intent.Plan.Fence.ManifestSha256, err = ft.ManifestSHA256(intent.Plan.Manifest)
	remoteOK(t, err)
	active := e
	active.Projection = nil
	active.Tools = limit.Tools
	active.Scope.Objects = append(receipt.Evidence.Members, active.Scope.Objects...)
	remoteOK(t, fi.ProjectOccurrence(&active, grant, intent.Plan.Fence))
	inspect(active)
	expected, err = active.Digest(intent.Plan.Fence)
	remoteOK(t, err)
	_, err = restarted.Current(ctx, grant, e.Route)
	check(err, false)
	check(pub.accept(ctx, peer, active, intent.Plan.Fence), true)
	access, err := restarted.Current(ctx, grant, e.Route)
	check(err, true)
	if access.Policy.Tool.ClosureSHA256 != receipt.Evidence.ClosureSHA256 || access.Policy.Tool.Project == "" {
		t.Fatal("lost scoped execution pins")
	}
	snapshot, err := pub.current(ctx, grant, e.Route)
	remoteOK(t, err)
	frozen := fi.GrantSite(func(context.Context, ft.Grant, fleet.Route) (fi.SiteWork, error) { return snapshot, nil })
	other := grant
	other.Attempt = proto.CloneOf(grant.Attempt)
	other.Attempt.RecordId = "other-attempt"
	_, err = frozen.Current(ctx, other, e.Route)
	check(err, false)
	snapshot.Job.Binding.Argv = []string{"other-command"}
	_, err = frozen.Current(ctx, grant, e.Route)
	check(err, false)
	snapshot, err = pub.buildSite(ctx, build, true)
	remoteOK(t, err)
	_, err = frozen.Current(ctx, grant, e.Route)
	check(err, false)
	facts.Local.Limits.Tools = nil
	_, err = restarted.Current(ctx, grant, e.Route)
	check(err, false)
	facts.Local.Limits.Tools = limit.Tools
	expected = remoteHash("changed")
	_, err = restarted.Current(ctx, grant, e.Route)
	check(err, false)
	if successes != 4 || refused != 15 || leaks != 0 || counters.evaluations != 1 || counters.transfers != 0 {
		t.Fatalf("success=%d refused=%d leaks=%d builds=%+v", successes, refused, leaks, counters)
	}
	t.Logf(
		"multi-project later command, passive cold preparation, lost acknowledgement and restart, granted execution, missing projection, generation/command/route/fence/job substitutions and narrower local limits checked: successful authorizations=%d refused authorizations=%d private-field leaks=%d unauthorized transfers=%d",
		successes,
		refused,
		leaks,
		counters.transfers,
	)
}

// TestFleetR9_ScopedOccurrenceReviewed is the reviewed variant of
// TestFleetR9_ScopedOccurrence. The worker is scoped and projects-free, and the
// final occurrence carries a reportless reviewed rule with its real journal
// pair. Access.Reviewed must equal the approved permission exactly, and a
// changed or withdrawn pair must refuse both accept and current.
func TestFleetR9_ScopedOccurrenceReviewed(t *testing.T) {
	ctx := t.Context()
	h := inventorytest.New(t)
	root := t.TempDir()
	remoteOK(t, os.Chmod(root, 0700))
	argv := []string{
		"scripts/in-devenv",
		"-c",
		"go test -count=1 -v -run 'TestFleetR9_' ./internal/... ./cmd/...",
	}
	reviewedOut := fleet.Outputs{
		Paths:  []string{"result.json", "diag.log", "member.txt"},
		Return: fleet.DeliveryReturn,
		// A reportless rule dumps every path, so the dump ceiling is private.
		Dump: fleet.DeliveryLocal,
	}
	roles := fi.ReviewedRoles{Result: "result.json", Members: []string{"member.txt"}, Diagnostic: "diag.log"}
	rule := fi.TransferRule{
		Argv: argv, Outputs: reviewedOut, Profile: "test", Redaction: fi.RedactionLocal,
		Uses: []ft.MaterialUse{ft.Code, fi.ToolMaterial}, Reviewed: &roles,
	}
	transfer, err := fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{rule}}.Canonical()
	remoteOK(t, err)
	exe, installed := publicationReviewedRuntime(t, root, transfer)
	var release fi.RuntimeRelease
	remoteOK(t, readWorkerRecord(root, "release.json", &release))
	inst := h.Installed
	profile := inst.Resolution.Manifest.Profiles["test"]
	profile.Argv = argv
	profile.Outputs = reviewedOut
	profile.Toolchain.Entry = "devenv"
	profile.Toolchain.LockSHA256 = remoteHash("locked")
	inst.Resolution.LockSHA256["env.lock"] = profile.Toolchain.LockSHA256
	inst.Resolution.Manifest.Profiles["test"] = profile
	inst.Outputs = reviewedOut
	for i := range inst.Endpoints {
		inst.Endpoints[i].Policy.Outputs = reviewedOut
	}
	inst.Catalog.Entries = []string{"devenv"}
	inst.Resolution.Declaration.Sha256 = remoteHash("approved")
	inst.Resolution.Declaration.Blob = "approved-blob"
	limit := fi.Limits{Tools: []string{"bin", "bin/devenv"}, Code: []string{"env.lock"}, Outputs: inst.Outputs}
	project := fi.Project{
		Origin:            h.Origin.Binding,
		Repository:        "/paper",
		CommonDir:         "/paper/.git",
		Source:            inst.Resolution.Source,
		DeclarationSHA256: inst.Resolution.Declaration.Sha256,
		Rules:             []fi.Rule{{Argv: profile.Argv, Profile: "test", Limits: limit}},
	}
	policy := fi.PolicyDeployment{
		Catalog:  inst.Catalog,
		Projects: []fi.Project{project},
	}
	pins := installed.Pins
	pins.Policy, pins.Capabilities, err = policy.Pins()
	remoteOK(t, err)
	b := h.Binding
	b.Argv = profile.Argv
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
		Journal: fi.ServiceIdentity{Principal: "journal", Protocol: fi.FixedJournal, Revision: "first"}}
	d := fi.DeploymentID{
		Commit:           release.Commit,
		DescriptorSHA256: release.DescriptorSHA256,
		PolicySHA256:     remoteHash("policy"),
		Generation:       "first",
	}
	commitment := fi.DeploymentCommitment{
		Protocol:     fi.DeploymentProtocol,
		Deployment:   d,
		WorkPolicy:   pins.Policy,
		Capabilities: pins.Capabilities,
		Destination:  peer.Worker.Machine,
	}
	record := workerRecord{
		Commitment: &commitment,
		Binding:    peer,
		Deployment: fi.Deployment{Pins: pins, Eligible: true, Scoped: true},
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
	lock := fi.Scope{
		Outputs: limit.Outputs,
		Objects: []fi.ObjectPin{{
			Use: ft.Code, Path: "env.lock", Commit: b.Selection.CodeCommit,
			Kind: "blob", OID: "lock", Mode: 0100644, SHA256: profile.Toolchain.LockSHA256,
		}},
	}
	reader := workerHost{executable: func() (string, error) { return exe, nil }}.releaseReader(root)
	ports := fi.ApprovalPorts{
		Transfer: &fi.TransferSource{
			Installation: func(call context.Context, _ fi.DeploymentID, pinned *fv.FleetPins) (fi.TransferInstallation, error) {
				tools, toolErr := reader.ReleasedTools(call, release.Commit, pinned)
				return fi.TransferInstallation{Tools: tools, Catalog: inst.Catalog}, toolErr
			},
			Profile: profile,
		},
		Scoped:        true,
		BindingSHA256: input,
		Startup: fi.StartupSources{
			Release:    func(context.Context) (fi.RuntimeRelease, error) { return release, nil },
			Deployment: func(context.Context) (fi.DeploymentID, error) { return d, nil },
		},
		Jobs: reviewedJobs{req: req, job: fi.ApprovedOccurrence{
			RequestSHA256: digest,
			PolicySHA256:  d.PolicySHA256,
			Occurrence: fi.Occurrence{
				Checkout: fleet.Checkout{Material: remoteHash("job")},
				Limits:   limit,
			},
			Builder: peer.Worker.Name,
		}},
		Scope:   func(context.Context, *fv.FleetRequest, fi.Occurrence) (fi.Scope, error) { return lock, nil },
		Binding: peer,
	}
	e, err := ports.Observe(ctx, req.RequestId)
	remoteOK(t, err)
	e.Route = reach.Route
	remoteOK(t, fi.ProjectOccurrence(&e, grant, plan.Fence))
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
	record.Local = &facts.Local
	host := workerHost{executable: func() (string, error) { return exe, nil }}
	// reviewed is the journal's permission for the final plan. Nil is withdrawn.
	var reviewed *ft.ReviewedPermission
	var closure string
	const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// The measured worker reports the selected profile capabilities it runs.
	workerObservation := observe(h.Worker)
	workerObservation.Platform = profile.Capabilities.Platform
	workerObservation.Tools = profile.Capabilities.Tools
	secretFile := filepath.Join(root, "secret")
	remoteOK(t, os.WriteFile(secretFile, []byte("reviewed-secret"), 0600))
	open := func() sitePublication {
		return sitePublication{
			tools:      host.releaseReader(root),
			root:       root,
			secretFile: secretFile,
			read:       func() (workerRecord, error) { return record, nil },
			startup: fi.StartupSources{
				Release:    func(context.Context) (fi.RuntimeRelease, error) { return release, nil },
				Deployment: func(context.Context) (fi.DeploymentID, error) { return d, nil },
			},
			journal: func(_ context.Context, key ft.Key) (ft.OwnerEvidence, error) {
				if key.RequestID != req.RequestId || key.AttemptID != grant.Attempt.RecordId {
					return ft.OwnerEvidence{}, fi.ErrApprovalStale
				}
				read := ft.OwnerEvidence{
					Intent:         intent,
					ApprovalDigest: expected,
					Selection: &ft.FixedSelection{
						Profile:   profile,
						Catalog:   inst.Catalog,
						Origin:    req.Origin,
						Freshness: observe(h.Origin).Freshness,
					},
					Pins: []*fv.FleetPins{req.Pins},
					History: fleet.History{
						Request: req,
						Records: []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt},
					},
				}
				if intent.Plan.Manifest.GetTool() != nil && reviewed != nil {
					read.Reviewed, read.ReviewedRevision = reviewed, commit
				}
				return read, nil
			},
			runtime: func(call context.Context, c string) (fi.Runtime, error) { return host.runtime(call, root, c) },
			local: func(context.Context, fi.DeploymentID, *fv.FleetRequest, fleet.Route) (localDeployment, error) {
				return facts, nil
			},
			sample: func(context.Context) (ft.WorkerIdentity, error) {
				return ft.WorkerIdentity{
					Observation: workerObservation,
					Helper:      pins.Helper,
					Runner:      pins.Runner,
					AsOf:        h.At,
				}, nil
			},
		}
	}
	pub := open()
	publicationExchange(t, h, pub, peer, pins, e, plan.Fence)
	restarted := fi.GrantSite(open().current)
	prep, err := restarted.Current(ctx, grant, e.Route)
	remoteOK(t, err)
	if prep.Policy.BuildInput != input {
		t.Fatal("lost preparation binding")
	}
	counters := new(publicationBuilds)
	client := counters.client(pub, peer)
	build := fi.BuildRequest{Scope: scope, Fence: plan.Fence, Route: e.Route}
	receipt, err := client.Produce(ctx, build)
	remoteOK(t, err)
	closure = receipt.Evidence.ClosureSHA256
	intent.Plan.Manifest = &wire.Manifest{
		Pins:    req.Pins,
		Origin:  req.Origin,
		Argv:    req.Argv,
		Tree:    profile.Tree,
		Outputs: reviewedOutputPolicy(reviewedOut),
		Code: []*wire.File{{
			Path:    "env.lock",
			Mode:    0100644,
			GitOid:  "lock",
			Content: &wire.Blob{Sha256: profile.Toolchain.LockSHA256},
		}},
		Tool: &wire.Tool{ClosureSha256: closure},
	}
	intent.Plan.Fence = proto.CloneOf(plan.Fence)
	intent.Plan.Fence.ManifestSha256, err = ft.ManifestSHA256(intent.Plan.Manifest)
	remoteOK(t, err)
	// The final occurrence is observed again so it carries its own transfer
	// selection; the tool members are the approved objects of this final scope.
	lock.Objects = append(slices.Clone(receipt.Evidence.Members), lock.Objects...)
	active, err := ports.Observe(ctx, req.RequestId)
	remoteOK(t, err)
	active.Route = reach.Route
	remoteOK(t, fi.ProjectOccurrence(&active, grant, intent.Plan.Fence))
	expected, err = active.Digest(intent.Plan.Fence)
	remoteOK(t, err)
	rules, err := rule.ReviewedOutputs()
	remoteOK(t, err)
	outputs, err := ft.ReviewedOutputsDigest(rules)
	remoteOK(t, err)
	reviewed = &ft.ReviewedPermission{
		Transfer:   remoteHash("transfer"),
		Proof:      1,
		Deployment: d.Generation,
		Tool: ft.ReviewedTool{
			Entry:         req.Pins.GetToolEntry(),
			LockSHA256:    req.Pins.GetLockSha256(),
			ClosureSHA256: closure,
		},
		Candidate: commit,
		Request:   req.RequestId,
		Attempt:   grant.Attempt.RecordId,
		Reporter:  remoteHash("reporter"),
		Selection: remoteHash("selection"),
		Outputs:   outputs,
	}
	approved := *reviewed
	check := func(err error, want bool) {
		t.Helper()
		if (err == nil) != want {
			t.Fatalf("authorization want %v, got %v", want, err)
		}
	}
	// A reviewed fact that does not name this command is refused at accept. The
	// approved pair is then accepted, and current reports it exactly.
	wrong := approved
	wrong.Candidate = strings.Repeat("b", len(commit))
	reviewed = &wrong
	check(pub.accept(ctx, peer, active, intent.Plan.Fence), false)
	reviewed = &approved
	check(pub.accept(ctx, peer, active, intent.Plan.Fence), true)
	access, err := restarted.Current(ctx, grant, e.Route)
	remoteOK(t, err)
	if access.Reviewed == nil || *access.Reviewed != approved {
		t.Fatalf("access reviewed=%+v want %+v", access.Reviewed, approved)
	}
	// The recorded pair must match on every later use: a changed pair and a
	// withdrawn pair are both refused by current.
	changed := approved
	changed.Proof = 2
	reviewed = &changed
	_, err = restarted.Current(ctx, grant, e.Route)
	check(err, false)
	reviewed = nil
	_, err = restarted.Current(ctx, grant, e.Route)
	check(err, false)
}

// publicationReviewedRuntime is publicationRuntime with the released transfer
// restrictions written into the disclosure record, so the reviewed rule is read
// back through the same descriptor and digest path as production.
func publicationReviewedRuntime(t *testing.T, root string, transfer []byte) (string, fi.Runtime) {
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
	selector["Transfer"] = json.RawMessage(transfer)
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

// reviewedJobs is the authenticated durable job the controller stored for one
// request. Read returns it exactly as the production occurrence reader would.
type reviewedJobs struct {
	req *fv.FleetRequest
	job fi.ApprovedOccurrence
}

func (j reviewedJobs) Publish(context.Context, fi.DeploymentID, *fv.FleetRequest, fi.ApprovedOccurrence) error {
	return fi.ErrApprovalAbsent
}

func (j reviewedJobs) Read(context.Context, fi.DeploymentID, string) (*fv.FleetRequest, fi.ApprovedOccurrence, error) {
	return j.req, j.job, nil
}

// reviewedOutputPolicy is the manifest's output policy for a reportless
// reviewed selection: files return, dumps stay local, and each declared path is
// the dump the candidate produces.
func reviewedOutputPolicy(out fleet.Outputs) *wire.OutputPolicy {
	policy := &wire.OutputPolicy{
		MaxBytes: proto.Int64(out.MaxBytes),
		Files:    wire.Delivery_DELIVERY_RETURN,
		Dumps:    wire.Delivery_DELIVERY_LOCAL,
	}
	for _, name := range out.Paths {
		policy.Outputs = append(policy.Outputs, &wire.Output{
			Path: name, Dump: true, Delivery: wire.Delivery_DELIVERY_LOCAL,
		})
	}
	return policy
}
