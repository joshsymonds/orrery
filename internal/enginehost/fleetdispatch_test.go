package enginehost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/testreport"
)

type dispatchPool struct {
	*fakeGatePools
	grant   grants.Grant
	request grants.Request
}

func (*dispatchPool) Ruled() bool { return true }
func (p *dispatchPool) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	p.request = req
	if err := send(grants.Event{Grant: &p.grant}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

type dispatchSite struct {
	FleetSite
	candidate fleet.Candidate
	// access is the independently derived answer Current returns; current counts the calls.
	access  ft.Access
	current int
	route   fleet.Route
}

func (s *dispatchSite) Inventory(context.Context, fleet.Binding, time.Time) (fleet.InventoryVersion, error) {
	return fleet.InventoryVersion{Routes: map[string]fleet.Candidate{"route": s.candidate}}, nil
}

func (s *dispatchSite) Current(_ context.Context, _ ft.Grant, route fleet.Route) (ft.Access, error) {
	s.current++
	s.route = route
	return s.access, nil
}

type dispatchWork struct {
	FleetWorkAuthority
	source FleetProvenance
}

func (w *dispatchWork) Resolve(context.Context, FleetInvocation) (FleetProvenance, error) {
	return w.source, nil
}
func (w *dispatchWork) Bind(_ context.Context, b fleet.Binding) (*fv.FleetRequest, error) {
	return &fv.FleetRequest{RequestId: b.RequestID}, nil
}
func (w *dispatchWork) Revalidate(_ context.Context, b fleet.Binding, r *fv.FleetRequest) error {
	if b.RequestID != r.RequestId || !slices.Equal(b.Argv, r.Argv) {
		return fleet.ErrStaleRuling
	}
	return nil
}

type dispatchClock struct{ clock.Clock }

func (dispatchClock) Now() time.Time { return time.Unix(300, 0) }

type dispatchFixture struct {
	ft.RecoverableController
	grants.FleetCompletion
	state                                        store.FleetRestore
	dispatch                                     *fleetDispatch
	work                                         FleetRun
	committed                                    ft.Committed
	files                                        map[string]string
	checks, starts, reconnects, cancels, settles int
	execution                                    ft.Execution
	proposal                                     grants.FleetSettlement
	observe                                      func(context.Context, ft.Observer) error
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	return newDispatchFixtureFor(t, "request")
}

// newDispatchFixtureFor issues the fixture's fleet ruling under requestID, so a caller whose gate binds a Warden request
// other than the default can build the ruling from that request at creation.
func newDispatchFixtureFor(t *testing.T, requestID string) *dispatchFixture {
	t.Helper()
	f := managedFence(requestID, 1, "worker")
	origin := &fv.FleetMachine{MachineId: "origin", Incarnation: "boot-a"}
	argv := []string{"work", "", "two words"}
	use := fleet.Use{
		Attempt:    f,
		DecisionID: "decision",
		Version:    fleet.RequestVersion{RequestID: f.RequestID, Revision: 1},
		Snapshot:   fleet.SnapshotRef{ID: "snapshot", Generation: 7},
		Placement:  fleet.Placement{RouteID: "route", Destination: f.Machine, HolderID: f.HolderID},
	}
	h := fleet.History{
		Request: &fv.FleetRequest{
			RequestId: f.RequestID,
			Origin:    origin,
			Argv:      argv,
			Pins:      &fv.FleetPins{Profile: "selected"},
		},
		Records: []*fv.FleetRecord{
			{
				RecordId: "board",
				Body: &fv.FleetRecord_Board{
					Board: &fv.FleetBoard{Generation: 7, RequestIds: []string{f.RequestID}},
				},
			},
			{
				RecordId: "ruling",
				Body: &fv.FleetRecord_Ruling{
					Ruling: &fv.FleetRuling{
						BoardId:         "board",
						BoardGeneration: 7,
						Decision:        fv.FleetDecision_FLEET_DECISION_GRANT,
					},
				},
			},
			{
				RecordId: f.LeaseID,
				Body: &fv.FleetRecord_Lease{
					Lease: &fv.FleetLease{
						RulingId: "ruling",
						GrantId:  f.GrantID,
						HolderId: f.HolderID,
						Machine:  f.Machine,
					},
				},
			},
			{
				RecordId: f.AttemptID,
				Body: &fv.FleetRecord_Attempt{
					Attempt: &fv.FleetAttempt{
						GrantId:  f.GrantID,
						LeaseId:  f.LeaseID,
						HolderId: f.HolderID,
						Machine:  f.Machine,
					},
				},
			},
		},
	}
	for _, record := range h.Records {
		record.RequestId = f.RequestID
		record.Recorded = timestamppb.New(commandTestTime())
	}
	dec := store.FleetDecision{
		ID:          use.DecisionID,
		Allocations: map[string]fleet.Allocation{f.LeaseID: {}},
		Batch: fleet.Batch{
			Snapshot: use.Snapshot,
			Actions:  []fleet.Action{{Kind: fleet.Admit, Placement: &use.Placement, Target: &use.Version}},
		},
	}
	x := &dispatchFixture{
		state: store.FleetRestore{Histories: []fleet.History{h}, Decisions: []store.FleetDecision{dec}},
	}
	delta := []fleet.Edit{{Path: "removed", Deleted: true}}
	material := FleetMaterial{
		StepBase: "base",
		Report:   reportPath,
		Delta:    delta,
		Source:   ft.SourceInputs{BaseCommit: "base"},
	}
	selection := fleet.Selection{CodeCommit: "code", Edits: delta}
	x.work = FleetRun{
		Reservation: grants.Reservation{
			Use:   use,
			Route: grants.Route{Runner: "owner", Classes: []string{"pc"}},
			Check: func(_ context.Context, got fleet.Use) error {
				x.checks++
				if !exactUse(got, use) {
					return fleet.ErrStaleRuling
				}
				return nil
			},
		},
		Binding: fleet.Binding{
			RequestID: f.RequestID,
			Origin:    origin,
			Argv:      argv,
			Selection: selection,
		},
		Verified: material,
		Invocation: FleetInvocation{
			Kind:     grants.KindStepGate,
			GrantID:  f.GrantID,
			Material: material,
			Argv:     argv,
			Launch:   append([]string{"env", "TOKEN=private"}, argv...),
			Limit:    time.Minute,
		},
	}
	site := &dispatchSite{
		candidate: fleet.Candidate{
			Origin:      origin,
			Destination: f.Machine,
			Route:       fleet.Route{Name: "owner", Class: "pc"},
		},
	}
	work := &dispatchWork{
		source: FleetProvenance{
			Inputs:      FleetInputs{RequestID: f.RequestID, Selection: selection},
			Restartable: true,
			Verified:    material,
		},
	}
	x.dispatch = &fleetDispatch{
		RecoverableController: x,
		ports: FleetAdapters{
			FleetInstallation: FleetInstallation{Clock: dispatchClock{}},
			Work:              work,
			Site:              site,
		},
		end:     x,
		active:  map[ft.Key]*fleetSubscription{},
		restore: func(context.Context) (store.FleetRestore, error) { return x.state, nil },
	}
	x.seal(t)
	return x
}

func (x *dispatchFixture) Execute(ctx context.Context, in ft.Execution) (ft.Report, error) {
	x.starts++
	x.execution = in
	if x.checks != 1 {
		return ft.Report{}, fleet.ErrStaleRuling
	}
	if x.observe != nil {
		if err := x.observe(ctx, in.Observe); err != nil {
			return ft.Report{}, err
		}
	}
	report := ft.Report{Fence: x.committed.Fence, Residue: true}
	return report, x.dispatch.publish(
		ctx,
		fleet.Append{
			RequestID:        report.Fence.RequestId,
			ExpectedSequence: 4,
			Records:          []*fv.FleetRecord{x.committed.Readings, x.committed.Result},
		},
		report,
	)
}
func (x *dispatchFixture) SettleFleet(_ context.Context, p grants.FleetSettlement) error {
	x.settles++
	x.proposal = p
	return nil
}
func (x *dispatchFixture) ReadReceipt(context.Context, ft.Key) (ft.Report, error) {
	return ft.Report{Fence: x.committed.Fence, Residue: true}, nil
}
func (x *dispatchFixture) Reconcile(context.Context, ft.Key, ft.Observer) (ft.Report, error) {
	x.reconnects++
	return ft.Report{Fence: x.committed.Fence, Residue: true}, nil
}
func (x *dispatchFixture) Cancel(context.Context, ft.Key) (ft.Report, error) {
	x.cancels++
	return ft.Report{Fence: x.committed.Fence, Residue: true}, nil
}
func (x *dispatchFixture) ReadResult(_ context.Context, key ft.Key) (ft.Committed, error) {
	if key != transportKey(x.work.Reservation.Use.Attempt) {
		return ft.Committed{}, fleet.ErrStaleRuling
	}
	return x.committed, nil
}

func TestFleetR9_ManagedTransport(t *testing.T) {
	t.Run("start-through-managed-ingress-and-shared-settlement", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		held := grants.Grant{
			ID:     use.Attempt.GrantID,
			Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
			Fleet:  &x.work.Reservation,
		}
		live := NewLiveRuns(nil)
		pool := &dispatchPool{fakeGatePools: &fakeGatePools{}, grant: held}
		work := x.dispatch.ports.Work
		ingress := &FleetIngress{PoolCommands: pool, Resolve: work.Resolve, Binder: work, Transport: x.dispatch}
		host := newManagedPort().host
		dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
		run := gateRun{
			Live:     live,
			Argv:     x.work.Invocation.Launch,
			Dir:      dir,
			Base:     "base",
			Limit:    time.Minute,
			Host:     host,
			Gate:     reportGateName,
			StateDir: gateShortStateDir(t),
			Name:     "session",
			Ledger:   gateLedger{now: commandTestTime},
			Run:      store.ProcessRun{Step: "session", Round: 1},
		}
		req := costLedgerRequest(grants.KindStepGate, x.work.Binding.Argv)
		req.Routes = []grants.Route{{Runner: "owner", Argv: []string{"stale-runner"}, MachineEnv: "SECRET"}}
		x.observe = func(ctx context.Context, o ft.Observer) error {
			if err := x.ReplayResult(ctx, transportKey(use.Attempt), o); err != nil {
				return err
			}
			if err := o.Pulse(ctx, x.committed.Fence, x.committed.Receipt.Readings); err != nil {
				return err
			}
			v, ok := live.Live(ctx, held.ID)
			if !ok || v.Machine != "worker" || v.Newest == "" || v.Pulse == nil ||
				v.Pulse.Signal.AttemptId != use.Attempt.AttemptID {
				return errors.New("destination progress missing")
			}
			return nil
		}
		result, err := runGrantedGate(t.Context(), ingress, req, run)
		if host.calls.Load() != 0 || len(pool.request.Routes) != 0 {
			t.Fatal("stale runner reached dispatch")
		}
		in := x.execution
		if err != nil || result.Exit != 75 || x.starts != 1 || x.checks != 1 ||
			!slices.Equal(in.Binding.Argv, x.work.Invocation.Argv) ||
			in.Route.Name != "owner" ||
			in.Grant.Board.RecordId != "board" ||
			in.Source.Gate.Report != reportPath ||
			in.Source.Gate.LimitNanos != int64(time.Minute) ||
			!in.Binding.Selection.Edits[0].Deleted ||
			!exactUse(x.proposal.Use, use) ||
			!proto.Equal(x.proposal.Result, x.committed.Result) {
			t.Fatalf("dispatch=%+v err=%v execution=%+v", result, err, in)
		}
	})
	t.Run("pinned-historical-holder-finishes-without-launch", func(t *testing.T) {
		x := newDispatchFixture(t)
		pool := &dispatchPool{fakeGatePools: &fakeGatePools{}, grant: grants.Grant{ID: "historical"}}
		host := newManagedPort().host
		host.live = true
		run := gateRun{
			Host:     host,
			Argv:     []string{"stale-runner"},
			Dir:      t.TempDir(),
			Ledger:   gateLedger{now: commandTestTime},
			StateDir: gateShortStateDir(t),
			Name:     "prior",
			Run:      store.ProcessRun{Step: "prior", Round: 1},
		}
		plan, err := planGate(run)
		if err != nil {
			t.Fatal(err)
		}
		run.work.stepHolder = plan.dir
		ingress := &FleetIngress{PoolCommands: pool, Transport: x.dispatch}
		got, err := readoptGrantedGate(
			t.Context(),
			ingress,
			costLedgerRequest(grants.KindStepGate, run.Argv),
			run,
			"historical",
		)
		if err != nil || got.Stdout != managedReport || host.calls.Load() != 0 || x.starts != 0 ||
			pool.request.GrantID != "historical" ||
			pool.request.Holder != plan.dir {
			t.Fatalf("historical claim result=%+v err=%v", got, err)
		}
	})
	t.Run("ruled-origin-only-not-fallback", func(t *testing.T) {
		x := newDispatchFixture(t)
		request := x.state.Histories[0].Request
		request.OriginOnly = true
		if _, err := x.dispatch.Run(t.Context(), x.work); !errors.Is(err, ErrFleetRoute) || x.starts != 0 {
			t.Fatal("origin-only work relocated")
		}
		request.Origin = x.work.Reservation.Use.Attempt.Machine
		site, ok := x.dispatch.ports.Site.(*dispatchSite)
		if !ok {
			t.Fatal("missing site")
		}
		site.candidate.Origin = request.Origin
		x.work.Binding.Origin = request.Origin
		if _, err := x.dispatch.Run(t.Context(), x.work); err != nil || x.starts != 1 || x.checks != 1 {
			t.Fatalf("authorized origin: %v", err)
		}
	})
	t.Run("wrong-route-and-stale-reservation", func(t *testing.T) {
		x := newDispatchFixture(t)
		bad := x.work
		bad.Reservation.Route.Runner = "other"
		if _, err := x.dispatch.Run(t.Context(), bad); !errors.Is(err, ErrFleetRoute) {
			t.Fatalf("wrong adapter: %v", err)
		}
		bad = x.work
		bad.Reservation.Use.DecisionID = "replaced"
		if _, err := x.dispatch.Run(t.Context(), bad); err == nil || x.starts+x.checks != 0 {
			t.Fatal("stale decision consumed")
		}
	})
	t.Run("pinned-readopt-reconnect-no-second-start", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		x.committed.Fence.HolderId = "replacement"
		if _, err := x.dispatch.Readopt(t.Context(), use, nil); err == nil || x.reconnects != 0 {
			t.Fatal("cross-holder readoption")
		}
		x.seal(t)
		x.dispatch.ports.Work = nil
		if _, err := x.dispatch.Readopt(
			t.Context(),
			use,
			nil,
		); err != nil || x.reconnects != 1 ||
			x.starts+x.checks != 0 {
			t.Fatalf("pinned readopt: %v", err)
		}
	})
	t.Run("canceled-observer-does-not-stop-worker", func(t *testing.T) {
		x := newDispatchFixture(t)
		attached := make(chan struct{})
		x.observe = func(ctx context.Context, _ ft.Observer) error { close(attached); <-ctx.Done(); return ctx.Err() }
		done := make(chan error, 1)
		go func() { _, err := x.dispatch.Run(t.Context(), x.work); done <- err }()
		<-attached
		x.dispatch.Close()
		if err := <-done; !errors.Is(err, context.Canceled) || x.cancels != 0 || x.proposal.Result != nil {
			t.Fatalf("observer cancellation: %v", err)
		}
	})
	t.Run("claimed-shed-and-dump", func(t *testing.T) {
		x := newDispatchFixture(t)
		claim := fleet.AttemptClaim{ID: "winner", Attempt: x.work.Reservation.Use.Attempt}
		if _, err := x.dispatch.Stop(t.Context(), claim); err == nil || x.cancels != 0 {
			t.Fatal("unclaimed stop")
		}
		attached := make(chan struct{})
		x.observe = func(ctx context.Context, _ ft.Observer) error { close(attached); <-ctx.Done(); return ctx.Err() }
		done := make(chan stopReturn, 1)
		go func() { got, err := x.dispatch.Run(t.Context(), x.work); done <- stopReturn{got, err} }()
		<-attached
		x.state.Claims = []fleet.AttemptClaim{claim}
		out, err := x.dispatch.Stop(t.Context(), claim)
		if err != nil {
			x.dispatch.Close()
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || !proto.Equal(got.committed.Result.GetResult(), out.Result) {
			t.Fatal("shed did not return the same exit to the subscriber")
		}
		if err != nil || x.cancels != 1 || len(out.Evidence) != 2 || out.Result.GetExitStatus() != 75 {
			t.Fatalf("natural exit race: %+v %v", out, err)
		}
	})
}

