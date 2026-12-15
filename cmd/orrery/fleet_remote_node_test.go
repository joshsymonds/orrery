package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleetinventory/inventorytest"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func remoteOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func remoteHash(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
func remoteWrite(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	remoteOK(t, err)
	remoteOK(t, os.WriteFile(path, data, 0600))
}

func remoteRuntime(t *testing.T, root string) (string, fleetinstall.Runtime) {
	t.Helper()
	output := t.TempDir()
	commit := strings.Repeat("a", 40)
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	descriptor := fmt.Sprintf(
		"orrery-fleet-runtime-v1 %s %d %s %s %s\n",
		system,
		ft.ProtocolVersion,
		commit,
		remoteHash("worker"),
		remoteHash("runner"),
	)
	for path, data := range map[string]string{"share/orrery/commit": commit + "\n", "share/orrery/fleet-runtime": descriptor, "bin/orrery-fleet-worker": "worker", "libexec/orrery/bwrap": "runner"} {
		path = filepath.Join(output, path)
		remoteOK(t, os.MkdirAll(filepath.Dir(path), 0700))
		remoteOK(t, os.WriteFile(path, []byte(data), 0555))
	}
	for _, dir := range []string{".", "bin", "share", "share/orrery", "libexec", "libexec/orrery"} {
		path := filepath.Join(output, dir)
		remoteOK(t, os.Chmod(path, 0555))
		t.Cleanup(func() {
			if err := os.Chmod(path, 0700); err != nil {
				t.Error(err)
			}
		})
	}
	remoteWrite(
		t,
		filepath.Join(root, "release.json"),
		fleetinstall.RuntimeRelease{Output: output, Commit: commit, DescriptorSHA256: remoteHash(descriptor)},
	)
	exe := filepath.Join(output, "bin/orrery")
	host := workerHost{executable: func() (string, error) { return exe, nil }}
	installed, err := host.runtime(t.Context(), root, commit)
	remoteOK(t, err)
	return exe, installed
}

type remoteJournal struct {
	*inventorytest.Home
	ft.State[ft.Intent]
	ft.ResultStore
	ft.Linker
	fleet.Binder
	access ft.Access
	intent ft.Intent
	wait   chan chan time.Time
}

func (s *remoteJournal) After(time.Duration) <-chan time.Time {
	tick := make(chan time.Time)
	s.wait <- tick
	return tick
}
func (s *remoteJournal) AfterFunc(time.Duration, func()) func() bool { panic("unexpected timer") }
func (s *remoteJournal) Current(context.Context, ft.Grant, fleet.Route) (ft.Access, error) {
	return s.access, nil
}
func (s *remoteJournal) Load(_ context.Context, key ft.Key) (ft.Intent, uint64, error) {
	if key.RequestID != "one" || key.AttemptID != "attempt" {
		return ft.Intent{}, 0, ft.ErrLinkLost
	}
	return s.intent, 1, nil
}

