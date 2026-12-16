package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/cli"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

type proofLabWho struct{ address string }

func (w *proofLabWho) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	node := &tailcfg.Node{Name: "lab.invalid", StableID: "worker"}
	if addr == w.address || w.address == "" {
		node = &tailcfg.Node{Name: "127.0.0.1", StableID: "control"}
	}
	return &apitype.WhoIsResponse{
		Node:        node,
		UserProfile: &tailcfg.UserProfile{LoginName: "operator@example.test"},
	}, nil
}

func connectProofLab(t *testing.T, h *productionHome, local fleetproof.ReceiptReader) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	who := new(proofLabWho)
	const secret = "synthetic-proof-service"
	relay, err := hostrelay.Listen(
		ctx,
		hostrelay.Config{
			Address: "127.0.0.1:0",
			Hosts:   h.state.Machines.Hosts,
			WhoIs:   who,
			Secret:  secret,
			Handler: http.NotFoundHandler(),
		},
	)
	proofCheck(t, err)
	who.address = relay.Addr().String()
	h.state.Relay = relay
	pin := h.services.Fixed["lab"].Peer
	reg := &viewRegistration{Context: ctx, ready: make(chan struct{})}
	done := make(chan error, 2)
	go func() { done <- relay.Serve(ctx) }()
	go func() {
		done <- relay.ServeExchanges(pin)(reg, pin.Binding.Owner, func(context.Context, ft.EvidenceStream) error { return fleetproof.ErrUnavailable })
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	})
	select {
	case <-reg.ready:
	case err = <-done:
		done <- err
		t.Fatal(err)
	}
	service := hostrelay.WorkerService{Receipts: func(b fleetinstall.FixedBinding) *fleetproof.ReceiptReceiver {
		if !pin.Binding.Matches(b) {
			return nil
		}
		return &fleetproof.ReceiptReceiver{StateDir: local.StateDir}
	}}
	ready := make(chan struct{}, 1)
	relay.Worker(pin).OnReceiptConnect(func(context.Context) error { ready <- struct{}{}; return nil })
	sessionCtx, endSession := context.WithCancel(ctx)
	link, err := service.Open(
		hostrelay.ForwardConfig{Address: who.address, Secret: secret},
		who,
		pin,
	)(
		sessionCtx,
		pin.Binding.Journal,
	)
	proofCheck(t, err)
	if _, live := link.Peer(); !live {
		t.Fatal("proof lab session not live after open")
	}
	<-ready
	// The session's teardown retires its verification pins, and nothing joins it. Ending the
	// session and waiting for the retirement here keeps that teardown ahead of the removal of
	// the state directory, which the test's temp cleanup performs later.
	t.Cleanup(func() {
		endSession()
		if retireErr := awaitLivePinsRetired(local.StateDir); retireErr != nil {
			t.Error(retireErr)
		}
	})
}

type proofLab struct {
	*productionHome
	boundary      *spotBoundary
	prefix        ProviderPrefix
	target        fleetproof.Intervention
	checks        int
	inside        bool
	generation    ProofGeneration
	fresh         fleet.Freshness
	held, missing atomic.Bool
	caller        chan context.Context
	notify        func(context.Context, fleetproof.CollectionCut) error
	end           func(string) error
	local         fleetproof.ReceiptReader
}

func (l *proofLab) session(ctx context.Context, p enginehost.ProofProcess) (OperatorSession, error) {
	if p.PID != os.Getpid() {
		return OperatorSession{}, fleetproof.ErrUnavailable
	}
	session := OperatorSession{
		Controller: l.state.Controller,
		ID:         "operator",
		Operator:   p,
		Complete:   true,
		Freshness:  l.fresh,
	}
	for pid := p.PID; pid > 0; {
		start, parent := hostexec.LocalPeerProcess(pid)
		session.Lineage = append(session.Lineage, enginehost.ProofProcess{PID: pid, Start: start})
		pid = parent
	}
	if l.held.Load() {
		session.Detached = []enginehost.ProofProcess{p}
	}
	select {
	case l.caller <- context.WithoutCancel(ctx):
	default:
	}
	return session, nil
}

func (l *proofLab) installSpot(t *testing.T) {
	t.Helper()
	b := newSpotBoundary(t)
	l.boundary = b
	directory := filepath.Join(b.config, "orrery")
	classes, err := os.ReadFile(filepath.Join(directory, "classes.toml"))
	proofCheck(t, err)
	writeRoutingFile(
		t,
		filepath.Join(l.Config, "classes.toml"),
		l.Files["classes.toml"]+"\n"+strings.Replace(
			string(classes),
			`reach = ["ultraviolet"]`,
			`reach = ["desk","ultraviolet"]`,
			1,
		),
	)
	writeRoutingFile(
		t,
		filepath.Join(l.Config, "hosts.toml"),
		l.Files["hosts.toml"]+"\n[[hosts]]\nname=\"ultraviolet\"\naddress=\"ultraviolet.invalid:7443\"\n",
	)
	l.state.Machines, err = hosts.Load(l.Getenv)
	proofCheck(t, err)
	m, ok := l.state.Hosts.(hostexec.Map)
	if !ok {
		t.Fatal("missing host map")
	}
	b.st = l.Store
	m[classesWiringHost] = proofLabLauncher{b, l}
	b.class.Reach = []string{"desk", "ultraviolet"}
	b.inputs.source.Class.Reach = b.class.Reach
	l.connections.Spot = func(context.Context, ControllerState) (SpotInstallation, error) {
		return SpotInstallation{
			Provider: fleetinstall.Provider{
				Slot:      spotKey,
				Class:     b.inputs.source.Class,
				MaxAge:    time.Minute,
				BudgetUSD: 5,
				Inventory: b.spotProvider,
			},
			SSHExecutable: "/synthetic/ssh",
			Current: func(context.Context, fleet.Authority) (*fleetinstall.SpotRoute, error) {
				return nil, fleet.ErrCapacityUnavailable
			},
			Exchange: func(context.Context, ft.Execution, ft.Endpoint, func(io.ReadWriter) error) error {
				return fleet.ErrCapacityUnavailable
			},
		}, nil
	}
}

