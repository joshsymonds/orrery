package enginehost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

type proofSite struct {
	FleetSite
	now   func() time.Time
	stale bool
}

func (s *proofSite) Inventory(_ context.Context, b fleet.Binding, now time.Time) (fleet.InventoryVersion, error) {
	inv := labInventory(now)
	for i := range inv.Inventory.Facts.Machines {
		inv.Inventory.Facts.Machines[i].Toolchains[0].LockSHA256 = "pin"
	}
	inv.Inventory.Facts.Origin = inv.Inventory.Facts.Machines[0]
	for id, c := range inv.Routes {
		c.Profile.Argv = b.Argv
		c.Profile.Toolchain.LockSHA256 = "pin"
		if b.RequestID == "probe" {
			c.Profile.Locality = fleet.LocalityOrigin
			c.Profile.Inputs.SiteBound = []string{"private"}
		}
		inv.Routes[id] = c
	}
	return inv, nil
}
func (s *proofSite) Ready(context.Context, fleet.Candidate) (fleet.Peer, error) {
	now := s.now()
	return fleet.Peer{
		Features:  &fv.FleetFeatures{ReaderVersions: []uint32{1}, ExecutorVersions: []uint32{1}},
		Transport: protocol.FleetProtocolVersion,
		Freshness: fleet.Freshness{Authenticated: !s.stale, ObservedAt: now, ValidUntil: now.Add(time.Minute)},
	}, nil
}
func (*proofSite) Negotiate(_ fleet.Peer, v uint32) fleet.Negotiation {
	return fleet.Negotiation{Readable: true, Executable: true, Version: v}
}

type proofWorkPort struct{ FleetWorkAuthority }

func (proofWorkPort) Bind(ctx context.Context, b fleet.Binding) (*fv.FleetRequest, error) {
	r, err := (labBinder{}).Bind(ctx, b)
	if err != nil {
		return nil, err
	}
	r.Pins.ToolEntry = "lab"
	r.Pins.LockSha256 = "pin"
	r.OriginOnly = b.RequestID == "probe"
	return r, nil
}
func (p proofWorkPort) Revalidate(ctx context.Context, b fleet.Binding, r *fv.FleetRequest) error {
	got, err := p.Bind(ctx, b)
	if err != nil || !proto.Equal(got, r) {
		return fleet.ErrStaleRuling
	}
	return nil
}

type proofPins struct{ tuple *v1.ProofTuple }

func (p *proofPins) Current(context.Context, *v1.FleetScenarioRef) (*v1.ProofTuple, error) {
	return proto.CloneOf(p.tuple), nil
}

type normalProofWork struct {
	proofWorkPort
	port *managedPort
}

func (w normalProofWork) Resolve(ctx context.Context, inv FleetInvocation) (FleetProvenance, error) {
	return w.port.resolve(ctx, inv)
}

func ordinaryWithoutProof(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	cfg, _ := cutoverFixture(t)
	lab := newControllerLab(t)
	cfg.Controller.Driver.Rulings.Judge = lab.judge
	port := newManagedPort()
	home := t.TempDir()
	stepGateWriteFile(
		t,
		filepath.Join(home, "orrery", "pools.toml"),
		strings.ReplaceAll(stepGatePoolsText("gate"), "test-host", "origin"),
	)
	cfg.Controller.Commands = CommandRunsConfig{
		Hosts:        hostexec.Map{commandStartHost: port.host},
		GateStateDir: gateShortStateDir(t),
		Environ:      gateEnv("XDG_CONFIG_HOME=" + home),
	}
	cfg.Factories.Inventory = func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error) {
		return &proofSite{now: lab.clk.Now}, nil
	}
	cfg.Factories.Work = func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error) {
		return normalProofWork{port: port}, nil
	}
	ProofInstallation{}.Bind(&cfg.Factories)
	controller, err := OpenFleetCutover(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer controller.Close()
	if controller.Commands.cfg.Pools != controller.Managed {
		t.Fatal("missing authority replaced command pool")
	}
	add := store.StepAdd{ID: commandStartStep, Agent: "implementer", Prompt: "work", Host: commandStartHost}
	if err = cfg.Controller.Broker.Store.ApplyEngine(ctx, []store.EngineOp{add}, lab.clk.Now()); err != nil {
		t.Fatal(err)
	}
	repo, rev := managedPortableRepo(t)
	port.revision = rev
	id, err := controller.Commands.Start(ctx, commandStartStep, []string{"/bin/sh", "check.sh"}, time.Minute, repo)
	if err != nil {
		t.Fatal(err)
	}
	turn := <-lab.turns
	if len(turn.Waiting) != 1 || len(turn.Waiting[0].Eligible) == 0 ||
		turn.Waiting[0].Keys[0].Kind != fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND {
		t.Fatal("normal command did not reach Warden", turn.Waiting)
	}
	if err = controller.Commands.Stop(ctx, id, "withdraw before grant"); err != nil {
		t.Fatal(err)
	}
	t.Logf("ordinary command %s reached Warden without proof authority, withdrawn before grant", id)
}

