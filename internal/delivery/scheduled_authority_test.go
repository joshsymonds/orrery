package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

func (f *captureFixture) reserveBuilder(ctx context.Context) error {
	snap, err := f.ledger.Active(ctx)
	if err != nil {
		return err
	}
	return f.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Host:     "builder",
		Revision: snap.Hosts[0].Owner.Revision,
		Message:  "reserve",
		Action:   "reserve",
		Until:    f.now().Add(3 * time.Hour),
	})
}

func TestReservationDuringTransfer(t *testing.T) {
	t.Run("before pack", func(t *testing.T) { checkReservedTransfer(t, false, false) })
	t.Run("after staging", func(t *testing.T) { checkReservedTransfer(t, true, false) })
}

func TestProjectExclusionDuringTransfer(t *testing.T) {
	t.Run("before pack", func(t *testing.T) { checkReservedTransfer(t, false, true) })
	t.Run("after staging", func(t *testing.T) { checkReservedTransfer(t, true, true) })
}

func checkReservedTransfer(t *testing.T, afterStage, exclude bool) {
	t.Helper()
	f := newCaptureFixture(t)
	var reserved, staged, released atomic.Bool
	var project string
	restrict := func(ctx context.Context) error {
		if !exclude {
			return f.reserveBuilder(ctx)
		}
		snap, err := f.ledger.Active(ctx)
		if err != nil {
			return err
		}
		return f.ledger.ApplyPolicy(
			ctx,
			fleet.PolicyChange{
				Host:     "builder",
				Revision: snap.Hosts[0].Owner.Revision,
				Message:  "deny",
				Action:   "exclude",
				Project:  project,
			},
		)
	}
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == stageCommand {
			staged.Store(true)
		}
		if q.Operation == reserveCommand && staged.Load() == afterStage && reserved.CompareAndSwap(false, true) {
			if err := restrict(ctx); err != nil {
				t.Error(err)
				return nil, err
			}
		}
		if q.Operation == cleanCommand && !afterStage && !released.Load() &&
			exists(filepath.Join(root, "delivery", "commands", q.Execution, "work"), packFile) {
			t.Error("source pack reached reserved host")
		}
		if q.Operation == probeCommand && !released.Load() {
			t.Error("probe sent during reservation")
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	project = projectOf(f.state(t).Environment)
	f.planning(t)
	if _, err := f.capture(
		t.Context(),
		f.Controller,
		engineer,
		"transfer",
		&v1.Capture{Host: "builder", Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}},
	); err != nil {
		t.Fatal(err)
	}
	s := f.advanceUntil(t, nil, func(s *state) bool {
		a := s.attempt("transfer")
		snap, err := f.ledger.Active(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return a.Ended != 0 ||
			reserved.Load() && len(snap.Queue) == 1 && snap.Queue[0].Request.ID == a.Execution && len(snap.Live) == 0
	})
	a := s.attempt("transfer")
	if !reserved.Load() || staged.Load() != afterStage || a.Placement.Launches != 0 || a.Ended != 0 || a.Started != 0 {
		t.Fatal("reserved", reserved.Load(), "staged", staged.Load(), s.attempt("transfer"))
	}
	snap, err := f.ledger.Active(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	released.Store(true)
	change := fleet.PolicyChange{
		Host:     "builder",
		Revision: snap.Hosts[0].Owner.Revision,
		Message:  "release",
		Action:   "cancel",
	}
	if exclude {
		change.Action = "unexclude"
		change.Project = project
	}
	if err = f.ledger.ApplyPolicy(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	f.wakeFleet()
	s = f.advanceUntil(t, nil, func(s *state) bool {
		a := s.attempt("transfer")
		return a.Ended != 0 && a.Placement.Cleaned
	})
	if a = s.attempt("transfer"); a.Status.Phase != passed || a.Placement.Launches != 1 || !staged.Load() {
		t.Fatal(a)
	}
}

// The first read missed the launch. The second, immediately before cancellation,
// sees the worker's durable acknowledgment.
func TestReservationFindsAcknowledgedSpool(t *testing.T) {
	f := newCaptureFixture(t)
	var canceled atomic.Bool
	var reads atomic.Int32
	var launch atomic.Int64
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == reserveCommand {
			answer := &wire.CommandAnswer{Staged: true, Fence: 1, Acknowledged: launch.Load()}
			if reads.Add(1) == 1 {
				// Before the stale answer reaches the controller, the worker
				// accepts an earlier probe and the owner reserves its host.
				launch.Store(f.now().UnixMilli())
				return answer, f.reserveBuilder(ctx)
			}
			return answer, nil
		}
		if q.Operation == withdrawCommand {
			canceled.Store(true)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	dir, o, fl, target, _ := f.authorityFlight(t)
	if err := markOnce(dir, "dispatch"); err != nil {
		t.Fatal(err)
	}
	r, err := f.beforeProbe(ctx, dir, o.workerAttempt(fl), target, fl)
	if reads.Load() != 2 || fl.Reservation.Phase != fleet.Running {
		t.Fatal(reads.Load(), fl.Reservation, err)
	}
	if err != nil || r != nil || canceled.Load() || fl.Launch == "" {
		t.Fatal("cancel", canceled.Load(), "launch", fl.Launch, r, err)
	}
}

func (f *captureFixture) authorityFlight(t *testing.T) (string, *order, *flight, commandTarget, fleet.Snapshot) {
	t.Helper()
	ctx := t.Context()
	q := &v1.Capture{Argv: []string{"true"}, Schedule: &v1.Schedule{Cpus: 1, MemoryMib: 512}}
	if _, err := f.capture(ctx, f.Controller, engineer, "run", q); err != nil {
		t.Fatal(err)
	}
	if err := f.advance(ctx, f.state(t)); err != nil {
		t.Fatal(err)
	}
	return grantAuthorityFlight(t, f.Controller, f.spool(f.state(t).attempt("run")))
}

func grantAuthorityFlight(
	t *testing.T,
	f *Controller,
	dir string,
) (string, *order, *flight, commandTarget, fleet.Snapshot) {
	t.Helper()
	ctx := t.Context()
	snap, err := f.ledger.Active(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.syncGrants(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err = f.observeHost(ctx, "builder"); err != nil {
		t.Fatal(err)
	}
	round, err := f.ledger.Schedule(ctx)
	if err != nil || len(round.Admitted) != 1 {
		t.Fatal(round, err)
	}
	o, err := readRecord[order](dir, orderFile)
	if err != nil {
		t.Fatal(err)
	}
	fl, err := f.launchFlight(ctx, dir, o, nil, round.Admitted[0])
	if err != nil || fl == nil {
		t.Fatal(fl, err)
	}
	target, err := f.target("builder")
	if err != nil {
		t.Fatal(err)
	}
	return dir, o, fl, target, snap
}

// Simulate recovery after the Shipper lost authority. The active Design
// alone cannot authorize the staged delivery.
func TestStagedDeliveryLosesAuthority(t *testing.T) {
	t.Run("recovery", func(t *testing.T) { checkStagedDeliveryRevocation(t, false) })
	t.Run("during sample", func(t *testing.T) { checkStagedDeliveryRevocation(t, true) })
}

func checkStagedDeliveryRevocation(t *testing.T, duringSample bool) {
	t.Helper()
	f := newCaptureFixture(t)
	var canceled atomic.Bool
	var revoke atomic.Pointer[state]
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == sampleCommand && q.Directory != identityOnly {
			if s := revoke.Swap(nil); s != nil {
				if err := f.save(ctx, s); err != nil {
					return nil, err
				}
			}
		}
		if q.Operation == withdrawCommand {
			canceled.Store(true)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	dir, o, fl, target, _ := f.authorityFlight(t)
	s := f.state(t)
	s.attempt("run").Origin = deliveryCommand
	o.Origin = deliveryCommand
	if err := persist(filepath.Join(dir, orderFile), o); err != nil {
		t.Fatal(err)
	}
	if !duringSample {
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if duringSample {
		revoke.Store(s)
	}
	r, err := f.beforeProbe(ctx, dir, a, target, fl)
	if err != nil || r == nil || r.Acknowledged != 0 || !canceled.Load() {
		t.Fatal("canceled", canceled.Load(), r, err)
	}
}

func TestReservationAfterProbeCheck(t *testing.T) {
	f := newCaptureFixture(t)
	var probes atomic.Int32
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == probeCommand {
			probes.Add(1)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	dir, o, fl, target, snap := f.authorityFlight(t)
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if r, err := f.beforeProbe(ctx, dir, a, target, fl); err != nil || r != nil {
		t.Fatal(r, err)
	}
	change := fleet.PolicyChange{
		Host:     "builder",
		Revision: snap.Hosts[0].Owner.Revision,
		Message:  "reserve",
		Action:   "reserve",
		Until:    f.now().Add(3 * time.Hour),
	}
	if err := f.ledger.ApplyPolicy(ctx, change); err != nil {
		t.Fatal(err)
	}
	r, err := f.sendScheduled(ctx, dir, a, target, fl)
	if err != nil || r == nil || r.Replace != replaceNever || r.Acknowledged != 0 {
		t.Fatal(r, err)
	}
	if probes.Load() != 0 {
		t.Fatal("probe sent during reservation")
	}
}

func TestPrivateConsentAfterProbeCheck(t *testing.T) {
	t.Run("scheduling", func(t *testing.T) { checkProbeConsent(t, false) })
	t.Run("binding host", func(t *testing.T) { checkProbeConsent(t, true) })
}

func checkProbeConsent(t *testing.T, removeHost bool) {
	t.Helper()
	f := newCaptureFixture(t)
	var probes atomic.Int32
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == probeCommand {
			probes.Add(1)
			return &wire.CommandAnswer{Fence: q.Request.Attempt.Placement.Fence}, nil
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	approve := func(s *state, bindings, scheduling bool) {
		recipe := s.Environment.Recipe
		recipe.BindingHosts = nil
		if bindings {
			recipe.BindingHosts = []string{"builder"}
		}
		recipe.Scheduling.Hosts[0].Bindings = scheduling
		recipe.Export = []string{"EXAMPLE_VALUE"}
		recipe.Bindings = map[string]string{"EXAMPLE_VALUE": "first"}
		if err := f.configure(ctx, s, recipe, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.save(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	approve(f.state(t), true, true)
	dir, o, fl, target, _ := f.authorityFlight(t)
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if r, err := f.beforeProbe(ctx, dir, a, target, fl); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if j.Profile.Values["EXAMPLE_VALUE"] != "first" {
		t.Fatal("expected a private binding in the staged job")
	}
	// Publication precedes the probe, but the fleet has not refreshed its trust.
	approve(f.state(t), !removeHost, removeHost)
	if err := f.ledger.CheckStart(ctx, fl.Reservation.Ticket); err != nil {
		t.Fatal("expected stale ledger permission", err)
	}
	r, err := f.sendScheduled(ctx, dir, a, target, fl)
	if probes.Load() != 0 || err != nil || r == nil || r.Acknowledged != 0 ||
		!strings.Contains(r.Limit, "private bindings") {
		t.Fatal("probes", probes.Load(), r, err)
	}
	if pending := schedulerSnapshot(t, f.Controller).Hosts[0].Owner.Probes; len(pending) != 0 {
		t.Fatal("committed probe after revocation", pending)
	}
}

func stageJointDelivery(t *testing.T, earlyAdoption bool) (*yard, *order, *flight) {
	t.Helper()
	y := newYard(t)
	ctx := t.Context()
	y.policy = nil
	y.agree()
	for _, id := range []string{"list", "notes"} {
		y.design(id, y.commit(y.base, map[string]string{id: "new " + id}), intended(publicationRequired))
		y.edit(id, func(s *state) {
			recipe := &v1.ProjectRecipe{
				Activate:   hostTools,
				Scheduling: &v1.SchedulingPolicy{Hosts: []*v1.HostGrant{{Host: "builder"}}},
			}
			if err := y.configure(ctx, s, recipe, ""); err != nil {
				t.Fatal(err)
			}
		})
		grant := &v1.ShippingInstruction{Mandate: true, Text: "Deliver this change."}
		if id == "notes" {
			grant.Until = y.now().Add(time.Hour).UnixMilli()
		}
		y.tell(id, "deliver-"+id, grant)
		y.deliveryStep(
			id,
			"members",
			`{"audience":{"source":"observed","members":[{"target":"service:app","state":"AUDIENCE_STATE_REQUIRED"}]}}`,
		)
	}
	y.settle()
	y.wantStates("active list notes")
	id := y.lane().Batches[0].Id
	y.settle()
	nodes := fleettest.StartHosts(t, fleettest.Options{RunCommand: idleNode}, "builder")
	steps := enginehost.NewSteps(enginehost.StepsConfig{Host: y.host, Hosts: nodes.Hosts})
	y.steps = steps
	host := &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192}
	if err := y.changeFleet(
		ctx,
		&v1.FleetRequest{OperationId: "enroll", Action: &v1.FleetRequest_Enroll{Enroll: host}},
	); err != nil {
		t.Fatal(err)
	}
	const write = `{"capture":{"argv":["true"],"schedule":{"cpus":1,"memoryMib":128,"quiet":true}}}`
	a := y.deliveryStep(id, "write", write).Attempt
	if len(a.DeliveryMandates) != 2 {
		t.Fatal(a)
	}
	y.pass(id)
	dir, o, fl, target, _ := grantAuthorityFlight(t, y.Controller, y.spool(a))
	if earlyAdoption {
		// Replay the interval after LaunchFor committed but before track
		// replaced the reserved flight on disk. Only the ledger knows the start.
		reserved := *fl
		reserved.Reservation.Phase = fleet.Reserved
		reserved.Reservation.LaunchedAt = time.Time{}
		if err := persist(filepath.Join(dir, flightFile), &reserved); err != nil {
			t.Fatal(err)
		}
		y.pass(id)
		if err := y.track(dir, fl, fl.Reservation); err != nil {
			t.Fatal(err)
		}
	}
	if wanted, err := y.Controller.wanted(ctx, o); err != nil || !wanted {
		t.Fatal("joint mandate not live", err)
	}
	j := &job{
		Root:       y.root,
		RootID:     fl.Target.Root,
		Attempt:    o.workerAttempt(fl),
		Source:     &o.Source,
		Argv:       o.Argv,
		Disposable: true,
	}
	if r, failure := y.stageRemote(ctx, dir, j, target); failure != nil || r != nil {
		t.Fatal(r, failure)
	}
	return y, o, fl
}

func TestAdoptedShipperProjectExclusion(t *testing.T) {
	t.Run("active", func(t *testing.T) { checkAdoptedExclusion(t, false, false) })
	t.Run("before track", func(t *testing.T) { checkAdoptedExclusion(t, true, false) })
	t.Run("mandate expired", func(t *testing.T) { checkAdoptedExclusion(t, false, true) })
}

func checkAdoptedExclusion(t *testing.T, earlyAdoption, expired bool) {
	t.Helper()
	y, o, fl := stageJointDelivery(t, earlyAdoption)
	ctx := t.Context()
	if !earlyAdoption {
		y.pass(o.Design)
	}
	a := y.state(o.Design).attempt(o.Attempt)
	if a.Host != "builder" || a.Started == 0 || a.Placement.Launches != 0 ||
		a.Placement.Fence != fl.Reservation.Ticket.Fence || a.Placement.Host != a.Host {
		t.Fatal("expected adopted host before acknowledgment", a)
	}
	snap := schedulerSnapshot(t, y.Controller)
	if err := y.ledger.ApplyPolicy(ctx, fleet.PolicyChange{
		Host: a.Host, Revision: snap.Hosts[0].Owner.Revision, Message: "exclude",
		Action: "exclude", Project: o.Request.Project,
	}); err != nil {
		t.Fatal(err)
	}
	if expired {
		y.skew += 2 * time.Hour
		y.ledger = fleet.New(ledgerStorage{y.db}, fleet.DefaultPolicy(), y.Controller.now)
	}
	if err := y.drive(ctx, fl.Reservation, nil); err != nil {
		t.Fatal(err)
	}
	r, err := readReceipt(y.spool(a))
	if err != nil || r.Acknowledged != 0 || r.Fence != fl.Reservation.Ticket.Fence {
		t.Fatal(r, err)
	}
	y.pass(o.Design)
	next := y.state(o.Design).attempt(o.Attempt)
	if expired {
		if r.Replace != "" || !strings.HasPrefix(r.Limit, "delivery authority withdrawn") || next.Ended == 0 {
			t.Fatal("replanned without mandate", r, next)
		}
		return
	}
	if r.Replace != replaceNever || !strings.Contains(r.Limit, "owner excluded project "+o.Request.Project) ||
		next.Ended != 0 || next.Started != 0 || next.Execution == a.Execution || next.Placement.Launches != 0 {
		t.Fatal("expected replacement after exclusion", r, next)
	}
	y.pass(o.Design)
	snap = schedulerSnapshot(t, y.Controller)
	if len(snap.Queue) != 1 || snap.Queue[0].Request.ID != next.Execution || len(snap.Live) != 0 {
		t.Fatal("replacement not queued", snap)
	}
}

func TestJointStagedMandateRecovery(t *testing.T) {
	y, o, fl := stageJointDelivery(t, false)
	ctx := t.Context()
	id, dir, steps := o.Design, y.flightDir(o.Request.ID), y.steps
	y.skew += 2 * time.Hour
	y.restart(nil)
	y.ledger = fleet.New(ledgerStorage{y.db}, fleet.DefaultPolicy(), y.Controller.now)
	y.steps = steps
	if wanted, err := y.Controller.wanted(ctx, o); err != nil || wanted {
		t.Fatal("expired mandate still live", err)
	}
	if err := y.drive(ctx, fl.Reservation, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := y.ledger.Active(ctx)
	if err != nil || len(snap.Live) != 0 || snap.Totals.Launches != 0 || !exists(dir, receiptFile) {
		t.Fatal(snap, err)
	}
	y.pass(id)
	if a := y.state(id).attempt("write"); a.Ended == 0 || !a.Placement.Cleaned || a.Placement.Launches != 0 {
		t.Fatal(a)
	}
	next := o.Request
	next.ID = "next"
	next.Submitted = time.Time{}
	if err = y.ledger.Enqueue(ctx, next); err != nil {
		t.Fatal(err)
	}
	round, err := y.ledger.Schedule(ctx)
	if err != nil || len(round.Admitted) != 1 || round.Admitted[0].Request.ID != next.ID {
		t.Fatal(round, err)
	}
}

func TestReservationUnconfirmedProbe(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	ctx := t.Context()
	_, _, fl, _, _ := f.authorityFlight(t)
	if err := f.ledger.BeginProbe(ctx, fl.Reservation.Ticket); err != nil {
		t.Fatal(err)
	}
	f.Scheduler = scriptedScheduling(bookBuilder)
	reply, err := f.schedulerTurn(ctx, "reserve", "Give me builder for three hours", "[]")
	if err != nil || !strings.Contains(reply, "not reserved") || !strings.Contains(reply, "builder") ||
		!schedulerSnapshot(t, f.Controller).PolicyDeadline.IsZero() {
		t.Fatal("unconfirmed worker start", reply, err)
	}
}

func TestFirstApprovalAfterProbeCheck(t *testing.T) {
	t.Run("approval first", func(t *testing.T) { checkFirstApproval(t, false, false) })
	t.Run("probe first", func(t *testing.T) { checkFirstApproval(t, true, false) })
	t.Run("probe without profile", func(t *testing.T) { checkFirstApproval(t, true, true) })
}

func checkFirstApproval(t *testing.T, committed, missing bool) {
	t.Helper()
	f := newCaptureFixture(t)
	var probes atomic.Int32
	run := func(ctx context.Context, root, scope string, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		if q.Operation == probeCommand {
			probes.Add(1)
		}
		return idleNode(ctx, root, scope, q)
	}
	f.scheduledHost(t, fleettest.Options{RunCommand: run}, &v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192})
	ctx := t.Context()
	fresh := t.TempDir()
	f.shell(t, "git clone -q . "+fresh+"; cd "+fresh+"; touch flake.nix flake.lock; git add .; "+commit)
	got, err := f.runCommand(ctx, "actor", f.host, fresh, &v1.RunCommandRequest{
		OperationId: "ordinary",
		Host:        "builder",
		Argv:        []string{"true"},
		Schedule:    &v1.Schedule{Cpus: 1, MemoryMib: 512},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir, o, fl, target, _ := grantAuthorityFlight(t, f.Controller, f.flightDir(got.Execution))
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if r, err := f.beforeProbe(ctx, dir, a, target, fl); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if committed {
		if err := f.ledger.BeginProbe(ctx, fl.Reservation.Ticket); err != nil {
			t.Fatal(err)
		}
	}
	s := f.state(t)
	s.agreement().Repository = fresh
	if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: "flake", Shell: "ci"}, ""); err != nil {
		t.Fatal(err)
	}
	if missing {
		path := profilePath(f.root, o.Environment)
		if err := os.Rename(path, path+".away"); err != nil {
			t.Fatal(err)
		}
	}
	if committed {
		if err := f.save(ctx, s); !errors.Is(err, fleet.ErrBusy) {
			t.Fatal("approved despite an unanswered probe", err)
		}
		if _, err := f.ledger.Acknowledge(ctx, fl.Reservation.Ticket, f.now()); err != nil {
			t.Fatal(err)
		}
		s = f.state(t)
		s.agreement().Repository = fresh
		if err := f.configure(ctx, s, &v1.ProjectRecipe{Activate: "flake", Shell: "ci"}, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.save(ctx, s); err != nil {
			t.Fatal("confirmed work held up approval", err)
		}
		return
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := f.transferPermission(ctx, j); err == nil {
		t.Error("permitted another transfer under obsolete host tools")
	}
	r, err := f.sendScheduled(ctx, dir, a, target, fl)
	if probes.Load() != 0 || err != nil || r == nil || r.Acknowledged != 0 ||
		!strings.Contains(r.Limit, "approved project environment") {
		t.Fatal("obsolete host tools probes", probes.Load(), r, err)
	}
}

// The worker publishes its launch after the last reserve sample but before
// withdrawal reaches the node. Model a running worker with its real lease.
func TestWithdrawalAfterLaunch(t *testing.T) {
	f := newCaptureFixture(t)
	f.scheduledHost(
		t,
		fleettest.Options{RunCommand: idleNode},
		&v1.FleetHost{Name: "builder", Cpus: 4, MemoryMib: 8192},
	)
	ctx := t.Context()
	dir, o, fl, target, _ := f.authorityFlight(t)
	a := o.workerAttempt(fl)
	j := &job{Root: f.root, RootID: fl.Target.Root, Attempt: a, Source: &o.Source, Argv: o.Argv, Disposable: true}
	if r, err := f.stageRemote(ctx, dir, j, target); err != nil || r != nil {
		t.Fatal(r, err)
	}
	if err := markOnce(dir, "dispatch"); err != nil {
		t.Fatal(err)
	}
	send := target.send
	var spool string
	target.send = func(ctx context.Context, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		answer, err := send(ctx, q)
		if err == nil && q.Operation == reserveCommand && spool == "" {
			spool = filepath.Join(answer.Root, "commands", a.Execution)
			lock, e := holder.Lock(filepath.Join(spool, "lock"))
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { lock.Close() })
			if e = mark(spool, "accepted"); e != nil {
				t.Fatal(e)
			}
			if e = persist(filepath.Join(spool, "launch"), f.now().UnixMilli()); e != nil {
				t.Fatal(e)
			}
		}
		return answer, err
	}
	r, err := f.withdrawDispatch(ctx, dir, a, target, fl, errors.New("binding permission revoked"))
	if spool == "" || exists(spool, "cancel") || fl.Launch == "" || r != nil || err != nil {
		t.Fatal("withdrawal stopped accepted work", spool, fl.Launch, r, err)
	}
	if _, err = target.send(ctx, fl.control(cancelCommand)); err != nil || !exists(spool, "cancel") {
		t.Fatal("explicit stop lost", err)
	}
}

func TestWithdrawBeforeLaunch(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if err := persist(filepath.Join(dir, "request"), dispatchJob()); err != nil {
		t.Fatal(err)
	}
	if err := mark(dir, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err := withdrawNode(ctx, dir, true); err != nil {
		t.Fatal(err)
	}
	if err := recordLaunch(ctx, dir, 123); err == nil || exists(dir, "launch") || !exists(dir, cancelFile) {
		t.Fatal("withdrawn probe acquired launch", err)
	}
}

func TestWithdrawUnsupported(t *testing.T) {
	unsupported := errors.New("unknown command operation")
	sends := 0
	target := commandTarget{send: func(_ context.Context, q *wire.CommandWork) (*wire.CommandAnswer, error) {
		sends++
		if q.Operation != withdrawCommand {
			t.Fatal("unsafe fallback", q)
		}
		return nil, unsupported
	}}
	r, err := new(
		Controller,
	).finishWithdrawal(t.Context(), t.TempDir(), dispatchJob().Attempt, target, new(flight), "revoked", false)
	if !errors.Is(err, unsupported) || sends != 1 || r != nil {
		t.Fatal("unknown launch outcome", r, err)
	}
}