func newProofLab(t *testing.T) *proofLab {
	t.Helper()
	isolateTempRoot(t)
	h := productionFixture(t)
	l := &proofLab{
		productionHome: h,
		caller:         make(chan context.Context, 1),
		local:          fleetproof.ReceiptReader{StateDir: viewHome(t, true)},
	}
	l.installSpot(t)
	for _, name := range []string{"fleet", "holders", "fleet-proof"} {
		proofCheck(t, os.MkdirAll(filepath.Join(h.State, name), 0700))
	}
	h.publish(t, "verification-host.json", "lab")
	secret := bytes.Repeat([]byte{43}, 32)
	h.add(t, "third", false)
	h.add(t, "fourth", false)
	job := h.jobs["third"]
	repo := policyFixture{repo: job.Binding.Selection.Repository, host: hostexec.NewLocal()}
	declaration := strings.Replace(
		installedDeclaration,
		`{class="fixed",name="existing"}`,
		`{class="fixed",name="existing"},{class="gates",name="remote"}`,
		1,
	)
	job.Binding.Selection.CodeCommit = repo.commit(t, fleet.DeclarationPath, declaration)
	h.jobs["third"] = job
	h.deployment.Projects[2].DeclarationSHA256 = policyHash(declaration)
	var policy servicePolicy
	_, err := protectedRecord(h.root, "policy.json", &policy)
	proofCheck(t, err)
	policy.PolicyDeployment = h.deployment
	h.pins.Policy, h.pins.Capabilities, err = h.deployment.Pins()
	proofCheck(t, err)
	h.Origin.Status.Installed = h.pins
	h.Worker.Status.Installed = h.pins
	fixed := h.services.Fixed["lab"]
	fixed.Reader.Root = h.root
	measured, _, err := fixed.Reader.Endpoint(t.Context(), "lab")
	proofCheck(t, err)
	h.Worker.Binding = measured.Host
	h.Worker.Status.Authority = measured.Host
	fixed.Peer.Binding.Worker = measured.Host
	fixed.Peer.Current = func(context.Context) (fleetinstall.FixedBinding, error) { return fixed.Peer.Binding, nil }
	h.services.Fixed["lab"] = fixed
	connectProofLab(t, h, l.local)
	for i := range policy.Sites {
		if policy.Sites[i].Endpoint.Host.Worker {
			policy.Sites[i].Measurement.Pins = h.pins
			policy.Sites[i].Endpoint.Host = measured.Host
		}
	}
	h.accepted.PolicySHA256 = h.publish(t, "policy.json", policy)
	h.publish(t, "release.json", h.accepted)
	l.fresh = fleet.Freshness{Authenticated: true, ObservedAt: h.At, ValidUntil: h.At.Add(time.Hour)}
	l.generation = ProofGeneration{
		Generation:       1,
		Commit:           h.accepted.Runtime.Commit,
		DescriptorSHA256: h.accepted.Runtime.DescriptorSHA256,
		Freshness:        l.fresh,
		Changes:          []store.FleetRelease{h.deployment.Projects[0].Release},
		KeySHA256:        proofHash(secret),
	}
	program := privateProgram{
		ExerciseID: "exercise",
		ScenarioID: "scenario",
		Program:    privateRoles{Command: "later", Loss: "third"},
		Requests:   map[string]string{},
	}
	for i, name := range []string{"original", "later", "third", "fourth"} {
		id := "req-" + name
		program.Requests[name] = id
		job := h.jobs[name]
		b := job.Binding
		b.RequestID = id
		b.Policy, b.Capabilities, b.Runner = h.pins.Policy, h.pins.Capabilities, h.pins.Runner
		req, err := (fleet.LocalBinder{Resolver: fleet.OnOrigin(hostexec.NewLocal())}).Bind(t.Context(), b)
		proofCheck(t, err)
		digest, err := fleetinstall.RequestSHA256(req)
		proofCheck(t, err)
		occ := Occurrence{Checkout: b.Checkout, Limits: h.deployment.Projects[i].Rules[0].Limits}
		occ.Limits.Tools = []string{"bin", "bin/env"}
		route := h.Installed.Paths[0].Reach.Route
		fence := &wire.Fence{RequestId: req.RequestId, AttemptId: "approved", Machine: h.Worker.Binding.Machine}
		h.publish(
			t,
			"work-"+digest+".json",
			approvedOccurrence{
				RequestSHA256: digest,
				PolicySHA256:  h.accepted.PolicySHA256,
				Occurrence:    occ,
				Builder:       "lab",
				Route:         route,
				Fence:         fence,
			},
		)
		evidence := h.buildEvidence(req)
		b.Arrived = req.Arrived.AsTime()
		scope, err := fleetinstall.NewBuildScope(
			req,
			b,
			fleetinstall.Runtime{Commit: h.accepted.Runtime.Commit, Pins: h.pins},
			evidence.Builder,
		)
		proofCheck(t, err)
		receipt := fleetinstall.BuildReceipt{
			Production: fleetinstall.BuildRequest{Scope: scope, Fence: fence, Route: route},
			Evidence:   evidence,
		}
		h.receipts[id] = receipt
		h.protected[id], err = receipt.Digest()
		proofCheck(t, err)

		l.generation.Workloads = append(
			l.generation.Workloads,
			ProofMeasurement{
				ExerciseID:     "exercise",
				ScenarioID:     "scenario",
				WorkloadID:     name,
				Slot:           "slot-" + name,
				ProjectID:      "project-" + name,
				Request:        req,
				WorktreeSHA256: policyHash("tree"),
				InputSHA256:    policyHash("input"),
				ApprovalSHA256: proofHash(proofJSON(t, occ)),
				Disposable:     name == "third",
			},
		)
	}
	plans := proofJSON(t, []privateProgram{program})
	l.generation.PlansSHA256 = proofHash(plans)
	writeProofInput(t, filepath.Join(h.root, "proof-plans.json"), plans)
	writeProofInput(t, filepath.Join(h.root, "proof-alias.key"), secret)
	h.connections.Authority = ProofInputs{
		Session:   l.session,
		Installed: func(context.Context) (ProofGeneration, error) { return l.generation, nil },
		Safety: func(_ context.Context, key fleetproof.Occurrence, d string) (ProofSafety, error) {
			return ProofSafety{
				Generation:     1,
				Occurrence:     key,
				RequestSHA256:  d,
				GameFree:       true,
				LossAuthorized: true,
				HourlyUSD:      1,
				Freshness:      l.fresh,
			}, nil
		},
	}
	h.connections.Exercise = l.exercise
	return l
}

