package enginehost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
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
}

func (s *dispatchSite) Inventory(context.Context, fleet.Binding, time.Time) (fleet.InventoryVersion, error) {
	return fleet.InventoryVersion{Routes: map[string]fleet.Candidate{"route": s.candidate}}, nil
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
	state                               store.FleetRestore
	dispatch                            *fleetDispatch
	work                                FleetRun
	committed                           ft.Committed
	files                               map[string]string
	checks, starts, reconnects, cancels int
	execution                           ft.Execution
	proposal                            grants.FleetSettlement
	observe                             func(context.Context, ft.Observer) error
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	f := managedFence("request", 1, "worker")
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