func TestFleetR9_GateEnvironment(t *testing.T) {
	x := newDispatchFixture(t)
	t.Run("explicit-base", func(t *testing.T) {
		in, err := managedSource(x.work.Invocation, x.work.Binding, x.work.Verified)
		if err != nil || in.Gate.StepBase != "base" || in.Gate.Report != reportPath {
			t.Fatalf("explicit base: %+v %v", in, err)
		}
	})
	t.Run("missing-base-with-origin-main", func(t *testing.T) {
		inv, m := x.work.Invocation, x.work.Verified
		inv.Kind, inv.Material.StepBase, m.StepBase = grants.KindNodeCheck, "", ""
		in, err := managedSource(inv, x.work.Binding, m)
		if err != nil || in.Gate.StepBase != "" || in.BaseCommit != "base" {
			t.Fatalf("missing base: %+v %v", in, err)
		}
	})
	t.Run("release-postcondition-proof", func(t *testing.T) {
		inv, m := x.work.Invocation, x.work.Verified
		inv.Kind, inv.Material.StepBase, m.StepBase = grants.KindNodeCheck, "", ""
		inv.Revision = "code"
		inv.Argv = []string{"work", "two words"}
		binding := x.work.Binding
		binding.Argv = inv.Argv
		step := store.EpicReleaseStep{
			Kind:   releasestep.KindCommand,
			Step:   "portable build",
			Params: releasestep.Params{Check: []string{"verify"}, Run: inv.Argv},
		}
		inv.Release = &step
		inv.Launch = releasestep.Argv(step.Kind, step.Params, inv.Revision, "")
		if _, err := managedSource(inv, binding, m); err == nil {
			t.Fatal("wrapper alone conferred authority")
		}
		m.Release = &store.ReleaseProof{Position: 1, Step: step.Step}
		in, err := managedSource(inv, binding, m)
		if err != nil || !slices.Equal(in.Gate.ReleaseCheck, step.Params.Check) {
			t.Fatalf("missing postcondition: %v", err)
		}
		inv.Launch = inv.Argv
		if _, err = managedSource(inv, binding, m); err == nil {
			t.Fatal("stripped postcondition accepted")
		}
	})
}