func (l *proofLab) exercise(context.Context, ControllerState, InstalledServices) (ProofServicePorts, error) {
	ports := ProofServicePorts{
		Provider: &ProofProviderSources{Class: "gates", Provenance: v1.ProofProvenance_PROOF_PROVENANCE_LIVE,
			Read: func(_ context.Context, cut fleetproof.CollectionCut) (ProviderPrefix, error) {
				if cut.Generation == 1 {
					return ProviderPrefix{Cut: cut}, nil
				}
				return l.prefix, nil
			}},
		ValidUntil: func() time.Time { return l.fresh.ValidUntil },
		Subscribe: func(_ context.Context, notify func(context.Context, fleetproof.CollectionCut) error, end func(string) error) error {
			l.notify, l.end = notify, end
			return nil
		},
	}
	if !l.missing.Load() {
		ports.Operator = l.operator
	}
	return ports, nil
}

func TestFleetR12_InstalledProofService(t *testing.T) {
	l := newProofLab(t)
	ctx := t.Context()
	t.Run("missing-authority", func(t *testing.T) {
		l.missing.Store(true)
		defer l.missing.Store(false)
		blocked, err := productionController(ctx, l.state, l.connections, l.executable)
		blocked = awaitControllerSettled(t, blocked)
		proofCheck(t, err)
		if blocked.Proof != nil || blocked.Unavailable["proof"] == nil {
			t.Fatal("missing operator enabled proof")
		}
		cfg := enginehost.FleetCutoverConfig{Getenv: l.Getenv, StateDir: l.State}
		cfg.Controller.Broker = grants.Config{Store: l.Store, Host: l.state.Controller, Clock: l.state.Clock}
		proofCheck(t, blocked.Configure(ctx, &cfg))
		if cfg.Factories.Proof != nil || cfg.Factories.Work == nil || cfg.Factories.Transport == nil {
			t.Fatal("ordinary work unavailable")
		}
		l.empty(t)
	})
	out, err := productionController(ctx, l.state, l.connections, l.executable)
	out = awaitControllerSettled(t, out)
	proofCheck(t, err)
	if out.Proof == nil {
		t.Fatal(out.Unavailable)
	}
	cfg := enginehost.FleetCutoverConfig{Getenv: l.Getenv, StateDir: l.State}
	cfg.Controller.Broker = grants.Config{Store: l.Store, Host: l.state.Controller, Clock: l.state.Clock}
	turns := make(chan fleet.BoardPage, 1)
	allow := make(chan struct{})
	cfg.Controller.Driver.Rulings = &enginehost.FleetRulingConfig{
		Judge: func(ctx context.Context, page fleet.BoardPage, _ fleet.PageReader) (fleet.Batch, error) {
			batch := fleet.Batch{Snapshot: page.Snapshot}
			for _, reason := range page.Reasons {
				if !reason.Due.After(page.AsOf) {
					batch.Ack = append(batch.Ack, reason.ID)
				}
			}
			for _, wait := range page.Waiting {
				if wait.Version.RequestID == "req-third" {
					select {
					case turns <- page:
					case <-ctx.Done():
						return fleet.Batch{}, ctx.Err()
					}
					select {
					case <-allow:
					case <-ctx.Done():
						return fleet.Batch{}, ctx.Err()
					}
					if len(wait.Eligible) > 0 {
						batch.Actions = []fleet.Action{
							{
								Kind:      fleet.Admit,
								Target:    &wait.Version,
								Placement: &wait.Eligible[0].Placement,
								Reason:    "available",
							},
						}
					}
				}
			}
			return batch, nil
		},
	}
	l.worker(&out)
	proofCheck(t, out.Configure(ctx, &cfg))
	var adapter enginehost.FleetProofAdapter
	var ports enginehost.FleetAdapters
	bind := cfg.Factories.Proof
	cfg.Factories.Proof = func(ctx context.Context, a enginehost.FleetAdapters, c *enginehost.CommandRuns, r enginehost.FleetRecovery) (enginehost.FleetProofAdapter, error) {
		ports = a
		bound, e := bind(ctx, a, c, r)
		adapter = bound
		return bound, e
	}
	logger := slog.New(slog.DiscardHandler)
	host := newSessionHost(logger)
	host.controllerHosts = l.state.Hosts
	controller, err := host.OpenFleetRuntime(ctx, cfg)
	proofCheck(t, err)
	closed := false
	t.Cleanup(func() {
		if !closed {
			controller.Close()
		}
	})
	path := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := enginehost.Listen(path)
	proofCheck(t, err)
	proofCheck(
		t,
		host.startSessionSocket(
			ctx,
			options{},
			l.Store,
			ln,
			enginehost.ServeConfig{CommandRuns: controller.Commands},
			l.Getenv,
			logger,
		),
	)
	stop := func() {
		host.stopServe()
		if err := <-host.serveDone; err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() {
		if !closed {
			stop()
		}
	})
	client := enginev1connect.NewFleetProofControlClient(cli.SessionHTTPClient(path), cli.SessionBaseURL)
	req := connect.NewRequest(
		&v1.ExerciseFleetRequest{Scenario: out.Proof.Plans[0].Scenario.Ref, ExerciseId: "exercise"},
	)
	l.held.Store(true)
	if _, err = client.ExerciseFleet(ctx, req); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	l.held.Store(false)
	if _, err = client.ExerciseFleet(ctx, req); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
	if adapter == nil {
		t.Fatal("no restored proof")
	}
	ctx = <-l.caller
	session, err := adapter.OpenProof(ctx, req.Msg.Scenario, req.Msg.ExerciseId)
	proofCheck(t, err)
	t.Run("stale-deployment", func(t *testing.T) {
		l.generation.Generation++
		defer func() { l.generation.Generation-- }()
		if _, err := adapter.OpenProof(ctx, req.Msg.Scenario, "exercise"); err == nil {
			t.Fatal("changed generation accepted")
		}
		if _, err := client.ExerciseFleet(ctx, req); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatal(err)
		}
		l.empty(t)
	})
	l.providerRead(t, "budget")
	v, err := ports.Capacity.View(ctx, enginehost.CapacityCheck{Slot: spotKey})
	proofCheck(t, err)
	for _, action := range []fleet.CapacityAction{fleet.CapacityLaunch, fleet.CapacityReuse} {
		v, err = ports.Capacity.Apply(ctx, bindingRuling(v, action))
		if err != nil || v.Fault != "" {
			t.Fatalf("capacity %s: %v %s", action, err, v.Fault)
		}
	}
	if !v.Snapshot.PlacementOpen {
		t.Fatal("capacity closed")
	}
	l.providerRead(t, "launch")
	l.providerRead(t, "presence")
	binding := session.Scenario.Bindings["third"]
	work := enginehost.ProofWork{
		Binding:    binding,
		Occurrence: fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "third", RequestID: binding.RequestID},
	}
	work.Request, err = ports.Work.Bind(ctx, binding)
	proofCheck(t, err)
	expected, err := fleetinstall.NewBuildScope(
		work.Request,
		binding,
		fleetinstall.Runtime{Commit: l.accepted.Runtime.Commit, Pins: l.pins},
		l.receipts[binding.RequestID].Evidence.Builder,
	)
	proofCheck(t, err)
	if expected.BindingSHA256 != l.receipts[binding.RequestID].Production.Scope.BindingSHA256 {
		t.Fatal("approved build scope differs")
	}
	if !proto.Equal(work.Request, l.generation.Workloads[2].Request) {
		t.Fatal("changed pins")
	}
	stream, cancel := context.WithCancel(t.Context())
	reg := &viewRegistration{Context: stream, ready: make(chan struct{})}
	route := fleet.Route{Name: "remote", Class: "gates"}
	events := make(chan grants.Event, 4)
	done := make(chan error, 1)
	go func() {
		done <- controller.Managed.Acquire(reg, grants.Request{Project: "project", Routes: []grants.Route{{Runner: route.Name, Classes: []string{route.Class}, Argv: binding.Argv}}, Holder: "holder", Kind: grants.KindCommand, Command: binding.Argv, Repository: binding.Selection.Repository, Fleet: &grants.Occurrence{Binding: &binding, Restartable: true}}, func(e grants.Event) error { events <- e; return nil })
	}()
	finish := func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}
	defer func() {
		if !closed {
			finish()
		}
	}()
	select {
	case <-reg.ready:
	case err := <-done:
		done <- err
		t.Fatal(err)
	}
	stamped := work
	stamped.Binding.Arrived = binding.Arrived.Add(time.Second)
	stamped.Request = proto.CloneOf(work.Request)
	stamped.Request.Arrived = timestamppb.New(stamped.Binding.Arrived)
	facts, err := adapter.Inspect(ctx, stamped)
	proofCheck(t, err)
	t.Run("ordinary-queue", func(t *testing.T) {
		if facts.QueueID != session.QueueID || ports.Store != l.Store || controller.Commands == nil || l.proofs == 0 ||
			l.proofs != l.reads {
			t.Fatal("different queue")
		}
		t.Logf("queue=%s journal=1 independently verified builds=%d", session.QueueID, l.proofs)
	})
	proofCheck(t, adapter.Enqueue(ctx, work))
	pos := <-events
	if pos.Position != 1 || pos.Grant != nil {
		t.Fatal(pos)
	}
	turn := <-turns
	if !t.Run("withheld", func(t *testing.T) {
		if len(turn.Waiting) != 1 || len(turn.Waiting[0].Eligible) == 0 || len(turn.Leases) != 0 {
			eligible := 0
			if len(turn.Waiting) > 0 {
				eligible = len(turn.Waiting[0].Eligible)
			}
			t.Fatalf("expected one eligible waiter without a lease: waiting=%d eligible=%d leases=%d",
				len(turn.Waiting), eligible, len(turn.Leases))
		}
		history, err := l.Store.ReadFleetHistory(ctx, binding.RequestID)
		proofCheck(t, err)
		if !proto.Equal(history.Request, work.Request) || l.boundary.retired != 0 {
			t.Fatal("intake mismatch or premature effect")
		}
		t.Log("waiting=1 grants=0 interventions=0")
	}) {
		// A failed withheld check must not wait on a grant that the judge will never issue.
		t.FailNow()
	}
	close(allow)
	select {
	case e := <-events:
		if e.Grant == nil {
			t.Fatal("grant missing")
		}
		proofCheck(t, e.Grant.Fleet.BeforeStart(ctx))
		l.intervene(ctx, t, session, adapter, e.Grant.Fleet.Use.Attempt, out.Proof.Work, path, controller.Broker)
	case err := <-done:
		done <- err
		t.Fatal(err)
	case <-turns:
		t.Fatal("did not grant")
	}
	finish()
	stop()
	controller.Close()
	closed = true
	t.Run("restart", func(t *testing.T) {
		restored, err := productionController(ctx, l.state, l.connections, l.executable)
		restored = awaitControllerSettled(t, restored)
		proofCheck(t, err)
		if restored.Proof == nil {
			t.Fatal(restored.Unavailable)
		}
		l.worker(&restored)
		restart := enginehost.FleetCutoverConfig{Getenv: l.Getenv, StateDir: l.State}
		restart.Controller.Broker = cfg.Controller.Broker
		restart.Controller.Driver.Rulings = cfg.Controller.Driver.Rulings
		proofCheck(t, restored.Configure(ctx, &restart))
		host := newSessionHost(logger)
		host.controllerHosts = l.state.Hosts
		reopened, err := host.OpenFleetRuntime(t.Context(), restart)
		proofCheck(t, err)
		defer reopened.Close()
		current, err := reopened.Broker.CapacityOwners(spotKey)
		proofCheck(t, err)
		if !current.Closed || reopened.Commands == nil {
			t.Fatal("uncertain capacity reopened")
		}
		cursor, err := restored.Proof.Open(ctx, "exercise")
		proofCheck(t, err)
		facts, err := cursor.Sources.Billing(ctx, "exercise")
		proofCheck(t, err)
		if len(facts) != 1 || facts[0].GetCost().GetActualUsdMicros() != 30 || l.boundary.retired != 1 ||
			restored.Proof.AliasKey != session.AliasKey {
			t.Fatal("restart lost durable observations or repeated effect")
		}
		sealed, err := l.local.ByID(ctx, "exercise")
		proofCheck(t, err)
		t.Logf("reopened billing=1 effects=1 receipt sha256=%s", sealed.Ref.Sha256)
	})
}