func (s *remoteJournal) install(
	t *testing.T,
	root string,
	installed fleetinstall.Runtime,
) (workerRecord, *ft.JournalController) {
	t.Helper()
	h := s.Home
	inst := &h.Installed
	profile := inst.Resolution.Manifest.Profiles["test"]
	profile.Toolchain.Entry = "devenv"
	inst.Resolution.Manifest.Profiles["test"] = profile
	inst.Catalog.Entries = []string{"devenv"}
	rev := inst.Resolution.Code
	rev.Tree, rev.Blob, rev.Sha256 = "tree", "declaration", profile.Toolchain.LockSHA256
	limit := fleetinstall.Limits{Tools: []string{"bin", "bin/tool"}, Outputs: inst.Outputs}
	policyDeployment := fleetinstall.PolicyDeployment{Catalog: inst.Catalog, Projects: []fleetinstall.Project{
		{
			Origin:            h.Origin.Binding,
			Repository:        "/paper",
			CommonDir:         "/paper/.git",
			Source:            inst.Resolution.Source,
			DeclarationSHA256: rev.Sha256,
			Rules:             []fleetinstall.Rule{{Argv: profile.Argv, Profile: "test", Limits: limit}},
		},
	}}
	pins := installed.Pins
	var err error
	pins.Policy, pins.Capabilities, err = policyDeployment.Pins()
	remoteOK(t, err)
	inst.Pins = pins
	binding := h.Binding
	binding.Arrived = h.Now()
	binding.Keys = []*fv.FleetWorkKey{
		{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND, Repository: "/paper", WorkId: "occurrence"},
	}
	binding.Selection = fleet.Selection{
		Repository:      "/paper",
		CommonDir:       "/paper/.git",
		RequiredSource:  inst.Resolution.Source,
		CodeCommit:      rev.Commit,
		RequiredProfile: "test",
	}
	binding.Checkout = fleet.Checkout{Host: "desk", BootID: h.Origin.Binding.BootID, Mapping: h.Origin.Binding.Mapping}
	binding.Policy, binding.Capabilities, binding.Runner = pins.Policy, pins.Capabilities, pins.Runner
	req, _, err := inst.Resolution.BindApprovedProfile(binding)
	remoteOK(t, err)
	owner := fleetinstall.ServiceIdentity{Principal: "owner", Protocol: fleetinstall.FixedOwner, Revision: "one"}
	controller := h.Origin.Binding.Snapshot()
	controller.Controller = true
	name, err := os.Hostname()
	remoteOK(t, err)
	expected := fleetinstall.ServicePeer{
		ServiceIdentity: owner,
		Name:            name,
		Address:         "lab.invalid:7443",
		Incarnation:     "installed",
		Node:            true,
		Local:           true,
		Worker:          true,
	}
	deployment := fleetinstall.Deployment{Expected: expected, Eligible: true, MaxAge: time.Minute, Pins: pins}
	reader := fleetinstall.ServiceReader{
		Root:         root,
		Controller:   "desk",
		Now:          h.Now,
		Deployment:   func(string) (fleetinstall.Deployment, error) { return deployment, nil },
		Authenticate: func() (fleetinstall.ServicePeer, bool) { return expected, true },
		ServiceRead:  s.command,
		Observe:      s.command,
	}
	ep, _, err := reader.Endpoint(t.Context(), name)
	remoteOK(t, err)
	h.Worker.Binding = ep.Host
	record := workerRecord{
		Deployment: deployment,
		Policy:     policyDeployment,
		Binding: fleetinstall.FixedBinding{
			Worker:     ep.Host,
			Controller: controller,
			Owner:      owner,
			Journal: fleetinstall.ServiceIdentity{
				Principal: "journal",
				Protocol:  fleetinstall.FixedJournal,
				Revision:  "one",
			},
		},
	}
	remoteWrite(t, filepath.Join(root, "fixed.json"), record)
	if err := h.Store.SaveFleetRequest(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	m := h.Worker.Binding.Machine
	g := ft.Grant{
		Request: req,
		Board: &fv.FleetRecord{
			RecordId: "board",
			Body:     &fv.FleetRecord_Board{Board: &fv.FleetBoard{Generation: 1, RequestIds: []string{"one"}}},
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
	records := []*fv.FleetRecord{g.Board, g.Ruling, g.Lease, g.Attempt}
	for _, record := range records {
		record.RequestId = "one"
		record.Recorded = req.Arrived
	}
	if err := h.Store.AppendFleetRecords(t.Context(), fleet.Append{RequestID: "one", Records: records}); err != nil {
		t.Fatal(err)
	}
	reach := inst.Paths[0].Reach

	policy := inst.Endpoints[1].Policy
	policy.Tool.Entry = "devenv"
	policy.Tool.Runner = pins.Runner
	policy.Tool.TrustDomain = "fixed"
	policy.Tool.CacheRoot = filepath.Join(root, "cache")
	source := t.TempDir()
	remoteOK(t, os.Mkdir(filepath.Join(source, "bin"), 0700))
	remoteOK(t, os.WriteFile(filepath.Join(source, "bin/tool"), []byte(remoteTool), 0700))
	policy.Tool.ClosureSHA256, err = ft.MeasureClosure(t.Context(), source, policy.Tool)
	remoteOK(t, err)
	observation := func(c *inventorytest.Channel) fleet.Observation {
		a := c.Binding
		return fleet.Observation{
			Host:       a.Name,
			Machine:    a.Machine,
			BootID:     a.BootID,
			Mapping:    a.Mapping,
			Freshness:  c.Status.Peer.Freshness,
			Platform:   "linux-amd64",
			Toolchains: []fleet.Toolchain{profile.Toolchain},
			Tools:      []string{"nix"},
		}
	}
	worker := observation(h.Worker)
	inv := fleet.Inventory{
		Hosts:     []fleet.Authority{h.Worker.Binding, h.Origin.Binding},
		Routes:    []fleet.Reach{reach},
		Policy:    inst.Pins.Policy,
		Known:     inst.Catalog,
		OutputCap: inst.Outputs,
		Classes:   []fleet.Class{{Name: "fixed", Hosts: []string{name}, Reach: []string{"desk"}}},
		Facts:     fleet.Facts{Origin: observation(h.Origin), Machines: []fleet.Observation{worker}, AsOf: h.Now()},
	}
	s.access = ft.Access{
		Policy: policy,
		Candidate: fleet.Candidate{
			RequestID: "one", Inventory: inv,
			Origin:      req.Origin,
			Destination: m,
			Route:       reach.Route,
			Profile:     profile,
		},
		Endpoint: ft.Endpoint{
			Local:       true,
			Worker:      h.Worker.Binding,
			Reach:       reach,
			Observation: worker,
			Helper:      inst.Pins.Helper,
		},
	}
	work := fleetinstall.SiteWork{
		Origin:     h.Origin.Binding,
		Resolution: inst.Resolution,
		Endpoint:   s.access.Endpoint,
		Candidate:  s.access.Candidate,
		Job: fleetinstall.Job{
			Binding: binding,
			Scope: fleetinstall.Scope{
				Outputs: inst.Outputs,
				Objects: []fleetinstall.ObjectPin{
					fleetinstall.PinMaterial(
						ft.Material{
							Use: fleetinstall.ToolMaterial,
							Object: fleet.SnapshotObject{
								Commit: rev.Commit,
								Path:   "bin",
								Kind:   "tool",
								Mode:   uint32(os.ModeDir | 0700),
							},
						},
					), fleetinstall.PinMaterial(ft.Material{Use: fleetinstall.ToolMaterial, Object: fleet.SnapshotObject{Commit: rev.Commit, Path: "bin/tool", Kind: "tool", Mode: 0700, Data: []byte(remoteTool)}}),
				},
			},
		},
		Local: fleetinstall.LocalPolicy{Tool: policy.Tool, Limits: limit},
	}
	remoteWrite(t, filepath.Join(root, "site-"+remoteHash("one")+".json"), work)
	manifest := &wire.Manifest{
		Pins:                req.Pins,
		Origin:              req.Origin,
		Tree:                profile.Tree,
		Argv:                req.Argv,
		InstalledTreeSha256: req.Pins.LockSha256,
		Tool:                &wire.Tool{Cache: wire.Cache_CACHE_ATTEMPT, ClosureSha256: policy.Tool.ClosureSHA256},
		Outputs: &wire.OutputPolicy{
			MaxBytes: proto.Int64(0),
			Files:    wire.Delivery_DELIVERY_DENY,
			Dumps:    wire.Delivery_DELIVERY_DENY,
		},
	}
	digest, err := ft.ManifestSHA256(manifest)
	if err != nil {
		t.Fatal(err)
	}
	fence := &wire.Fence{
		Machine:         m,
		RequestId:       "one",
		AttemptId:       "attempt",
		BoardId:         "board",
		BoardGeneration: proto.Uint64(1),
		RulingId:        "ruling",
		LeaseId:         "lease",
		GrantId:         "grant",
		HolderId:        "holder",
		ManifestSha256:  digest,
	}
	s.intent = ft.Intent{Grant: g, Plan: ft.Plan{Manifest: manifest, Fence: fence}, Route: reach.Route}
	return record, ft.NewController(
		ft.ControllerConfig{
			Hooks:     ft.Hooks{Clock: s},
			Journal:   h.Store,
			Checker:   fleet.Constraints{},
			Authority: s,
			State:     s,
			Binder:    s,
			Links:     s,
			Returns:   s,
		},
	)
}

type remoteRegistration struct {
	context.Context
	ready chan struct{}
	once  sync.Once
}

func (r *remoteRegistration) Done() <-chan struct{} {
	r.once.Do(func() { close(r.ready) })
	return r.Context.Done()
}

func (s *remoteJournal) command(ctx context.Context, c hostexec.CommandCall) ([]byte, error) {
	if c.Argv[len(c.Argv)-1] == "installation" {
		return fmt.Appendf(
			nil,
			`{"machine":"lab","boot":"boot-lab","sample":"service","observed":%d}`,
			s.Now().UnixNano(),
		), nil
	}
	return s.Worker.Command(ctx, c)
}

type remoteWho struct {
	addr    string
	changed atomic.Bool
}

func (w *remoteWho) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	n := &tailcfg.Node{Name: "lab.invalid", StableID: "owner"}
	if w.addr == "" || addr == w.addr {
		n = &tailcfg.Node{Name: "127.0.0.1", StableID: "journal"}
	} else if w.changed.Load() {
		n.StableID = "replacement"
	}
	return &apitype.WhoIsResponse{Node: n, UserProfile: &tailcfg.UserProfile{LoginName: "login"}}, nil
}

const remoteTool = "synthetic tool bytes"

func remoteTransfer(stream io.ReadWriter, want string) error {
	var reply struct {
		Need           bool
		Digest, Source string
	}
	decoder := json.NewDecoder(stream)
	if err := decoder.Decode(&reply); err != nil || !reply.Need {
		return errors.Join(errors.New("missing cold request"), err)
	}
	archive := tar.NewWriter(stream)
	if err := archive.WriteHeader(&tar.Header{Name: "bin", Mode: 0700, Typeflag: tar.TypeDir}); err != nil {
		return err
	}
	if err := archive.WriteHeader(
		&tar.Header{Name: "bin/tool", Mode: 0700, Size: int64(len(remoteTool)), Typeflag: tar.TypeReg},
	); err != nil {
		return err
	}
	if _, err := io.WriteString(archive, remoteTool); err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	if err := decoder.Decode(&reply); err != nil || reply.Need || reply.Source == "" || reply.Digest != want {
		return errors.Join(errors.New("missing receipt"), err)
	}
	return nil
}

func TestFleetR9_RemoteNode(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &remoteJournal{Home: inventorytest.New(t), wait: make(chan chan time.Time, 1)}
	root := filepath.Join(s.Home.State, "fleet-worker")
	remoteOK(t, os.Mkdir(root, 0700))
	exe, installed := remoteRuntime(t, root)
	record, journal := s.install(t, root, installed)
	binding := record.Binding
	who := new(remoteWho)
	const secret = "synthetic-fleet-secret"
	secretFile := filepath.Join(s.Home.State, "secret")
	remoteOK(t, os.WriteFile(secretFile, []byte(secret), 0600))
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  secret,
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: binding.Worker.Name, Address: "lab.invalid:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	remoteOK(t, err)
	who.addr = relay.Addr().String()
	pin := hostrelay.FixedPeer{
		Binding: binding,
		Current: func(context.Context) (fleetinstall.FixedBinding, error) { return binding, nil },
	}
	registration := &remoteRegistration{Context: ctx, ready: make(chan struct{})}
	stopped := make(chan error, 2)
	var reads atomic.Int32
	go func() { stopped <- relay.Serve(ctx) }()
	go func() {
		stopped <- relay.ServeExchanges(pin)(registration, binding.Owner, func(c context.Context, stream ft.EvidenceStream) error {
			if e := journal.ServeOwnerRead(c, stream); e != nil {
				return e
			}
			reads.Add(1)
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if e := <-stopped; e != nil {
				t.Error(e)
			}
		}
	})
	<-registration.ready
	client := relay.Worker(pin)
	host := workerHost{who: who, clock: s, command: s.command, executable: func() (string, error) { return exe, nil }}
	var ready *atomic.Pointer[fleetinstall.Destination]
	args := []string{"--controller", "desk", "--relay", who.addr, "--secret-file", secretFile}
	start := func(c context.Context, argv []string) fleetagent.Config {
		cfg, e := parseNode(argv)
		remoteOK(t, e)
		ready = new(atomic.Pointer[fleetinstall.Destination])
		cfg.worker = host
		cfg.worker.ready = ready
		cfg.worker.getenv = s.Getenv
		cfg.seams.now = s.Now
		cfg.seams.build = installed.Commit
		reports, startErr := nodeReports(c, cfg, nil, nil, s.Home.State, slog.Default())
		remoteOK(t, startErr)
		return reports
	}
	var publications, refusals, recovered, handoffs, receipts int
	path := filepath.Join(root, "fixed.json")
	t.Run("missing-local-authority", func(t *testing.T) {
		remoteOK(t, os.Remove(path))
		if start(ctx, args).Executor != nil {
			t.Fatal("enrolled without local authority")
		}
		refusals++
		remoteWrite(t, path, record)
	})
	t.Run("incompatible-peer", func(t *testing.T) {
		bad := record
		bad.Binding.Journal.Protocol = "other"
		remoteWrite(t, path, bad)
		if start(ctx, args).Executor != nil {
			t.Fatal("incompatible peer accepted")
		}
		refusals++
		remoteWrite(t, path, record)
	})
	t.Run("controller-exclusion", func(t *testing.T) {
		cfg := start(ctx, []string{"--controller", "desk", "--session-socket", "/sessions.sock"})
		if cfg.Executor != nil {
			t.Fatal("controller executor")
		}
		refusals++
	})
	t.Run("forwarded-refusal", func(t *testing.T) {
		req, e := http.NewRequestWithContext(ctx, "ORRERY", "http://"+who.addr+"/private/fleet/owner?services", nil)
		remoteOK(t, e)
		req.Header.Set("Upgrade", "orrery-owner")
		req.Header.Set(protocol.HeaderSession, "forwarded")
		req.Header.Set(protocol.HeaderSecret, secret)
		resp, e := http.DefaultClient.Do(req)
		remoteOK(t, e)
		remoteOK(t, resp.Body.Close())
		if resp.StatusCode != http.StatusForbidden {
			t.Fatal(resp.Status)
		}
		refusals++
	})
	fence := s.intent.Plan.Fence
	for _, restart := range []bool{false, true} {
		life, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		reports := start(life, args)
		if reports.Executor == nil {
			t.Fatal("no executor")
		}
		tick := <-s.wait
		publish := func() {
			_, _, status, beatErr := reports.Executor(life)
			if beatErr != nil || !status.Recovered || !fleetinventory.SameBinding(status.Authority, binding.Worker) {
				t.Fatal("unpublished owner", beatErr)
			}
			remote, ownerErr := client.Owner(life)
			if ownerErr != nil || !remote.Recovered || !fleetinventory.SameBinding(remote.Authority, binding.Worker) {
				t.Fatal("owner exchange", ownerErr)
			}
			publications++
		}
		publish()
		state := ft.NewSupervisor(ft.WorkerConfig{PrivateRoot: root, Hooks: ft.Hooks{Clock: s}}).State
		key := ft.Key{RequestID: "one", AttemptID: "attempt"}
		if restart {
			restored, revision, loadErr := state.Load(ctx, key)
			if loadErr != nil || revision != 2 || restored.Cleanup == nil || !proto.Equal(restored.Plan.Fence, fence) {
				t.Fatal("outstanding attempt not recovered", revision, loadErr)
			}
			recovered++
			remoteOK(t, (ft.SessionBootstrap{Busy: client}).Cleanup(ctx, fence, s.access.Endpoint))
			t.Log("restart recovered the original attempt before owner publication and released bootstrap custody")
			break
		}
		checkOwnerLock(t, root)
		probe := fleetinventory.ProbePolicy{Now: s.Now, MaxAge: time.Minute}
		facts, e := probe.MeasureInstallation(ctx, client.ServiceRead, nil)
		if e != nil || facts.Boot != binding.Worker.BootID {
			t.Fatal("protected installation read", e)
		}
		observation, e := probe.Node(client).
			Observe(ctx, binding.Worker, s.Now())
		if e != nil || observation.BootID != binding.Worker.BootID {
			t.Fatal("authenticated measurement", e)
		}
		if _, e = client.Command(ctx, hostexec.CommandCall{Dir: "/", Argv: []string{"project"}}); e == nil {
			t.Fatal("generic command accepted")
		}
		refusals++
		if _, e = client.Build(
			ctx,
			fleetinstall.BuildRequest{
				Fence: fence,
				Route: s.intent.Route,
				Scope: fleetinstall.BuildScope{
					Request:       s.intent.Grant.Request,
					Builder:       binding,
					Pins:          record.Deployment.Pins,
					Commit:        installed.Commit,
					BindingSHA256: remoteHash("build"),
				},
			},
		); e == nil {
			t.Fatal("uninstalled build accepted")
		}
		refusals++
		if _, e = client.Restrictions(ctx, fence); e == nil {
			t.Fatal("site opened before bootstrap")
		}
		refusals++
		remoteOK(t, (ft.SessionBootstrap{Busy: client}).Ensure(ctx, fence, s.access.Endpoint))
		restrictions, e := client.Restrictions(ctx, fence)
		remoteOK(t, e)
		if restrictions.ClosureSHA256 != s.access.Policy.Tool.ClosureSHA256 {
			t.Fatal("wrong site")
		}
		sitePath := filepath.Join(root, "site-"+remoteHash("one")+".json")
		remoteOK(t, os.Rename(sitePath, sitePath+".retired"))
		if _, e = client.Restrictions(ctx, fence); e == nil {
			t.Fatal("missing site approval accepted")
		}
		refusals++
		if e = client.Export(
			ctx,
			fence,
			func(io.ReadWriter) error { t.Fatal("transfer started without site authority"); return nil },
		); e == nil {
			t.Fatal("unauthorized export")
		}
		refusals++
		remoteOK(t, os.Rename(sitePath+".retired", sitePath))
		remoteOK(
			t,
			client.Export(
				ctx,
				fence,
				func(stream io.ReadWriter) error { return remoteTransfer(stream, restrictions.ClosureSHA256) },
			),
		)
		tool := s.access.Policy.Tool
		tool.Project = restrictions.Project
		hit, e := ft.CachedExport(ctx, &tool)
		if e != nil || !hit {
			t.Fatal("unverified receipt", e)
		}
		receipts++
		s.handoff(t, ready.Load())
		handoffs++
		t.Log("authenticated startup, owner status, fenced destination handoff and measured export receipt")
		who.changed.Store(true)
		if _, _, status, beatErr := reports.Executor(ctx); beatErr == nil || status.Recovered {
			t.Fatal("changed identity retained readiness")
		}
		refusals++
		tick <- s.Now()
		tick = <-s.wait
		if _, e = client.Owner(ctx); e == nil {
			t.Fatal("changed identity reconnected")
		}
		refusals++
		who.changed.Store(false)
		remoteOK(t, os.WriteFile(secretFile, []byte("changed-secret"), 0600))
		tick <- s.Now()
		tick = <-s.wait
		if _, _, status, beatErr := reports.Executor(ctx); beatErr == nil || status.Recovered {
			t.Fatal("secret substitution on reconnect")
		}
		refusals++
		remoteOK(t, os.WriteFile(secretFile, []byte(secret), 0600))
		tick <- s.Now()
		<-s.wait
		publish()
		t.Log("changed identity and substituted secret refused on reconnect, recovered without replay")
		stop()
		lock, e := os.Open(filepath.Join(root, "owner"))
		remoteOK(t, e)
		remoteOK(t, unix.Flock(int(lock.Fd()), unix.LOCK_EX))
		remoteOK(t, lock.Close())
		id := remoteHash("pending")
		dir := filepath.Join(root, "attempt-"+id)
		_, e = state.Save(
			ctx,
			key,
			0,
			ft.Ownership{
				Plan:      s.intent.Plan,
				Owner:     id,
				Root:      filepath.Join(dir, "work"),
				SpoolRoot: filepath.Join(dir, "return"),
				Status:    &wire.Status{Phase: wire.Phase_PHASE_CLEANING},
			},
		)
		remoteOK(t, e)
	}
	if publications != 3 || recovered != 1 || refusals != 12 || receipts != 1 || handoffs != 1 || reads.Load() < 12 {
		t.Fatal("incorrect exchange counts")
	}
	t.Logf(
		"authenticated journal exchanges=%d owner publications=%d refusals=%d recovered attempts=%d handoffs=%d receipts=%d",
		reads.Load(),
		publications,
		refusals,
		recovered,
		handoffs,
		receipts,
	)
}

func (s *remoteJournal) handoff(t *testing.T, d *fleetinstall.Destination) {
	t.Helper()
	ctx := t.Context()
	cfg, err := d.BindOwner(ctx, ft.ExecutorConfig{})
	remoteOK(t, err)
	fence := s.intent.Plan.Fence
	session, err := cfg.Owner.ConnectOwner(
		ctx,
		ft.OwnerConnection{Endpoint: s.access.Endpoint, Fence: fence, Grant: s.intent.Grant},
	)
	remoteOK(t, err)
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	challenge := []byte(remoteHash("challenge"))[:sha256.Size]
	remoteOK(
		t,
		ft.WriteFrame(
			session,
			&wire.Frame{
				Version:   ft.ProtocolVersion,
				Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: challenge}},
			},
		),
	)
	frame, err := ft.ReadFrame(session)
	remoteOK(t, err)
	if !bytes.Equal(frame.GetReady().GetChallenge(), challenge) ||
		!proto.Equal(frame.GetReady().GetMachine(), fence.Machine) {
		t.Fatal("wrong owner handshake")
	}
	remoteOK(
		t,
		ft.WriteFrame(
			session,
			&wire.Frame{
				Version:   ft.ProtocolVersion,
				Fence:     fence,
				Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}},
			},
		),
	)
	frame, err = ft.ReadFrame(session)
	remoteOK(t, err)
	if !proto.Equal(frame.Fence, fence) || frame.GetStatus().GetPhase() != wire.Phase_PHASE_NOT_STARTED {
		t.Fatal("unexpected handoff status", frame)
	}
}