// remoteOnlyCaptureRun seeds a captured run of captureTestEpic, a Change whose checks restrict its placement to remote
// machines, and runs it through the managed port p with the local runner, as managedCapture does. It returns the stored
// capture.
func remoteOnlyCaptureRun(t *testing.T, p *managedPort) store.Capture {
	t.Helper()
	repo, rev := captureTestRepo(t)
	st := captureTestStore{Store: epicTestStore(t)}
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: captureTestEpic, Repository: repo, Base: rev, Title: "Remote verification", Intent: "Synthetic intent.",
		Care: "serious", Phase: "accepted", Checks: "verify\nplacement: remote-only\ncheck",
		Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("store CreateEpic: %v", err)
	}
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: "brief-1", Epic: captureTestEpic, Item: "R1", Revision: rev, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, State: store.RunWaiting,
		Spec: evidence.Item{Capture: []string{"/bin/sh", "-c", "true"}, Limit: 40}, Created: created,
	}); err != nil {
		t.Fatalf("AddEvidenceRun: %v", err)
	}
	rig := captureTestNewRig(t, st, "")
	c := rig.captures(t)
	c.captures.pools = p.ingress
	c.captures.now = commandTestTime
	c.now = commandTestTime
	c.hosts = hostexec.Map{"": p.host}
	var row store.Capture
	p.judge(t, func() error {
		var err error
		row, err = c.Capture(
			t.Context(),
			captureTestStep,
			CaptureArgs{Commit: rev, Argv: []string{"/bin/true"}, Briefs: []string{"brief-1"}, Runner: "local"},
		)
		c.drives.Wait()
		return err
	}, 0)
	return captureTestStored(t, st, row.ID)
}