type proofLabLauncher struct {
	*spotBoundary
	lab *proofLab
}

func (h proofLabLauncher) Launch(ctx context.Context, c hostexec.Launch) (hostexec.Held, error) {
	head := h.head()
	if head.Pending == nil || head.Pending.Action != fleet.CapacityLaunch {
		return nil, fleet.ErrCapacityUnavailable
	}
	h.guarded = head.Pending
	defer func() { h.guarded = nil }()
	return h.spotBoundary.Launch(ctx, c)
}

// worker adds the synthetic spot worker to the topology a controller reads. The
// installed services read topology from the published generation on every
// refresh (InstalledServices.generation), so the fixture is applied to that
// generation as well as to the copy out holds. A later publication is a
// production refresh and reads the real topology again.
func (l *proofLab) worker(out *ControllerServices) {
	out.Work.Topology = l.syntheticSpot(out.Work.Topology)
	if out.live == nil {
		return
	}
	out.live.mu.Lock()
	defer out.live.mu.Unlock()
	out.live.current.Work.Topology = l.syntheticSpot(out.live.current.Work.Topology)
}

func (l *proofLab) syntheticSpot(
	topology func(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error),
) func(context.Context, string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
	return func(ctx context.Context, id string) ([]fleetinventory.Path, []PolicyEndpoint, error) {
		paths, sites, err := topology(ctx, id)
		b := l.boundary
		if err != nil || id != "req-third" || b.box.Machine == nil {
			return paths, sites, err
		}
		for _, site := range sites {
			ep := &site.Route.Endpoint
			if !ep.Host.Worker {
				continue
			}
			channel := *l.Worker
			ep.Host.Name = b.box.Name
			ep.Host.Machine = b.box.Machine
			ep.Host.Mapping = "synthetic-spot"
			ep.Host.BootID = "spot-boot"
			ep.Host.LaunchedClass = "gates"
			ep.Node = false
			ep.Address = ""
			ep.SSHHost = strings.ReplaceAll(b.inputs.source.Class.Address, "{name}", ep.Host.Name)
			channel.Binding = ep.Host
			channel.Status.Authority = ep.Host
			ep.Channel = &channel
			paths = append(
				paths,
				fleetinventory.Path{
					Address: b.inputs.source.Class.Address,
					Reach: fleet.Reach{
						Origin:      l.origin.Machine,
						Destination: ep.Host.Machine,
						Route:       fleet.Route{Name: "remote", Class: "gates"},
					},
				},
			)
			return paths, append(sites, site), nil
		}
		return nil, nil, fleet.ErrCapacityUnavailable
	}
}

