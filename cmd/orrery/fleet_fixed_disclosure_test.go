package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/protobuf/proto"

	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
)

func TestFleetR9_FixedDisclosure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &remoteJournal{Home: inventorytest.New(t)}
	external := t.TempDir()
	remoteOK(t, os.Chmod(external, 0700))
	inst := &s.Installed
	profile := inst.Resolution.Manifest.Profiles["test"]
	profile.Toolchain.Entry = "devenv"
	profile.Toolchain.LockSHA256 = remoteHash("locked")
	profile.Outputs = fleet.Outputs{
		Paths:    []string{"result.json", "trace.dump"},
		MaxBytes: 128,
		Return:   fleet.DeliveryReturn,
		Dump:     fleet.DeliveryReturn,
	}
	inst.Resolution.Manifest.Profiles["test"] = profile
	inst.Resolution.LockSHA256["env.lock"] = profile.Toolchain.LockSHA256
	inst.Resolution.Code.Blob = "declaration"
	inst.Resolution.Code.Sha256 = remoteHash("declaration")
	inst.Resolution.Code.Tree = "tree"
	inst.Catalog.Entries = []string{"devenv"}
	exe, runtime := fixedRelease(t, external, profile)
	accepted, err := fi.ReleaseOutput(ctx, filepath.Dir(filepath.Dir(exe)), runtime.Commit)
	remoteOK(t, err)
	root := filepath.Join(s.Home.State, "fleet-worker")
	id := fi.DeploymentID{
		Commit:           runtime.Commit,
		DescriptorSHA256: accepted.DescriptorSHA256,
		Generation:       "first",
		PolicySHA256:     remoteHash("protected service policy"),
	}
	who := new(workerPublicationWho)
	const secret = "synthetic-fleet-secret"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  secret,
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: "127.0.0.2", Address: "127.0.0.2:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	remoteOK(t, err)
	who.addr = relay.Addr().String()
	local := hostrelay.InstallLocal{
		Worker:     hostrelay.InstallEndpoint{Name: "127.0.0.2", Address: "127.0.0.2:7443", Principal: "owner"},
		Controller: hostrelay.InstallEndpoint{Name: "desk", Address: who.addr, Principal: "journal"},
	}
	control := s.Origin.Binding.Snapshot()
	control.Controller = true
	journal := fi.ServiceIdentity{Principal: "journal", Revision: "first", Protocol: fi.FixedJournal}
	controllerRelease := accepted
	local.Observe = func(context.Context) (fleet.Authority, fi.ServiceIdentity, fi.RuntimeRelease, error) {
		return control, journal, controllerRelease, nil
	}
	policy := fi.PolicyDeployment{
		Projects: []fi.Project{
			{
				Repository:        "/paper",
				CommonDir:         "/paper/.git",
				Source:            inst.Resolution.Source,
				DeclarationSHA256: inst.Resolution.Declaration.Sha256,
				Origin:            s.Origin.Binding,
				Rules: []fi.Rule{
					{
						Profile: "test",
						Argv:    profile.Argv,
						Report:  "result.json",
						Limits: fi.Limits{
							Code:    []string{"env.lock"},
							Tools:   []string{"bin", "bin/devenv"},
							Outputs: profile.Outputs,
						},
					},
				},
			},
			{Repository: "/private/unrelated", Rules: []fi.Rule{{Limits: fi.Limits{Code: []string{"secret-path"}}}}},
		},
		Catalog: s.Installed.Catalog,
	}
	work, caps, err := policy.Pins()
	remoteOK(t, err)
	current := func(_ context.Context, b fi.FixedBinding) (fi.DeploymentCommitment, error) {
		return fi.DeploymentCommitment{
			Protocol:     fi.DeploymentProtocol,
			Deployment:   id,
			Destination:  b.Worker.Machine,
			WorkPolicy:   work,
			Capabilities: caps,
		}, nil
	}
	complete := func(_ context.Context, _ fi.FixedBinding, c hostrelay.InstallCommit, a hostrelay.InstallAck) error {
		if a.Challenge != c.Measurement.Challenge || a.Challenge.Deployment != id {
			return errWorkerRecord
		}
		return nil
	}
	remoteOK(
		t,
		relay.RegisterInstallation(
			ctx,
			hostrelay.InstallController{InstallLocal: local, Current: current, Complete: complete},
		),
	)
	stopped := make(chan error, 2)
	go func() { stopped <- relay.Serve(ctx) }()
	t.Cleanup(func() { cancel(); remoteOK(t, <-stopped) })
	secretFile := filepath.Join(s.Home.State, "secret")
	remoteOK(t, os.WriteFile(secretFile, []byte(secret), 0600))
	host := workerHost{
		who: who, clock: s, getenv: s.Getenv,
		command:    s.command,
		executable: func() (string, error) { return exe, nil },
		release:    func(context.Context) (fi.RuntimeRelease, error) { return accepted, nil },
	}
	var launches atomic.Int32
	host.evaluate = func(_ context.Context, dir string, _ fi.Runtime, _ fi.BuildInputs) error {
		launches.Add(1)
		data, err := os.ReadFile(filepath.Join(dir, "work/env.lock"))
		if err != nil || string(data) != "locked" {
			return fi.ErrApprovalStale
		}
		bin := filepath.Join(dir, "export/bin")
		if err := os.MkdirAll(bin, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(bin, "devenv"), []byte("tool"), 0700)
	}
	start := func() *fixedServices {
		cfg := nodeConfig{controller: "desk", relay: who.addr, secretFile: secretFile, worker: host}
		initializeWorker(ctx, &cfg, local.Worker.Name, s.Home.State, slog.Default())
		if cfg.fixed == nil {
			t.Fatal("missing installed worker")
		}
		return cfg.fixed
	}
	var fixed *fixedServices
	t.Run("empty-start", func(t *testing.T) {
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatal("worker state already present")
		}
		fixed = start()
		var rec workerRecord
		remoteOK(t, readWorkerRecord(root, "fixed.json", &rec))
		if !rec.MatchesCommitment(id) || rec.Local.Limits.Outputs.Return != fleet.DeliveryDeny {
			t.Fatal("installation granted work")
		}
	})
	if fixed == nil {
		return
	}
	peer := fixed.peer.Binding
	runtime.Pins.Policy, runtime.Pins.Capabilities = work, caps
	b := s.Binding
	b.Arrived = s.Now()
	b.Keys = []*fv.FleetWorkKey{{Repository: "/paper", Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, WorkId: "one"}}
	b.Selection = fleet.Selection{
		Repository:      "/paper",
		CommonDir:       "/paper/.git",
		CodeCommit:      inst.Resolution.Code.Commit,
		RequiredProfile: "test",
		RequiredSource:  inst.Resolution.Source,
	}
	b.Policy, b.Capabilities, b.Runner = work, caps, runtime.Pins.Runner
	req, _, err := inst.Resolution.BindApprovedProfile(b)
	remoteOK(t, err)
	scope, err := fi.NewBuildScope(req, b, runtime, peer)
	remoteOK(t, err)
	grant := publicationGrant(req, peer.Worker.Machine)
	route := profile.Routes[0]
	plan, err := ft.PreparationPlan(grant, scope.BindingSHA256)
	remoteOK(t, err)
	build := fi.BuildRequest{Scope: scope, Fence: plan.Fence, Route: route}
	s.intent = ft.Intent{Grant: grant, Plan: plan, Route: route}
	reach := fleet.Reach{Route: route, Origin: req.Origin, Destination: peer.Worker.Machine}
	origin := fleet.Observation{Host: control.Name, Machine: req.Origin, Freshness: s.Origin.Status.Peer.Freshness}
	var approval atomic.Value
	s.access = ft.Access{
		Candidate: fleet.Candidate{
			Profile:     profile,
			Origin:      req.Origin,
			Destination: peer.Worker.Machine,
			Route:       route,
			RequestID:   req.RequestId,
			Inventory: fleet.Inventory{
				Known:  inst.Catalog,
				Policy: work,
				Hosts:  []fleet.Authority{control, peer.Worker},
				Routes: []fleet.Reach{reach},
				Facts:  fleet.Facts{Origin: origin},
			},
		},
		Endpoint: ft.Endpoint{
			Worker: peer.Worker,
			Local:  true,
			Helper: runtime.Pins.Helper,
			Reach:  reach,
			Observation: fleet.Observation{
				Host:      peer.Worker.Name,
				Machine:   peer.Worker.Machine,
				Freshness: s.Worker.Status.Peer.Freshness,
			},
		},
		Policy: ft.Policy{
			Tool: ft.ToolConfig{Runner: b.Runner},
			ApprovalDigest: func(context.Context, *wire.Fence, fleet.Route) (string, error) {
				digest, ok := approval.Load().(string)
				if !ok {
					return "", fi.ErrApprovalAbsent
				}
				return digest, nil
			},
		},
	}
	journalService := ft.NewController(
		ft.ControllerConfig{
			Hooks:     ft.Hooks{Clock: s},
			Journal:   s.Store,
			Checker:   fleet.Constraints{},
			Authority: s,
			State:     s,
			Binder:    s,
			Links:     s,
			Returns:   s,
		},
	)
	var journalMu sync.Mutex
	reg := &remoteRegistration{Context: ctx, ready: make(chan struct{})}
	var reads atomic.Int32
	go func() {
		stopped <- relay.ServeExchanges(fixed.peer)(reg, peer.Owner, func(call context.Context, stream ft.EvidenceStream) error {
			journalMu.Lock()
			defer journalMu.Unlock()
			reads.Add(1)
			return journalService.ServeOwnerRead(call, stream)
		})
	}()
	t.Cleanup(func() { cancel(); remoteOK(t, <-stopped) })
	<-reg.ready
	worker, err := fixed.fixedInstallation()
	remoteOK(t, err)
	link, ok := worker.Controller.(*fixedLink)
	if !ok {
		t.Fatal("missing managed controller link")
	}
	registrations := observeWorkerRegistrations(relay.Worker(fixed.peer))
	expected := peer.Controller
	connect := func(t *testing.T, want uint64) context.CancelFunc {
		t.Helper()
		disconnect := link.connect(ctx, &expected)
		if disconnect == nil {
			t.Fatal("no restricted session")
		}
		registrations.await(ctx, t, want)
		return disconnect
	}
	disconnect := connect(t, 1)
	recovery := fixedRecovery{worker: *worker, ready: fixed.ready}
	if !recovery.recover(ctx, slog.Default()) {
		t.Fatal("no recovered owner")
	}
	reader := host.releaseReader(external)
	client := relay.BuildClient(fixed.peer, reader)
	t.Run("cold", func(t *testing.T) {
		ready, err := client.Read(ctx, scope)
		remoteOK(t, err)
		if !ready.Cold || reads.Load() != 0 {
			t.Fatal("cold query used journal or found work")
		}
		if _, err = client.Produce(ctx, build); err == nil || launches.Load() != 0 {
			t.Fatal("pre-grant work")
		}
		var transfers atomic.Int32
		err = relay.Worker(fixed.peer).
			Export(ctx, plan.Fence, func(io.ReadWriter) error { transfers.Add(1); return fi.ErrApprovalAbsent })
		if err == nil || transfers.Load() != 0 {
			t.Fatal("pre-grant transfer")
		}
		t.Logf("pre-grant evaluations=%d transfers=%d", launches.Load(), transfers.Load())
	})
	remoteOK(t, s.Store.SaveFleetRequest(ctx, req))
	records := []*fv.FleetRecord{grant.Board, grant.Ruling, grant.Lease, grant.Attempt}
	for _, r := range records {
		r.RequestId = req.RequestId
		r.Recorded = req.Arrived
	}
	remoteOK(t, s.Store.AppendFleetRecords(ctx, fleet.Append{RequestID: req.RequestId, Records: records}))
	tools, err := reader.ReleasedTools(ctx, id.Commit, req.Pins)
	remoteOK(t, err)
	requestHash, err := fi.RequestSHA256(req)
	remoteOK(t, err)
	lock := fi.ObjectPin{
		Use:    ft.Code,
		Path:   "env.lock",
		Commit: b.Selection.CodeCommit,
		Kind:   "blob",
		Mode:   0100644,
		OID:    strings.Repeat("a", 40),
		SHA256: profile.Toolchain.LockSHA256,
	}
	jobs := fixedJobs{
		req: req,
		job: fi.ApprovedOccurrence{
			RequestSHA256: requestHash,
			PolicySHA256:  id.PolicySHA256,
			Builder:       peer.Worker.Name,
			Occurrence: fi.Occurrence{
				Checkout: fleet.Checkout{Material: remoteHash("checkout")},
				Limits:   policy.Projects[0].Rules[0].Limits,
			},
		},
	}
	project := func(p ft.Plan, objects []fi.ObjectPin) fi.OccurrenceEvidence {
		ports := fi.ApprovalPorts{
			Startup: fi.StartupSources{
				Release:    host.release,
				Deployment: func(context.Context) (fi.DeploymentID, error) { return id, nil },
			},
			Binding:       peer,
			Scoped:        true,
			BindingSHA256: scope.BindingSHA256,
			Jobs:          jobs,
			Scope: func(context.Context, *fv.FleetRequest, fi.Occurrence) (fi.Scope, error) {
				return fi.Scope{Outputs: profile.Outputs, Objects: objects}, nil
			},
			Transfer: &fi.TransferSource{
				Profile: profile,
				Report:  "result.json",
				Installation: func(context.Context, fi.DeploymentID, *fv.FleetPins) (fi.TransferInstallation, error) {
					return fi.TransferInstallation{Tools: tools, Catalog: inst.Catalog}, nil
				},
			},
		}
		ev, err := ports.Observe(ctx, req.RequestId)
		remoteOK(t, err)
		ev.Route = route
		remoteOK(t, fi.ProjectOccurrence(&ev, grant, p.Fence))
		return ev
	}
	deliver := func(e fi.OccurrenceEvidence, p ft.Plan) error {
		digest, err := e.Digest(p.Fence)
		remoteOK(t, err)
		approval.Store(digest)
		conn := relay.Worker(fixed.peer).Approvals(ctx)
		if _, _, err = conn.Current(ctx); err != nil {
			return err
		}
		return conn.Deliver(ctx, e, p.Fence)
	}
	prep := project(plan, []fi.ObjectPin{lock})
	var receipt fi.BuildReceipt
	t.Run("granted", func(t *testing.T) {
		remoteOK(t, deliver(prep, plan))
		receipt, err = client.Produce(ctx, build)
		remoteOK(t, err)
		if launches.Load() != 1 {
			t.Fatal("expected one launch")
		}
		t.Logf("local reconstruction verified build=%s launches=%d", receipt.Evidence.ClosureSHA256, launches.Load())
	})
	if t.Failed() {
		return
	}
	t.Run("reconnect", func(t *testing.T) {
		before := registrations.published.Load()
		disconnect()
		disconnect = connect(t, before+1)
		ready, err := client.Read(ctx, scope)
		remoteOK(t, err)
		reused, err := client.Produce(ctx, build)
		remoteOK(t, err)
		if ready.Cold || ready.Receipt == nil || reused.Evidence.ClosureSHA256 != receipt.Evidence.ClosureSHA256 ||
			launches.Load() != 1 {
			t.Fatal("duplicate launch or missing receipt")
		}
		total, reconnect := registrations.published.Load(), registrations.published.Load()-before
		if total != 2 || reconnect != 1 {
			t.Fatalf("worker registrations=%d reconnect registrations=%d", total, reconnect)
		}
		t.Logf("worker registrations=%d reconnect registrations=%d", total, reconnect)
		t.Logf("recovered publication launches=%d duplicate launches=0", launches.Load())
	})
	defer disconnect()
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              req.Origin,
		Argv:                req.Argv,
		Tree:                profile.Tree,
		InstalledTreeSha256: remoteHash("tree"),
		Code: []*wire.File{
			{
				Path:    lock.Path,
				GitOid:  lock.OID,
				Mode:    lock.Mode,
				Content: &wire.Blob{Sha256: lock.SHA256, SizeBytes: 6},
			},
		},
		Gate: &wire.Gate{
			Report: "result.json",
		},
		Tool: &wire.Tool{Cache: wire.Cache_CACHE_ATTEMPT, ClosureSha256: receipt.Evidence.ClosureSHA256},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(128),
			Files:    wire.Delivery_DELIVERY_RETURN,
			Dumps:    wire.Delivery_DELIVERY_RETURN,
			Outputs: []*wire.Output{
				{
					Path:     "result.json",
					Delivery: wire.Delivery_DELIVERY_RETURN,
				},
				{Path: "trace.dump", Dump: true, Delivery: wire.Delivery_DELIVERY_RETURN},
			},
		},
	}
	promote := func(m *wire.Manifest) ft.Plan {
		p := ft.Plan{Manifest: m, Fence: proto.CloneOf(plan.Fence)}
		p.Fence.ManifestSha256, err = ft.ManifestSHA256(m)
		remoteOK(t, err)
		journalMu.Lock()
		s.intent.Plan = p
		journalMu.Unlock()
		return p
	}
	objects := append([]fi.ObjectPin{lock}, receipt.Evidence.Members...)
	owner := fixed.ready.Load()
	execution := promote(manifest)
	ev := project(execution, objects)
	authorize := func() (ft.Policy, error) {
		return owner.Authority.Authorize(
			ctx,
			&wire.Frame{
				Version:   ft.ProtocolVersion,
				Fence:     execution.Fence,
				Operation: &wire.Frame_Prepare{Prepare: manifest},
			},
		)
	}
	t.Run("substitution", func(t *testing.T) {
		for _, name := range []string{"generation", "catalog", "object", "tool", "device", "report", "origin", "profile"} {
			t.Run(name, func(t *testing.T) {
				bad := project(execution, objects)
				var occ fi.TransferOccurrence
				remoteOK(t, json.Unmarshal(bad.Projection, &occ))
				journalMu.Lock()
				original := s.access.Candidate
				switch name {
				case "generation":
					bad.Deployment.Generation = "changed"
					occ.Command.Installation.Deployment = bad.Deployment
				case "catalog":
					s.access.Candidate.Inventory.Known.Tools = []string{"other", "nix"}
				case "object":
					occ.Command.Scope.Objects[0].SHA256 = remoteHash("other")
				case "tool":
					bad.Tools[0] = remoteHash("other")
				case "device":
					occ.Command.Scope.Devices = []string{"extra"}
				case "report":
					occ.Facts.Report = "trace.dump"
				case "origin":
					occ.Command.Origin.Incarnation = "changed"
				case "profile":
					s.access.Candidate.Profile.Exclusive.Host = true
				}
				journalMu.Unlock()
				bad.Scope = occ.Command.Scope
				bad.Projection, err = occ.Canonical()
				remoteOK(t, err)
				if deliver(bad, execution) == nil {
					t.Error("accepted substitution")
				}
				journalMu.Lock()
				s.access.Candidate = original
				journalMu.Unlock()
			})
		}
	})
	t.Run("report-dump", func(t *testing.T) {
		if _, err := authorize(); err == nil {
			t.Fatal("preparation authorized execution")
		}
		remoteOK(t, deliver(ev, execution))
		approved, err := authorize()
		remoteOK(t, err)
		if approved.Outputs.MaxBytes != 128 || len(approved.Redactions) == 0 {
			t.Fatal("missing bounded local policy")
		}
		fixedReturn(t, execution, approved, secret)
		approval.Store(remoteHash("changed journal"))
		if _, err = authorize(); err == nil {
			t.Fatal("accepted receipt after journal substitution")
		}
		remoteOK(t, deliver(ev, execution))
		journalMu.Lock()
		s.intent.CancelRequested = true
		journalMu.Unlock()
		if _, err = authorize(); err == nil {
			t.Fatal("accepted revoked grant")
		}
		journalMu.Lock()
		s.intent.CancelRequested = false
		journalMu.Unlock()
	})
	t.Run("excessive", func(t *testing.T) {
		for _, name := range []string{"path", "byte-limit", "dump-role", "local-only", "site", "source-pin", "tool-closure", "comparison"} {
			t.Run(name, func(t *testing.T) {
				m := proto.CloneOf(manifest)
				switch name {
				case "path":
					m.Outputs.Outputs[0].Path = "other"
				case "byte-limit":
					m.Outputs.MaxBytes = proto.Int64(129)
				case "dump-role":
					m.Outputs.Outputs[1].Dump = false
				case "local-only":
					m.OriginOnly = true
				case "tool-closure":
					m.Tool.ClosureSha256 = remoteHash("different closure")
				case "comparison":
					m.Comparison = &wire.Comparison{Base: &fv.FleetRevision{Commit: strings.Repeat("b", 40)}}
				case "source-pin":
					m.Code[0].Content.Sha256 = remoteHash("changed")
				case "site":
					m.SiteInputIds = []string{"private"}
				}
				p := promote(m)
				if deliver(project(p, objects), p) == nil {
					t.Fatal("accepted wider execution")
				}
			})
		}
	})
	promote(manifest)
	remoteOK(t, deliver(ev, execution))
	_, err = authorize()
	remoteOK(t, err)
	if launches.Load() != 1 {
		t.Fatal("replayed work")
	}
}