// managedRemoteStart runs the granted gate of a remote-only Change through the managed ingress with the reservation of
// held, as TestFleetR9_ManagedTransport does, but with the Change's placement read at dispatch. It returns the gate's
// result, the host the gate would run its local runner on, and the dispatch error.
func managedRemoteStart(t *testing.T, x *dispatchFixture, held grants.Grant) (gateResult, *managedHost, error) {
	t.Helper()
	st := epicTestStore(t)
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.ChangeRow{
		ID: placeEpic, Repository: t.TempDir(), Title: "Remote", Intent: "Exercise placement",
		Care: "serious", Phase: "accepted", Checks: "placement: remote-only\ncheck",
		Created: created, Changed: created,
	}); err != nil {
		t.Fatal(err)
	}
	use := x.work.Reservation.Use
	live := NewLiveRuns(nil)
	pool := &dispatchPool{fakeGatePools: &fakeGatePools{}, grant: held}
	work := x.dispatch.ports.Work
	ingress := &FleetIngress{PoolCommands: pool, Resolve: work.Resolve, Binder: work, Transport: x.dispatch}
	host := newManagedPort().host
	dir := reportWorkspace(t, reportProject(reportGateName, testreport.FormatGoTestJSON, reportPath))
	run := gateRun{
		placement: st,
		Live:      live,
		Argv:      x.work.Invocation.Launch,
		Dir:       dir,
		Base:      "base",
		Limit:     time.Minute,
		Host:      host,
		Gate:      reportGateName,
		StateDir:  gateShortStateDir(t),
		Name:      "session",
		Ledger:    gateLedger{now: commandTestTime},
		Run:       store.ProcessRun{Step: "session", Round: 1},
	}
	req := costLedgerRequest(grants.KindStepGate, x.work.Binding.Argv)
	req.Epic = placeEpic
	req.Routes = []grants.Route{{Runner: "owner", Argv: []string{"stale-runner"}, MachineEnv: "SECRET"}}
	x.observe = func(ctx context.Context, o ft.Observer) error {
		if err := x.ReplayResult(ctx, transportKey(use.Attempt), o); err != nil {
			return err
		}
		if err := o.Pulse(ctx, x.committed.Fence, x.committed.Receipt.Readings); err != nil {
			return err
		}
		v, ok := live.Live(ctx, held.ID)
		if !ok || v.Machine != "worker" || v.Newest == "" || v.Pulse == nil ||
			v.Pulse.Signal.AttemptId != use.Attempt.AttemptID {
			return errors.New("destination progress missing")
		}
		return nil
	}
	result, err := runGrantedGate(t.Context(), ingress, req, run)
	return result, host, err
}