func (h proofLabLauncher) Command(ctx context.Context, c hostexec.CommandCall) ([]byte, error) {
	if len(c.Argv) == 6 && c.Argv[1] == "retire" {
		head := h.head()
		if !h.lab.inside || head.Intervention == "" || head.Intervention != c.Argv[3] || head.PlacementOpen ||
			h.lab.checks < 3 {
			return nil, fleet.ErrCapacityUnavailable
		}
		h.guarded = &fleet.CapacityOperation{
			OperationID: head.Intervention,
			Action:      fleet.CapacityRetire,
			Target:      head.Target,
		}
		defer func() { h.guarded = nil }()
		if _, err := h.spotBoundary.Command(ctx, c); err != nil {
			return nil, err
		}
		return nil, context.DeadlineExceeded
	}
	return h.spotBoundary.Command(ctx, c)
}

func (l *proofLab) operator(
	_ context.Context,
	target fleetproof.Intervention,
	run func(enginehost.ProofOperatorRead) error,
) error {
	l.inside = true
	defer func() { l.inside = false }()
	return run(func(ctx context.Context) (enginehost.ProofInterventionApproval, enginehost.ProofActivity, error) {
		l.checks++
		history, err := l.Store.ReadFleetHistory(ctx, target.RequestID)
		owner, _ := store.FleetOwner(history)
		return enginehost.ProofInterventionApproval{
			Target:     l.target,
			Freshness:  l.fresh,
			OperatorID: "operator",
			ApprovalID: "approval",
			Approved:   true,
			Disposable: true,
		}, enginehost.ProofActivity{
			Freshness:       l.fresh,
			Running:         []fleet.AttemptFence{owner},
			Complete:        true,
			CollectionClear: true,
		}, err
	})
}