func TestFleetR9_RemoteBuildService(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &remoteJournal{Home: inventorytest.New(t), wait: make(chan chan time.Time, 1)}
	root := filepath.Join(s.Home.State, "fleet-worker")
	remoteOK(t, os.Mkdir(root, 0700))
	exe, installed := remoteRuntime(t, root)
	record, journal := s.install(t, root, installed)
	binding := record.Binding
	sitePath := filepath.Join(root, workerSiteName("one"))
	var site fleetinstall.SiteWork
	remoteOK(t, readWorkerRecord(root, workerSiteName("one"), &site))
	site.BuildLimits.Tools = []string{"bin", "bin/tool"}
	site.Local.Tool.ClosureSHA256 = ""
	s.access.Policy.Tool.ClosureSHA256 = ""
	s.intent.Plan.Manifest.Tool.ClosureSha256 = ""
	digest, digestErr := ft.ManifestSHA256(s.intent.Plan.Manifest)
	remoteOK(t, digestErr)
	s.intent.Plan.Fence.ManifestSha256 = digest
	remoteWrite(t, sitePath, site)
	req := s.intent.Grant.Request
	installed.Pins = record.Deployment.Pins
	scope, err := fleetinstall.NewBuildScope(req, site.Job.Binding, installed, binding)
	remoteOK(t, err)
	s.intent.Plan, err = ft.PreparationPlan(s.intent.Grant, scope.BindingSHA256)
	remoteOK(t, err)
	installBuildManifest(t, root, exe, scope, append([]fleetinstall.ObjectPin(nil), site.Job.Scope.Objects...))
	who := new(remoteWho)
	const secret = "synthetic-fleet-secret"
	secretFile := filepath.Join(s.Home.State, "secret")
	remoteOK(t, os.WriteFile(secretFile, []byte(secret), 0600))
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			WhoIs:   who,
			Secret:  secret,
			Address: "127.0.0.1:0",
			Hosts:   []hosts.Host{{Name: binding.Worker.Name, Address: "lab.invalid:7443"}},
			Handler: http.NotFoundHandler(),
		},
	)
	remoteOK(t, err)
	who.addr = relay.Addr().String()
	pin := hostrelay.FixedPeer{
		Binding: binding,
		Current: func(context.Context) (fleetinstall.FixedBinding, error) { return binding, nil },
	}
	registration := &remoteRegistration{Context: ctx, ready: make(chan struct{})}
	stopped := make(chan error, 2)
	var reads atomic.Int32
	go func() { stopped <- relay.Serve(ctx) }()
	go func() {
		stopped <- relay.ServeExchanges(pin)(registration, binding.Owner, func(c context.Context, stream ft.EvidenceStream) error {
			if e := journal.ServeOwnerRead(c, stream); e != nil {
				return e
			}
			reads.Add(1)
			return nil
		})
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if e := <-stopped; e != nil {
				t.Error(e)
			}
		}
	})
	<-registration.ready
	host := workerHost{who: who, clock: s, command: s.command, executable: func() (string, error) { return exe, nil }}
	var ready *atomic.Pointer[fleetinstall.Destination]
	args := []string{"--controller", "desk", "--relay", who.addr, "--secret-file", secretFile}
	start := func(c context.Context, argv []string) fleetagent.Config {
		cfg, e := parseNode(argv)
		remoteOK(t, e)
		ready = new(atomic.Pointer[fleetinstall.Destination])
		cfg.worker = host
		cfg.worker.ready = ready
		cfg.worker.getenv = s.Getenv
		cfg.seams.now = s.Now
		cfg.seams.build = installed.Commit
		reports, startErr := nodeReports(c, cfg, nil, nil, s.Home.State, slog.Default())
		remoteOK(t, startErr)
		return reports
	}

	reports := start(ctx, args)
	if reports.Executor == nil {
		t.Fatal("no worker")
	}
	<-s.wait
	if _, _, _, err = reports.Executor(ctx); err != nil {
		t.Fatal(err)
	}
	client := relay.BuildClient(pin, host.releaseReader(root))
	readyTools, err := client.Read(ctx, scope)
	if err != nil || !readyTools.Cold || readyTools.Receipt != nil {
		t.Fatalf("expected authenticated cold readiness: %v", err)
	}
	site.BuildLimits.Tools = nil
	remoteWrite(t, sitePath, site)
	if _, err = client.Read(ctx, scope); err == nil {
		t.Fatal("accepted withdrawn job approval")
	}
	site.BuildLimits.Tools = []string{"bin", "bin/tool"}
	remoteWrite(t, sitePath, site)
	request := fleetinstall.BuildRequest{Scope: scope, Fence: s.intent.Plan.Fence, Route: s.intent.Route}
	if _, err = client.Produce(ctx, request); err == nil {
		t.Fatal("missing released entry material accepted")
	}
	intents, err := filepath.Glob(filepath.Join(root, "receipts", "*", "intent"))
	if err != nil || len(intents) != 1 || reads.Load() < 2 {
		t.Fatalf(
			"production did not reach authorized staging: intents=%v journal reads=%d err=%v",
			intents,
			reads.Load(),
			err,
		)
	}
	if _, err = client.Protected(ctx, request); err == nil {
		t.Fatal("incomplete production published a digest")
	}

	t.Logf(
		"authenticated cold readiness, withdrawn job refused, journal reads=%d without closure, missing entry stopped publication",
		reads.Load(),
	)
}