// TestFleetR9_RemoteOnlyTransport checks a remote-only Change through the managed ingress and the placed gate. Work the
// binding makes origin-only cannot run on a remote machine, so its remote grant is refused before any launch. A grant on
// the requesting host is refused by the destination check, and a grant on a remote machine with its runner is accepted
// on the route it was ruled on. A remote-only request whose routes name no machine runner is refused at restriction.
func TestFleetR9_RemoteOnlyTransport(t *testing.T) {
	t.Run("origin-only work refuses a remote grant", func(t *testing.T) {
		p := newManagedPort()
		p.remote = true
		got := remoteOnlyCaptureRun(t, p)
		p.counts(t, 0, 0)
		if got.NotCaptured == "" || !strings.Contains(got.NotCaptured, ErrFleetRoute.Error()) {
			t.Fatalf("origin-only work was not refused as incompatible: %+v", got)
		}
	})
	t.Run("same-machine grant is refused", func(t *testing.T) {
		p := newManagedPort()
		got := remoteOnlyCaptureRun(t, p)
		p.counts(t, 0, 0)
		if !strings.Contains(got.NotCaptured, "remote-only") {
			t.Fatalf("same-machine grant was not refused by the destination check: %+v", got)
		}
	})
	t.Run("remote grant from the ruling is accepted", func(t *testing.T) {
		c := gateCourse{req: grants.Request{Host: placeHostName, RemoteOnly: true, Routes: wantRoutes()}}
		run, err := c.place(grants.Grant{Placed: grants.Candidate{
			Machine: "fixed-box", Runner: "alpha", Address: "fixed-box.example", Class: "alpha-class",
		}})
		if err != nil || len(run.Argv) == 0 {
			t.Fatalf("remote grant refused: %v %+v", err, run)
		}
	})
	t.Run("absent machine runner is refused", func(t *testing.T) {
		st := epicTestStore(t)
		if err := st.CreateEpic(t.Context(), store.ChangeRow{
			ID: placeEpic, Repository: t.TempDir(), Title: "Remote", Intent: "Exercise placement",
			Care: "serious", Phase: "accepted", Checks: "placement: remote-only\ncheck",
			Created: time.Unix(1700000000, 0), Changed: time.Unix(1700000000, 0),
		}); err != nil {
			t.Fatal(err)
		}
		run := gateRun{placement: st, Host: hostexec.NewLocal()}
		req := grants.Request{Epic: placeEpic, Kind: grants.KindCapture, Command: placeGateArgv()}
		err := run.restrictPlacement(t.Context(), nil, &req)
		if err == nil || !strings.Contains(err.Error(), "no machine runner") {
			t.Fatalf("absent runner not refused: %v %+v", err, req)
		}
	})
	t.Run("managed grant without a public address starts once", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		held := grants.Grant{
			ID:     use.Attempt.GrantID,
			Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
			Fleet:  &x.work.Reservation,
		}
		result, host, err := managedRemoteStart(t, x, held)
		in := x.execution
		if host.calls.Load() != 0 || err != nil || result.Exit != 75 || x.starts != 1 || x.checks != 1 ||
			!slices.Equal(in.Binding.Argv, x.work.Invocation.Argv) ||
			in.Route.Name != "owner" ||
			!exactUse(x.proposal.Use, use) ||
			!proto.Equal(x.proposal.Result, x.committed.Result) {
			t.Fatalf("dispatch=%+v err=%v starts=%d checks=%d execution=%+v", result, err, x.starts, x.checks, in)
		}
	})
	refused := []struct {
		name  string
		alter func(t *testing.T, x *dispatchFixture, held *grants.Grant)
		// want names the refusal the case must hit, when the case's own check is the one that refuses it.
		want string
	}{
		// The lease, attempt, site, reservation and inputs all name the origin as the requesting host, so the grant,
		// lease and adapter checks pass and only checkManagedDestination refuses the same-machine grant before launch.
		{"same-machine grant", func(t *testing.T, x *dispatchFixture, held *grants.Grant) {
			t.Helper()
			origin := &fv.FleetMachine{MachineId: "origin", Incarnation: "boot-a"}
			for _, r := range x.state.Histories[0].Records {
				if l := r.GetLease(); l != nil {
					l.Machine = origin
				}
				if a := r.GetAttempt(); a != nil {
					a.Machine = origin
				}
			}
			for _, a := range x.state.Decisions[0].Batch.Actions {
				if a.Placement != nil {
					a.Placement.Destination = origin
				}
			}
			x.work.Reservation.Use.Attempt.Machine = origin
			x.work.Reservation.Use.Placement.Destination = origin
			site, ok := x.dispatch.ports.Site.(*dispatchSite)
			if !ok {
				t.Fatal("missing site")
			}
			site.candidate.Destination = origin
			work, ok := x.dispatch.ports.Work.(*dispatchWork)
			if !ok {
				t.Fatal("missing work")
			}
			work.source.Inputs.Origin = origin
			// The reservation now holds the altered use, so its exact-use check must judge that use.
			use := x.work.Reservation.Use
			x.work.Reservation.Check = func(_ context.Context, got fleet.Use) error {
				x.checks++
				if !exactUse(got, use) {
					return fleet.ErrStaleRuling
				}
				return nil
			}
			held.Placed.Machine = "origin"
		}, "cannot run on its origin"},
		{"substituted destination", func(_ *testing.T, _ *dispatchFixture, held *grants.Grant) {
			held.Placed.Machine = "other"
		}, ""},
		{"substituted adapter", func(_ *testing.T, _ *dispatchFixture, held *grants.Grant) {
			held.Placed.Runner = "other"
		}, ""},
		{"missing route", func(_ *testing.T, x *dispatchFixture, _ *grants.Grant) {
			x.work.Reservation.Route = grants.Route{Runner: "owner", Argv: []string{"/exact/adapter"}}
		}, ""},
	}
	for _, tc := range refused {
		t.Run(tc.name+" starts nothing", func(t *testing.T) {
			x := newDispatchFixture(t)
			held := grants.Grant{
				ID:     x.work.Reservation.Use.Attempt.GrantID,
				Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
				Fleet:  &x.work.Reservation,
			}
			tc.alter(t, x, &held)
			_, host, err := managedRemoteStart(t, x, held)
			refusedElsewhere := tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))
			if err == nil || host.calls.Load() != 0 || x.starts != 0 || refusedElsewhere {
				t.Fatalf("refused grant ran or was refused elsewhere: err=%v want=%q local=%d starts=%d",
					err, tc.want, host.calls.Load(), x.starts)
			}
		})
	}
	t.Run("restart reattaches without a second start or local run", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		held := grants.Grant{
			ID:     use.Attempt.GrantID,
			Placed: grants.Candidate{Machine: "worker", Runner: "owner", Class: "pc"},
			Fleet:  &x.work.Reservation,
		}
		result, host, err := managedRemoteStart(t, x, held)
		if err != nil || result.Exit != 75 || host.calls.Load() != 0 || x.starts != 1 || x.settles != 1 {
			t.Fatalf("remote start: %v exit=%d local=%d starts=%d settles=%d",
				err, result.Exit, host.calls.Load(), x.starts, x.settles)
		}
		// A restart reattaches to the attempt: it reconnects, starts nothing, runs nothing locally, and does not settle
		// again, so the result the attempt already settled is the one it returns.
		x.dispatch.ports.Work = nil
		committed, err := x.dispatch.Readopt(t.Context(), use, nil)
		if err != nil || x.reconnects != 1 || x.starts != 1 || host.calls.Load() != 0 || x.settles != 1 ||
			!proto.Equal(committed.Result, x.committed.Result) {
			t.Fatalf("restart: %v reconnects=%d starts=%d local=%d settles=%d", err, x.reconnects, x.starts,
				host.calls.Load(), x.settles)
		}
	})
	t.Run("failed start reoffers once and the same attempt is never placed again", func(t *testing.T) {
		x := newDispatchFixture(t)
		use := x.work.Reservation.Use
		var retries []FleetRetry
		c := &gateCourse{
			req: grants.Request{
				Epic:  placeEpic,
				Kind:  grants.KindStepGate,
				Fleet: &grants.Occurrence{Binding: &x.work.Binding},
			},
			ingress: &FleetIngress{Reoffer: func(_ context.Context, r FleetRetry) (fleet.AttemptFence, error) {
				retries = append(retries, r)
				return r.Attempt, nil
			}},
			reservation: &x.work.Reservation,
		}
		result := &gateResult{}
		requeued, err := c.afterAttempt(t.Context(), result, errors.Join(errFleetStart, errors.New("holder absent")))
		if err != nil || !requeued || len(retries) != 1 || x.starts != 0 || x.checks != 0 || x.settles != 0 {
			t.Fatalf("reoffer: requeued=%v err=%v retries=%d starts=%d checks=%d settles=%d",
				requeued, err, len(retries), x.starts, x.checks, x.settles)
		}
		if r := retries[0]; r.RequestID != x.work.Binding.RequestID || r.GrantID != use.Attempt.GrantID ||
			r.Cause != "failed start" || !sameFence(r.Attempt, use.Attempt) {
			t.Fatalf("reoffer named the wrong attempt: %+v", r)
		}
		if c.reservation != nil || c.req.GrantID != "" || c.req.Fleet.Previous == nil ||
			c.req.Fleet.Previous.AttemptID != use.Attempt.AttemptID {
			t.Fatalf("reoffered attempt not retired: reservation=%v grant=%q previous=%+v",
				c.reservation, c.req.GrantID, c.req.Fleet.Previous)
		}
		// The retired attempt cannot be accepted again, so the failed start cannot launch a second time.
		held := grants.Grant{ID: use.Attempt.GrantID, Fleet: &x.work.Reservation}
		if err := c.accept(held, ""); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatalf("retired attempt placed again: %v", err)
		}
		// Only a failure that is not a start failure is passed through without a reoffer.
		plain := &gateCourse{req: c.req, ingress: c.ingress}
		if requeued, err := plain.afterAttempt(
			t.Context(),
			result,
			errors.New("launch refused"),
		); requeued ||
			err == nil ||
			len(retries) != 1 {
			t.Fatalf("non-start failure reoffered: requeued=%v err=%v retries=%d", requeued, err, len(retries))
		}
	})
}