func (l *proofLab) providerRead(t *testing.T, what string) {
	t.Helper()
	b := l.boundary
	now := l.At.Add(time.Duration(len(l.prefix.Reads)-3) * time.Second)
	a := spotAuthority{Host: b, Now: func() time.Time { return now }, spotSource: *b.inputs.source, budget: 5}
	var read ProviderRead
	var err error
	switch what {
	case "launch":
		read, err = a.ReadProofOperation(t.Context(), b.box.LaunchID, "launch")
	case "retire":
		read, err = a.ReadProofOperation(t.Context(), b.head().Intervention, "retire")
		read.Loss = &l.target
	case "bill":
		read = ProviderRead{
			At: now,
			Bill: &InstanceBill{
				Region:          b.box.Region,
				Instance:        b.box.ProviderID,
				ReceiptID:       "bill",
				ActualUSDMicros: proto.Int64(30),
			},
		}
	default:
		read, err = a.ReadProofList(t.Context())
		if what == "budget" && err == nil {
			guard, e := a.observation(*read.Sample, read.Fresh, fleet.CapacitySnapshot{}, "")
			proofCheck(t, e)
			read.Guard = &guard
		}
	}
	proofCheck(t, err)
	read.LaunchID = b.box.LaunchID
	l.prefix.Reads = append(l.prefix.Reads, read)
}