func installBuildManifest(
	t *testing.T,
	root, exe string,
	scope fleetinstall.BuildScope,
	members []fleetinstall.ObjectPin,
) {
	t.Helper()
	share := filepath.Join(filepath.Dir(filepath.Dir(exe)), "share", "orrery")
	remoteOK(t, os.Chmod(share, 0700))
	const tool = "/nix/store/tool"
	inputs := fleetinstall.BuildInputs{
		Nix:                tool,
		Bash:               tool,
		Coreutils:          tool,
		Devenv:             tool,
		Store:              map[string]string{tool: remoteHash("nar")},
		NixSHA256:          remoteHash("nix"),
		RegistrationSHA256: remoteHash("registration"),
	}
	for j := range members {
		members[j].Commit = ""
	}
	write := func(name, key string, value any) string {
		data, err := json.Marshal(
			map[string]any{
				"System": map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH],
				"Lock":   scope.Request.Pins.LockSha256,
				"Entry":  "devenv",
				key:      value,
			},
		)
		remoteOK(t, err)
		remoteOK(t, os.WriteFile(filepath.Join(share, name), data, 0555))
		return remoteHash(string(data))
	}
	path := filepath.Join(share, "fleet-runtime")
	desc, err := os.ReadFile(path)
	remoteOK(t, err)
	descriptor := string(
		desc,
	) + write(
		"fleet-bootstrap",
		"Inputs",
		inputs,
	) + " " + write(
		"fleet-disclosure",
		"Members",
		members,
	) + "\n"
	remoteOK(t, os.Remove(path))
	remoteOK(t, os.WriteFile(path, []byte(descriptor), 0555))
	remoteOK(t, os.Chmod(share, 0555))
	remoteWrite(
		t,
		filepath.Join(root, "release.json"),
		fleetinstall.RuntimeRelease{
			Output:           filepath.Dir(filepath.Dir(exe)),
			Commit:           scope.Commit,
			DescriptorSHA256: remoteHash(descriptor),
		},
	)
}