// workerRegistrations observes each authenticated worker session as the relay
// publishes it. The relay stores the session before it calls the receipt hook,
// so an observed publication is usable, and each wait consumes exactly the
// publication it names, so an earlier one cannot satisfy a later wait.
type workerRegistrations struct {
	published atomic.Uint64
	events    chan uint64
}

// observeWorkerRegistrations must be called before the connection it observes
// is opened. A cancelled session releases the hook.
func observeWorkerRegistrations(client hostrelay.WorkerClient) *workerRegistrations {
	obs := &workerRegistrations{events: make(chan uint64, 8)}
	client.OnReceiptConnect(func(ctx context.Context) error {
		n := obs.published.Add(1)
		select {
		case obs.events <- n:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	return obs
}

// await waits for publication number want and fails on any other.
func (o *workerRegistrations) await(ctx context.Context, t *testing.T, want uint64) {
	t.Helper()
	select {
	case got := <-o.events:
		if got != want {
			t.Fatalf("worker publication %d, want %d", got, want)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func fixedReturn(t *testing.T, plan ft.Plan, policy ft.Policy, secret string) {
	t.Helper()
	ctx := t.Context()
	ws := ft.Workspace{Root: t.TempDir(), Plan: plan, Policy: policy}
	reports := filepath.Join(ws.Root, "reports")
	remoteOK(t, os.Mkdir(reports, 0700))
	spoolRoot := t.TempDir()
	remoteOK(t, os.Chmod(spoolRoot, 0700))
	spool, err := ft.NewEgress().Open(ctx, ws, spoolRoot)
	remoteOK(t, err)
	defer func() { remoteOK(t, spool.Close()) }()
	const report = `{"passed":true}`
	remoteOK(t, os.WriteFile(filepath.Join(reports, "result.json"), []byte(report), 0600))
	remoteOK(t, os.WriteFile(filepath.Join(reports, "trace.dump"), []byte("stack "+secret), 0600))
	f := plan.Fence
	result := &fv.FleetResult{
		LeaseId:    f.LeaseId,
		AttemptId:  f.AttemptId,
		Machine:    f.Machine,
		Outcome:    fv.FleetOutcome_FLEET_OUTCOME_SUCCEEDED,
		ExitStatus: proto.Int32(0),
	}
	obs := ft.Observation{
		Scope:    ft.Scope{Fence: f},
		State:    ft.ScopeExited,
		Empty:    true,
		Result:   result,
		Readings: &fv.FleetReadings{AttemptId: f.AttemptId, Machine: f.Machine},
	}
	receipt, err := spool.Finish(
		ctx,
		ft.Installed{Workspace: ws, Reports: reports, TreeSHA256: plan.Manifest.InstalledTreeSha256},
		obs,
	)
	remoteOK(t, err)
	digest, err := ft.ReceiptSHA256(f, receipt)
	remoteOK(t, err)
	returned := map[string]string{}
	var total int64
	for _, item := range receipt.Artifacts {
		ref := item.Evidence
		total += ref.SizeBytes
		remoteOK(
			t,
			spool.Collect(ctx, &wire.Collect{ReceiptSha256: digest, Sha256: ref.Sha256}, func(chunk *wire.Chunk) error {
				returned[item.Output.Path] += string(chunk.Data)
				return nil
			}),
		)
	}
	if total > policy.Outputs.MaxBytes || returned["result.json"] != report ||
		returned["trace.dump"] != "stack [redacted]" ||
		len(returned) != 2 {
		t.Fatal("wrong returned artifacts")
	}
	t.Logf(
		"checked returned report=%s redacted dump=%q total bytes=%d limit=%d",
		returned["result.json"],
		returned["trace.dump"],
		total,
		policy.Outputs.MaxBytes,
	)
}

func fixedRelease(t *testing.T, root string, profile fleet.Profile) (string, fi.Runtime) {
	t.Helper()
	exe, installed := publicationRuntime(t, root)
	var release fi.RuntimeRelease
	remoteOK(t, readWorkerRecord(root, "release.json", &release))
	share := filepath.Join(release.Output, "share/orrery")
	remoteOK(t, os.Chmod(share, 0700))
	file := filepath.Join(share, "fleet-disclosure")
	old, err := os.ReadFile(file)
	remoteOK(t, err)
	var data map[string]json.RawMessage
	remoteOK(t, json.Unmarshal(old, &data))
	rules := fi.TransferRestrictions{
		Version: fi.TransferVersion,
		Rules: []fi.TransferRule{
			{
				Profile:   "test",
				Argv:      profile.Argv,
				Outputs:   profile.Outputs,
				Redaction: fi.RedactionLocal,
				Report:    "result.json",
				Uses:      []ft.MaterialUse{ft.Code, fi.ToolMaterial},
			},
		},
	}
	data["Transfer"], err = rules.Canonical()
	remoteOK(t, err)
	next, err := json.Marshal(data)
	remoteOK(t, err)
	descriptor := filepath.Join(share, "fleet-runtime")
	raw, err := os.ReadFile(descriptor)
	remoteOK(t, err)
	text := strings.Replace(string(raw), remoteHash(string(old)), remoteHash(string(next)), 1)
	for name, content := range map[string][]byte{file: next, descriptor: []byte(text)} {
		remoteOK(t, os.Remove(name))
		remoteOK(t, os.WriteFile(name, content, 0555))
	}
	remoteOK(t, os.Chmod(share, 0555))
	release.DescriptorSHA256 = remoteHash(text)
	remoteWrite(t, filepath.Join(root, "release.json"), release)
	return exe, installed
}

type fixedJobs struct {
	fi.DurableOccurrences
	req *fv.FleetRequest
	job fi.ApprovedOccurrence
}

func (jobs fixedJobs) Read(context.Context, fi.DeploymentID, string) (*fv.FleetRequest, fi.ApprovedOccurrence, error) {
	return jobs.req, jobs.job, nil
}