func (l *proofLab) intervene(
	ctx context.Context,
	t *testing.T,
	s enginehost.ProofSession,
	adapter enginehost.FleetProofAdapter,
	owner fleet.AttemptFence,
	observer ft.WorkObserver,
	path string,
	broker *grants.Broker,
) {
	t.Helper()
	b := l.boundary
	l.target = fleetproof.Intervention{
		Occurrence:     fleetproof.Occurrence{ExerciseID: "exercise", WorkloadID: "third", RequestID: owner.RequestID},
		InterventionID: "loss-one",
		GrantID:        owner.GrantID,
		LeaseID:        owner.LeaseID,
		HolderID:       owner.HolderID,
		AttemptID:      owner.AttemptID,
		Machine:        owner.Machine,
		InstanceID:     b.box.ProviderID,
		FenceID:        "spot-2-3",
	}
	control := enginehost.ProofController{Caller: func(ctx context.Context) (enginehost.ProofCaller, error) {
		return adapter.ProofAuthority(ctx, os.Getpid())
	}, Now: l.state.Clock.Now, Program: s.Program, Loss: s.Loss, Sources: s.Sources, Order: s.Order, Journal: l.Store}
	history, err := control.ReadFleetHistory(ctx, owner.RequestID)
	proofCheck(t, err)
	proofCheck(t, history.ValidateLinks())
	grant := ft.GrantAt(history, owner)
	if grant.Attempt == nil || !proto.Equal(owner.Machine, b.box.Machine) {
		t.Fatal("missing owned attempt")
	}
	l.prefix.Reads[0].LaunchID = b.box.LaunchID
	l.prefix.Bindings = map[string]ProviderBinding{
		b.box.LaunchID: {
			Target:    b.box,
			Owner:     l.target,
			StopID:    "proof-" + proofHash([]byte(l.target.InterventionID)),
			ReleaseID: "release",
		},
	}
	l.prefix.Cut = fleetproof.CollectionCut{ExerciseID: "exercise", Generation: 2}
	proofCheck(t, l.notify(ctx, l.prefix.Cut))
	advance := func() {
		more, nextErr := s.Next(ctx, "exercise")
		proofCheck(t, nextErr)
		if !more {
			t.Fatal("missing observation cut")
		}
	}
	advance()
	facts, err := control.Observe(ctx, "exercise")
	proofCheck(t, err)
	last := facts[len(facts)-1]
	if last.ObservationId != l.target.FenceID || last.GetProvider().GetUncertain() ||
		len(last.GetProvider().GetInstances()) != 1 ||
		last.GetProvider().Instances[0].InstanceId != l.target.InstanceID {
		t.Fatal("missing exact owned provider observation")
	}
	fence := &wire.Fence{
		RequestId: owner.RequestID,
		GrantId:   owner.GrantID,
		HolderId:  owner.HolderID,
		LeaseId:   owner.LeaseID,
		AttemptId: owner.AttemptID,
		Machine:   owner.Machine,
	}
	fence.BoardId = grant.Board.RecordId
	fence.BoardGeneration = proto.Uint64(grant.Board.GetBoard().Generation)
	fence.RulingId = grant.Ruling.RecordId
	fence.ManifestSha256 = proofHash([]byte("synthetic-worker-manifest"))
	sample := &fv.FleetReadings{
		Machine:        owner.Machine,
		AttemptId:      owner.AttemptID,
		ProcessScopeId: "worker-process",
		CpuUsec:        proto.Int64(19),
	}
	proofCheck(t, broker.CheckWork(ctx, fence))
	observer[owner.RequestID](ft.WorkEvent{Plan: ft.Plan{Fence: fence}, Attempt: grant.Attempt, Pulse: sample})
	advance()
	t.Run("authorized", func(t *testing.T) {
		_, err := control.Interrupt(ctx, l.target)
		if !errors.Is(err, fleetproof.ErrUnpublished) || b.retired != 1 || b.purchases != 1 || l.checks < 3 {
			t.Fatalf("interrupt %v checks=%d effects=%d", err, l.checks, b.retired)
		}
		t.Logf("synthetic grants=1 attempts=1 fenced checks=%d interventions=%d", l.checks, b.retired)
	})
	fact, err := control.LookupIntervention(ctx, l.target)
	proofCheck(t, err)
	t.Run("lost-reply", func(t *testing.T) {
		if !fact.GetIntervention().GetInterrupted() || fact.AttemptId != owner.AttemptID || b.retired != 1 {
			t.Fatal("unconfirmed or repeated effect")
		}
		t.Log("lost reply reconciled by operation and absence reads, effects=1 replays=0")
	})
	// An interrupted worker reports through ordinary joined settlement. Keep
	// cleanup and effects uncertain. A provider read cannot append a result.
	result := &fv.FleetResult{
		Machine:         owner.Machine,
		LeaseId:         owner.LeaseID,
		AttemptId:       owner.AttemptID,
		Outcome:         fv.FleetOutcome_FLEET_OUTCOME_INTERRUPTED,
		EffectUncertain: true,
	}
	receipt := &wire.Receipt{Result: result, Readings: sample}
	digest, err := ft.ReceiptSHA256(fence, receipt)
	proofCheck(t, err)
	pair := ft.Committed{
		Fence:   fence,
		Receipt: receipt,
		Result: &fv.FleetRecord{
			RequestId: owner.RequestID,
			RecordId:  "result-" + digest,
			Recorded:  timestamppb.New(l.At),
			Body:      &fv.FleetRecord_Result{Result: result},
		},
		Readings: &fv.FleetRecord{
			RequestId: owner.RequestID,
			RecordId:  "readings-" + digest,
			Recorded:  timestamppb.New(l.At),
			Body:      &fv.FleetRecord_Readings{Readings: sample},
		},
	}
	proofCheck(
		t,
		broker.PublishFleet(
			ctx,
			ft.Report{Fence: fence, Residue: true, EffectUncertain: true},
			pair,
			int64(len(history.Records)),
		),
	)
	history, err = control.ReadFleetHistory(ctx, owner.RequestID)
	proofCheck(t, err)
	proofCheck(t, history.ValidateLinks())
	observer[owner.RequestID](ft.WorkEvent{Plan: ft.Plan{Fence: fence}, Attempt: grant.Attempt, Result: pair.Result})
	l.providerRead(t, "retire")
	l.providerRead(t, "absence")
	l.providerRead(t, "bill")
	l.prefix.Cut.Generation++
	proofCheck(t, l.notify(ctx, l.prefix.Cut))
	proofCheck(t, l.end("exercise"))
	for {
		more, err := s.Next(ctx, "exercise")
		proofCheck(t, err)
		if !more {
			break
		}
	}
	facts, err = control.Observe(ctx, "exercise")
	proofCheck(t, err)
	t.Run("receipt", func(t *testing.T) { l.publish(ctx, t, s, path, history, append(facts, fact)) })
}

func (l *proofLab) empty(t *testing.T) {
	t.Helper()
	for _, m := range l.generation.Workloads {
		if _, err := l.Store.ReadFleetHistory(t.Context(), m.Request.RequestId); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("unexpected intake", err)
		}
	}
	if l.boundary.purchases != 0 || l.boundary.retired != 0 {
		t.Fatal("unexpected provider effect")
	}
	t.Log("enqueues=0 grants=0 effects=0")
}