func TestFleetR12_ProofReceiptView(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "state", "orrery", "fleet-worker")
	remoteOK(t, os.MkdirAll(root, 0700))
	host := workerHost{getenv: func(key string) string {
		if key == "XDG_STATE_HOME" {
			return filepath.Join(home, "state")
		}
		if key == "HOME" {
			return home
		}
		return ""
	}}
	authority := func(name string, worker bool) fleet.Authority {
		return fleet.Authority{
			Name:       name,
			Worker:     worker,
			Controller: !worker,
			BootID:     "boot",
			Mapping:    "mapping",
			Machine:    &fv.FleetMachine{MachineId: name, Incarnation: "fixed"},
		}
	}
	binding := fleetinstall.FixedBinding{
		Worker:     authority("vermissian", true),
		Controller: authority("central", false),
		Owner:      fleetinstall.ServiceIdentity{Principal: "worker", Protocol: fleetinstall.FixedOwner, Revision: "1"},
		Journal: fleetinstall.ServiceIdentity{
			Principal: "controller",
			Protocol:  fleetinstall.FixedJournal,
			Revision:  "2",
		},
	}
	var svc hostrelay.WorkerService
	host.receiptService(WorkerState{StateDir: root}, &svc)
	if svc.Receipts(binding) != nil {
		t.Fatal("unapproved receiver")
	}
	argv := []string{"verify", "proof"}
	grant := receiptGrant{
		Worker:      "worker",
		Controller:  "controller",
		Project:     "/paper",
		TrustDomain: "domain",
		Commands:    [][]string{argv},
	}
	remoteWrite(t, filepath.Join(root, "receipt-view.json"), grant)
	if svc.Receipts(binding) == nil {
		t.Fatal("missing protected receiver")
	}
	var work fleetinstall.SiteWork
	work.Local.Tool.TrustDomain = grant.TrustDomain
	key := &fv.FleetWorkKey{Kind: fv.FleetWorkKind_FLEET_WORK_KIND_CAPTURE, Repository: grant.Project}
	work.Job.Binding.Keys = []*fv.FleetWorkKey{key}
	work.Job.Binding.Selection.Repository = grant.Project
	work.Job.Binding.Argv = argv
	remoteOK(t, host.authorizeView(root, binding, &work))
	dir, err := verificationDir(host.getenv)
	remoteOK(t, err)
	if work.Local.Tool.ReceiptView != dir || dir != filepath.Join(home, "state", "orrery", "fleet-proof") {
		t.Fatal("wrong released reader path")
	}
	key.Kind = fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	remoteOK(t, host.authorizeView(root, binding, &work))
	if work.Local.Tool.ReceiptView != "" {
		t.Fatal("ordinary command got capture view")
	}
	key.Kind = fv.FleetWorkKind_FLEET_WORK_KIND_CAPTURE
	work.Job.Binding.Argv = []string{"other"}
	remoteOK(t, host.authorizeView(root, binding, &work))
	if work.Local.Tool.ReceiptView != "" {
		t.Fatal("other capture got view")
	}
	var out bytes.Buffer
	remoteOK(t, verifyFleet(t.Context(), []string{"--latest-receipt", "--allow-absent"}, &out, host.getenv))
	entries, err := os.ReadDir(filepath.Dir(root))
	remoteOK(t, err)
	if len(entries) != 1 || entries[0].Name() != "fleet-worker" || !strings.Contains(out.String(), "no receipt") {
		t.Fatal("verification opened state", entries)
	}
	t.Log("vermissian local XDG path, absence without database or socket, denied unrelated commands and captures")
}