func TestFleetR9_CommandProofPort(t *testing.T) {
	t.Run("ordinary-command-without-proof-authority", ordinaryWithoutProof)
	cfg, recovery := cutoverFixture(t)
	judge := newControllerLab(t)
	cfg.Controller.Driver.Rulings.Judge = judge.judge
	now := cfg.Controller.Broker.Clock.Now
	site := &proofSite{now: now}
	cfg.Factories.Inventory = func(context.Context, FleetInstallation, FleetProvider) (FleetSite, error) { return site, nil }
	cfg.Factories.Work = func(context.Context, FleetInstallation, FleetSite) (FleetWorkAuthority, error) {
		return proofWorkPort{}, nil
	}
	capacity := newCapacityScript(t)
	capacity.now = now()
	provider := cfg.Factories.Provider
	cfg.Factories.Provider = func(ctx context.Context, i FleetInstallation) (FleetProvider, error) {
		p, err := provider(ctx, i)
		p.Launcher = capacity.adapter
		p.Signals = capacity.control.Signals
		return p, err
	}
	req := labRequest("common", "command", 1)
	req.Kind = grants.KindCommand
	req.Fleet.Binding.Keys[0].Kind = fv.FleetWorkKind_FLEET_WORK_KIND_COMMAND
	req.Fleet.Binding.Keys[0].WorkId = "1"
	probe := labRequest("common", "probe", 1)
	plan := ProofPlan{
		ExerciseID: "exercise",
		Program:    fleetproof.Program{Command: "command", Relocation: "probe", Loss: "loss"},
		Scenario: fleetproof.Scenario{
			Ref:   &v1.FleetScenarioRef{Version: 1, ScenarioId: "installed"},
			Tuple: &v1.ProofTuple{ScenarioSha256: "first"},
			Bindings: map[string]fleet.Binding{
				"command": *req.Fleet.Binding,
				"probe":   *probe.Fleet.Binding,
				"loss":    *labRequest("common", "loss", 1).Fleet.Binding,
			},
		},
	}
	peer, _ := proofProcess(os.Getpid())
	ctx := context.WithValue(t.Context(), proofPeerKey{}, peer)
	pins := &proofPins{proto.CloneOf(plan.Scenario.Tuple)}
	loss := &proofBackend{}
	access := ProofAccess{Operator: peer, Complete: true}
	validUntil := now().Add(time.Minute)
	var reads int
	read := func(_ context.Context, id string) ([]*v1.ProofObservation, error) {
		if id != plan.ExerciseID {
			return nil, errors.New("wrong cursor")
		}
		reads++
		return []*v1.ProofObservation{}, nil
	}
	install := ProofInstallation{Plans: []ProofPlan{plan}, AliasKey: [32]byte{1}, Deployment: pins, Loss: loss,
		Access: func(context.Context, []ProofProcess, []store.GrantRow) (ProofAccess, error) { return access, nil },
		Approve: func(context.Context, fleetproof.Occurrence, *fv.FleetRequest) (ProofApproval, error) {
			return ProofApproval{
				Freshness: fleet.Freshness{
					ObservedAt:    now(),
					ValidUntil:    now().Add(time.Hour),
					Authenticated: true,
				},
				GameFree:       true,
				PolicyApproved: true,
				LossAuthorized: true,
				HourlyUSD:      proto.Float64(0.5),
			}, nil
		},
		Open: func(context.Context, string) (ProofCursor, error) {
			return ProofCursor{
				ExerciseID: plan.ExerciseID,
				Freshness:  fleet.Freshness{Authenticated: true, ObservedAt: now(), ValidUntil: validUntil},
				Sources:    ProofSources{read, read, read, read, read, read, read},
				Next:       func(context.Context, string) (bool, error) { return false, nil },
			}, nil
		},
	}
	install.Bind(&cfg.Factories)
	controller, err := OpenFleetCutover(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if controller != nil {
			controller.Close()
		}
	}()
	service := ServeConfig{CommandRuns: controller.Commands}
	InstallFleetProof(&service, t.TempDir())
	control, ok := service.FleetProofControl.(installedProof)
	if !ok {
		t.Fatal("control missing")
	}
	queue := controller.Commands.queueOf(1, req)
	if control.execution == nil || control.execution != queue.PoolCommands ||
		control.journal != cfg.Controller.Broker.Store ||
		ingressOf(queue) != controller.Managed ||
		controller.Broker != recovery.broker {
		t.Fatal("different ordinary queue or journal")
	}
	exec := control.execution
	db := cfg.Controller.Broker.Store
	t.Run("inside-work-and-uncertain-caller-no-effects", func(t *testing.T) {
		for _, a := range []ProofAccess{{Operator: peer}, {Operator: peer, Complete: true, InsideWork: true}, {Complete: true}} {
			access = a
			if _, err := exec.OpenProof(ctx, plan.Scenario.Ref, plan.ExerciseID); !errors.Is(err, errProofDenied) {
				t.Fatal(err)
			}
		}
		access = ProofAccess{Operator: peer, Complete: true}
		if err := db.AddGrant(
			ctx,
			store.GrantRow{ID: "held", ClientPID: peer.PID, ClientStart: peer.Start, Granted: now()},
		); err != nil {
			t.Fatal(err)
		}
		if _, err := exec.ProofAuthority(ctx, peer.PID); !errors.Is(err, errProofDenied) {
			t.Fatal("accepted held kernel peer", err)
		}
		if err := db.EndGrant(ctx, "held"); err != nil {
			t.Fatal(err)
		}
		if _, err := exec.ProofAuthority(ctx, peer.PID+1); !errors.Is(err, errProofDenied) {
			t.Fatal("accepted another PID")
		}
	})
	if _, err := exec.OpenProof(ctx, plan.Scenario.Ref, "wrong"); err == nil {
		t.Fatal("unknown exercise")
	}
	pins.tuple.ScenarioSha256 = "drift"
	if _, err := exec.OpenProof(ctx, plan.Scenario.Ref, plan.ExerciseID); err == nil {
		t.Fatal("stale deployment")
	}
	pins.tuple = proto.CloneOf(plan.Scenario.Tuple)
	validUntil = now()
	if _, err := exec.OpenProof(ctx, plan.Scenario.Ref, plan.ExerciseID); err == nil {
		t.Fatal("expired cursor")
	}
	validUntil = now().Add(time.Minute)
	session, err := exec.OpenProof(ctx, plan.Scenario.Ref, plan.ExerciseID)
	if err != nil || session.missing(ctx, plan.ExerciseID) != "" || reads != 7 {
		t.Fatal(err, reads)
	}
	binding := controller.Managed.proof
	o := binding.offers["command"]
	b := o.binding
	b.Arrived = now().Add(-time.Second)
	request, err := exec.Bind(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	driver := ProofController{
		Queue:      exec,
		Journal:    control.journal,
		QueueID:    session.QueueID,
		Caller:     control.caller,
		Now:        now,
		Program:    session.Program,
		Negotiator: exec,
	}
	if err := driver.Preflight(ctx, o.key, b, request); err == nil {
		t.Fatal("scenario invented a command")
	}
	events := make(chan grants.Event, 3)
	done := make(chan error, 1)
	checkCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { done <- queue.Acquire(checkCtx, req, func(e grants.Event) error { events <- e; return nil }) }()
	select {
	case <-o.prepared:
	case err := <-done:
		t.Fatal(err)
	}
	t.Run("stale-peer-changed-binding-no-enqueue", func(t *testing.T) {
		site.stale = true
		if err := driver.Submit(ctx, o.key, b, request); err == nil {
			t.Fatal("stale peer")
		}
		site.stale = false
		changed := b
		changed.Selection.CommonDir = "another"
		if err := driver.Submit(ctx, o.key, changed, request); err == nil {
			t.Fatal("changed occurrence")
		}
		state, err := db.RestoreFleet(ctx)
		if err != nil || len(state.Queue) != 0 || len(state.Grants) != 0 || len(state.Histories) != 0 ||
			loss.losses.Load() != 0 {
			t.Fatal("prerequisite failure had effects", err)
		}
	})
	if err := driver.Preflight(ctx, o.key, b, request); err != nil {
		t.Fatal(err)
	}
	if err := driver.Submit(ctx, o.key, b, request); err != nil {
		t.Fatal(err)
	}
	if e := <-events; e.Position != 1 || e.Grant != nil {
		t.Fatal(e)
	}
	turn := <-judge.turns
	if len(turn.Waiting) != 1 || len(turn.Leases) != 0 {
		t.Fatal("did not await ordinary Warden")
	}
	policy := binding.offers["probe"]
	probeRequest, err := exec.Bind(ctx, policy.binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = driver.Submit(ctx, policy.key, policy.binding, probeRequest); err != nil {
		t.Fatal(err)
	}
	turn.decide(turn.admit(t, b.RequestID)) // stale board, cannot grant
	turn = <-judge.turns
	denial := turn.wait(t, policy.key.RequestID)
	if len(denial.Eligible) != 0 || len(denial.Findings) != 1 || denial.Findings[0].Code != "locality" {
		t.Fatal("probe still executable", denial)
	}
	turn.decide(
		turn.admit(t, b.RequestID),
		fleet.Action{Kind: fleet.Decline, Target: &denial.Version, Reason: "site-bound", Remedy: "no relocation"},
	)
	grant := (<-events).Grant
	if grant == nil || queue.placedOf(grant.ID) != grant.Placed {
		t.Fatal("command did not observe shared grant")
	}
	history, err := driver.ReadFleetHistory(ctx, b.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := store.FleetOwner(history)
	if !sameFence(owner, grant.Fleet.Use.Attempt) || owner.GrantID != grant.ID ||
		!proto.Equal(history.Request, request) {
		t.Fatal("grant and journal disagree")
	}
	target := fleetproof.Intervention{
		Occurrence:     binding.offers["loss"].key,
		InterventionID: "intervention",
		FenceID:        "fence",
		InstanceID:     "instance",
		GrantID:        owner.GrantID,
		HolderID:       owner.HolderID,
		LeaseID:        owner.LeaseID,
		AttemptID:      owner.AttemptID,
		Machine:        owner.Machine,
	}
	if _, err = session.Loss.InterruptIf(
		ctx,
		target,
		func(ProofOwnership) error { return nil },
	); !errors.Is(err, errProofDenied) ||
		loss.losses.Load() != 0 {
		t.Fatal("unrelated command grant reached loss authority", err)
	}
	reconciled, err := driver.Reconcile(ctx, o.key)
	if err != nil || !proto.Equal(reconciled, request) {
		t.Fatal("reconcile changed identity", err)
	}
	if err := driver.Submit(ctx, o.key, b, request); err == nil {
		t.Fatal("replayed command")
	}
	t.Logf(
		"synthetic boundaries: one ordinary command queue %s, Warden grant %s attempt %s matches journal; original arrival on reconciliation, no replay",
		session.QueueID,
		owner.GrantID,
		owner.AttemptID,
	)
	controller.Close()
	controller = nil
	if err := <-done; !errors.Is(err, grants.ErrClosed) {
		t.Fatal(err)
	}
	controller, err = OpenFleetCutover(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	original := o.binding
	req.Fleet = &grants.Occurrence{Binding: &original}
	req.GrantID = "another"
	resumed := controller.Commands.queueOf(1, req)
	if err = resumed.Acquire(
		ctx,
		req,
		func(grants.Event) error { return errors.New("unexpected event") },
	); !errors.Is(
		err,
		fleet.ErrStaleRuling,
	) {
		t.Fatal("unowned grant not rejected", err)
	}
	req.GrantID = grant.ID
	go func() { done <- resumed.Acquire(checkCtx, req, func(e grants.Event) error { events <- e; return nil }) }()
	select {
	case err := <-done:
		t.Fatal(err)
	case e := <-events:
		if e.Grant == nil || e.Grant.ID != grant.ID || !req.Fleet.Binding.Arrived.Equal(b.Arrived) ||
			!proto.Equal(req.Fleet.Expected, request) {
			t.Fatal("resume lost arrival or grant")
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	t.Log(
		"probe had no eligible dispatch, unrelated intervention refused, restart reattached exact grant and journaled arrival",
	)
}