func (l *proofLab) publish(
	ctx context.Context,
	t *testing.T,
	s enginehost.ProofSession,
	path string,
	h fleet.History,
	facts []*v1.ProofObservation,
) {
	t.Helper()
	counts := make(map[v1.ProofSource]int)
	for _, fact := range facts {
		counts[fact.Source]++
		if fact.ReasonCode != "" {
			t.Fatal(fact.ReasonCode)
		}
	}
	if counts[providerSource] != 5 || counts[billingSource] != 1 || counts[proofOrigin] != 1 ||
		counts[proofDestination] != 1 ||
		counts[policySource] != 1 ||
		counts[v1.ProofSource_PROOF_SOURCE_OPERATOR] != 1 {
		t.Fatal(counts)
	}
	req := h.Request
	history := &v1.ProofHistory{
		RequestId:  req.RequestId,
		QueueId:    s.QueueID,
		WorkloadId: s.Program.Loss,
		Records:    h.Records,
		Keys:       req.Keys,
		Pins:       req.Pins,
		Origin:     req.Origin,
		Arrived:    req.Arrived,
		Source:     v1.ProofSource_PROOF_SOURCE_JOURNAL,
		Observed:   timestamppb.New(l.At),
	}
	// Seal the observed partial run. No invented completion or successful live verdict.
	sealed, err := s.Sealer.Seal(
		ctx,
		&v1.FleetExercise{
			Version:      fleetproof.Version,
			ExerciseId:   "exercise",
			ReceiptId:    "exercise",
			Scenario:     s.Scenario.Ref,
			Exercised:    s.Scenario.Tuple,
			Provenance:   facts[0].Provenance,
			Histories:    []*v1.ProofHistory{history},
			Observations: facts,
			GapCodes:     []string{"feedback-missing"},
		},
	)
	proofCheck(t, err)
	local, err := l.local.ByID(ctx, sealed.Ref.ReceiptId)
	proofCheck(t, err)
	client := enginev1connect.NewFleetReceiptsClient(cli.SessionHTTPClient(path), cli.SessionBaseURL)
	var data []byte
	for {
		page, err := client.GetFleetReceipt(
			ctx,
			connect.NewRequest(
				&v1.GetFleetReceiptRequest{ReceiptId: local.Ref.ReceiptId, OffsetBytes: uint64(len(data))},
			),
		)
		proofCheck(t, err)
		if !proto.Equal(page.Msg.Receipt, sealed.Ref) || page.Msg.OffsetBytes != uint64(len(data)) ||
			len(page.Msg.Page) == 0 {
			t.Fatal("different receipt or empty page")
		}
		data = append(data, page.Msg.Page...)
		if page.Msg.NextOffsetBytes == nil {
			break
		}
		if page.Msg.GetNextOffsetBytes() != uint64(len(data)) {
			t.Fatal("discontinuous receipt")
		}
	}
	if !bytes.Equal(data, local.Bytes) || !bytes.Equal(local.Bytes, sealed.Bytes) ||
		proofHash(data) != local.Ref.Sha256 ||
		bytes.Contains(data, []byte(l.State)) ||
		bytes.Contains(data, []byte(req.Keys[0].Repository)) {
		t.Fatal("unredacted or mismatched publication")
	}
	t.Logf(
		"partial synthetic readiness journal=1 source observations=%d verifier sha256=%s receipt-by-ID sha256=%s",
		len(facts),
		local.Ref.Sha256,
		proofHash(data),
	)
}

// A git checkout among the ancestors of the state path makes the installation
// refuse the path by design. A stray .git in the shared temp directory is an
// environment fault, so the lab must not depend on it. Without that isolation
// the proof is unavailable on whichever run finds the stray entry.
func TestFleetR12_ProofLabIgnoresStrayGitInTempRoot(t *testing.T) {
	poisoned := t.TempDir()
	proofCheck(t, os.Mkdir(filepath.Join(poisoned, ".git"), 0700))
	t.Setenv("TMPDIR", poisoned)
	// The child is a fresh test with its own temp base, so the lab's choice of root is
	// what decides whether its first t.TempDir lands under the poisoned directory.
	t.Run("poisoned-root", func(t *testing.T) {
		if os.Getenv("TMPDIR") != poisoned || !gitAncestor(poisoned) {
			t.Fatal("poisoned temp root not in place before the lab")
		}
		l := newProofLab(t)
		out, err := productionController(t.Context(), l.state, l.connections, l.executable)
		out = awaitControllerSettled(t, out)
		proofCheck(t, err)
		if out.Proof == nil {
			t.Fatal(out.Unavailable)
		}
	})
}

// isolateTempRoot keeps the fixture's temp root free of git ancestors. The
// installation refuses such an ancestor by design, so the shared temp directory
// must not decide whether the lab can install. It must run before the test's
// first t.TempDir, which fixes the temp base, so the testing package owns the
// unique subdirectory and removes it.
func isolateTempRoot(t *testing.T) {
	t.Helper()
	root := os.Getenv("TMPDIR")
	if root == "" {
		root = "/tmp"
	}
	if !gitAncestor(root) {
		return
	}
	home, err := os.UserHomeDir()
	proofCheck(t, err)
	if gitAncestor(home) {
		t.Fatal("no temp root outside a git checkout for the proof lab")
	}
	t.Setenv("TMPDIR", home)
}

// gitAncestor reports whether dir or one of its ancestors holds a .git entry.
// Any entry, or a lookup that is not a plain absence, counts.
func gitAncestor(dir string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
