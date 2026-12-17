package grants

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

type rulingRig struct {
	clock     *wardenClock
	db        *store.Store
	broker    *Broker
	inventory fleet.InventoryVersion
	starts    atomic.Int64
	reject    atomic.Bool
}

func (rig *rulingRig) Bind(_ context.Context, binding fleet.Binding) (*fleetv1.FleetRequest, error) {
	pin := &fleetv1.FleetComponent{Version: "1", Sha256: "bound"}
	return &fleetv1.FleetRequest{
		RequestId: binding.RequestID,
		Keys:      binding.Keys,
		Arrived:   timestamppb.New(binding.Arrived),
		Origin:    binding.Origin,
		Minimum:   binding.Minimum.Wire(),
		Estimate:  &fleetv1.FleetDimensions{RamBytes: new(int64(9000))},
		Argv:      binding.Argv,
		Pins: &fleetv1.FleetPins{
			Source:             fleetv1.FleetSource_FLEET_SOURCE_INSTALLED,
			CodeRevision:       &fleetv1.FleetRevision{Commit: "abc", Sha256: "def"},
			Runner:             pin,
			Policy:             pin,
			Capabilities:       pin,
			Declaration:        &fleetv1.FleetRevision{Commit: "abc", Blob: "decl", Sha256: "123"},
			DeclarationRef:     "ref",
			Profile:            "test",
			DeclarationVersion: 1,
		},
	}, nil
}
func (rig *rulingRig) Revalidate(ctx context.Context, binding fleet.Binding, req *fleetv1.FleetRequest) error {
	fresh, err := rig.Bind(ctx, binding)
	if err != nil || rig.reject.Load() || !proto.Equal(fresh, req) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func newRulingRig(t *testing.T) *rulingRig {
	t.Helper()
	_, db := newBroker(t)
	rig := &rulingRig{clock: newWardenClock(), db: db}
	origin := &fleetv1.FleetMachine{MachineId: testHost, Incarnation: "boot"}
	other := &fleetv1.FleetMachine{MachineId: "other", Incarnation: "boot"}
	now := rig.clock.Now()
	fresh := fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Hour), Authenticated: true}
	tool := fleet.Toolchain{Entry: "test"}
	route := fleet.Route{Class: "fixed", Name: "run"}
	outputs := fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	profile := fleet.Profile{
		Locality:     fleet.LocalityPortable,
		Toolchain:    tool,
		Routes:       []fleet.Route{route},
		Capabilities: fleet.Capabilities{Platform: "linux"},
		Outputs:      outputs,
	}
	inventory := fleet.Inventory{
		Known:     fleet.Catalog{Platforms: []string{"linux"}, Entries: []string{"test"}},
		OutputCap: outputs,
		Policy:    &fleetv1.FleetComponent{Version: "1", Sha256: "bound"},
		Classes:   []fleet.Class{{Name: "fixed", Hosts: []string{testHost, "other"}, Reach: []string{testHost}}},
	}
	rig.inventory = fleet.InventoryVersion{Version: "pinned", Routes: make(map[string]fleet.Candidate)}
	for i, machine := range []*fleetv1.FleetMachine{origin, other} {
		host := machine.MachineId
		inventory.Hosts = append(
			inventory.Hosts,
			fleet.Authority{
				Name:      host,
				Machine:   machine,
				OriginPC:  i == 0,
				Worker:    true,
				DeviceIDs: []string{"a", "b"},
			},
		)
		inventory.Routes = append(inventory.Routes, fleet.Reach{Route: route, Origin: origin, Destination: machine})
		sample := fleet.Observation{
			Host:       host,
			Machine:    machine,
			Freshness:  fresh,
			Platform:   "linux",
			Toolchains: []fleet.Toolchain{tool},
			Hardware:   fleet.Dimensions{RAMBytes: new(int64(100)), CPUCores: new(8.0), GPUCount: new(int64(2))},
			Free:       fleet.Dimensions{RAMBytes: new(int64(i * 90))},
			Resources:  []string{"seat"},
		}
		inventory.Facts.Machines = append(inventory.Facts.Machines, sample)
		rig.inventory.Routes[host] = fleet.Candidate{
			Origin:      origin,
			Destination: machine,
			Route:       route,
			Profile:     profile,
		}
	}
	inventory.Facts.Origin = inventory.Facts.Machines[0]
	rig.inventory.Inventory = inventory
	rig.restart(t)
	return rig
}

func (rig *rulingRig) restart(t *testing.T) {
	t.Helper()
	broker := NewBroker(
		Config{
			Host:        testHost,
			Store:       rig.db,
			Now:         rig.clock.Now,
			AfterFunc:   rig.clock.AfterFunc,
			HolderAlive: func(string) bool { return true },
			Rulings: &RulingConfig{
				Journal: rig.db,
				Binder:  rig,
				Inventory: func(context.Context, fleet.Binding, time.Time) (fleet.InventoryVersion, error) {
					return rig.inventory, nil
				},
				PreStart: func(context.Context, fleet.Use) error { rig.starts.Add(1); return nil },
			},
		},
	)
	t.Cleanup(broker.Close)
	if err := broker.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	rig.broker = broker
}

func (rig *rulingRig) request(id string, ram int64) Request {
	binding := &fleet.Binding{
		RequestID: id,
		Arrived:   rig.clock.Now(),
		Keys: []*fleetv1.FleetWorkKey{
			{Repository: id, Kind: fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, WorkId: id},
		},
		Argv:   []string{"test"},
		Origin: rig.inventory.Inventory.Facts.Origin.Machine,
	}
	if ram > 0 {
		binding.Minimum.RAMBytes = &ram
	}
	return Request{
		Project:   id,
		ClientPID: os.Getpid(),
		Holder:    "holder-" + id,
		Command:   binding.Argv,
		Fleet:     &Occurrence{Binding: binding},
		Routes:    []Route{{Runner: "run", Classes: []string{"fixed"}}},
	}
}
func (rig *rulingRig) queue(t *testing.T, req Request) *call {
	t.Helper()
	stream := start(t.Context(), rig.broker, req)
	if event := stream.next(t); event.Position < 1 || event.Grant != nil {
		t.Fatal(event)
	}
	return stream
}
func (rig *rulingRig) board(t *testing.T) fleet.BoardPage {
	t.Helper()
	page, err := rig.broker.Snapshot(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return page
}
func choose(t *testing.T, page fleet.BoardPage, id, host string) fleet.Action {
	t.Helper()
	for _, item := range page.Waiting {
		if item.Version.RequestID == id {
			for _, offer := range item.Eligible {
				if offer.Placement.RouteID == host {
					return fleet.Action{
						Kind:      fleet.Admit,
						Target:    &item.Version,
						Placement: &offer.Placement,
						Reason:    "pack here",
					}
				}
			}
		}
	}
	t.Fatalf("no %s on %s: %+v", id, host, page.Waiting)
	return fleet.Action{}
}
func (rig *rulingRig) apply(t *testing.T, page fleet.BoardPage, actions ...fleet.Action) fleet.Effects {
	t.Helper()
	effects, err := rig.broker.Apply(t.Context(), fleet.Batch{Snapshot: page.Snapshot, Actions: actions})
	if err != nil {
		t.Fatalf("apply: %v %+v", err, effects.Changed)
	}
	return effects
}
func (rig *rulingRig) stale(t *testing.T, page fleet.BoardPage, actions ...fleet.Action) []fleet.Diagnostic {
	t.Helper()
	effects, err := rig.broker.Apply(t.Context(), fleet.Batch{Snapshot: page.Snapshot, Actions: actions})
	if !errors.Is(err, fleet.ErrStaleRuling) || len(effects.Uses) != 0 || len(effects.Changed) == 0 {
		t.Fatalf("expected stale: %+v %v", effects, err)
	}
	return effects.Changed
}

func TestFleetR2_QueueFences(t *testing.T) {
	ctx := t.Context()
	rig := newRulingRig(t)
	broker := rig.broker
	easy := rig.queue(t, rig.request("easy", 0))
	rig.clock.advance(time.Minute)
	first := rig.queue(t, rig.request("first", 30))
	second := rig.queue(t, rig.request("second", 40))
	rig.clock.advance(time.Minute)
	if err := broker.Admit([]AdmitRuling{{Request: "easy"}}); err == nil {
		t.Fatal("legacy override")
	}
	page := rig.board(t)
	if len(page.Waiting) != 3 || len(page.Leases) != 0 || len(easy.events)+len(first.events)+len(second.events) != 0 ||
		rig.starts.Load() != 0 {
		t.Fatal("unruled grant")
	}
	t.Logf(
		"withheld answer: cross-project kindless and unsized requests=%d grants=%d unruled starts=%d oldest wait=%s",
		len(page.Waiting),
		len(page.Leases),
		rig.starts.Load(),
		page.Waiting[0].Age,
	)
	if page.Waiting[0].Age != 2*time.Minute {
		t.Fatal(page.Waiting)
	}
	choose(t, page, "easy", "other")
	decline := fleet.Action{
		Kind:   fleet.Decline,
		Target: &page.Waiting[0].Version,
		Reason: "decline easy fit",
		Remedy: "revise",
	}
	late, early := choose(t, page, "second", testHost), choose(t, page, "first", testHost)
	effects := rig.apply(t, page, decline, late, early)
	if !errors.Is(easy.finish(t), ErrRefused) || len(effects.Uses) != 2 ||
		effects.Uses[0].Version.RequestID != "second" ||
		effects.Uses[1].Version.RequestID != "first" {
		t.Fatal(effects)
	}
	secondGrant := second.next(t).Grant
	firstGrant := first.next(t).Grant
	if secondGrant.Placed.Machine != testHost || secondGrant.ID != effects.Uses[0].Attempt.GrantID ||
		firstGrant.ID != effects.Uses[1].Attempt.GrantID {
		t.Fatal("reranked")
	}
	replay := rig.stale(t, page, late, early)
	state, err := rig.db.RestoreFleet(ctx)
	if err != nil || len(state.Grants) != 2 || len(state.Decisions) != 1 ||
		state.Decisions[0].Targets[0].Latency != 2*time.Minute {
		t.Fatal(state, err)
	}
	t.Logf(
		"ordered decision=%s decline easy fit; reverse=%s,%s less-free %s free=%d vs %d packed attempts=%d grants=%d latency=%v stale replay=%v",
		effects.DecisionID,
		effects.Uses[0].Version.RequestID,
		effects.Uses[1].Version.RequestID,
		secondGrant.Placed.Machine,
		*page.Waiting[0].Eligible[0].Free.RAMBytes,
		*page.Waiting[0].Eligible[1].Free.RAMBytes,
		len(effects.Uses),
		len(state.Grants),
		state.Decisions[0].Targets[0].Latency,
		replay,
	)
	if err = secondGrant.Fleet.BeforeStart(ctx); err != nil {
		t.Fatal(err)
	}
	if err = secondGrant.Fleet.BeforeStart(ctx); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal(err)
	}
	rig.reject.Store(true)
	if err = firstGrant.Fleet.BeforeStart(ctx); !errors.Is(err, fleet.ErrStaleRuling) || rig.starts.Load() != 1 {
		t.Fatal(err)
	}
	rig.reject.Store(false)
	pending := rig.request("pending", 5)
	waiting := rig.queue(t, pending)
	rig.clock.advance(time.Minute)
	broker.Close()
	for _, stream := range []*call{first, second, waiting} {
		if !errors.Is(stream.finish(t), ErrClosed) {
			t.Fatal("restart")
		}
	}
	rig.restart(t)
	restored := rig.board(t)
	if len(restored.Leases) != 2 || len(restored.Waiting) != 1 || restored.Waiting[0].Age != time.Minute ||
		len(restored.Waiting[0].Eligible) != 0 {
		t.Fatal(restored)
	}
	reattach := rig.request("second", 40)
	reattach.GrantID = secondGrant.ID
	survivor := start(ctx, rig.broker, reattach)
	kept := survivor.next(t).Grant
	if kept == nil || !kept.Fleet.Reattached || kept.Fleet.BeforeStart(ctx) == nil || rig.starts.Load() != 1 {
		t.Fatal("replayed survivor")
	}
	rig.queue(t, pending)
	next := rig.board(t)
	if !next.Waiting[0].Arrived.Equal(pending.Fleet.Binding.Arrived) || len(next.Waiting[0].Eligible) == 0 {
		t.Fatal(next.Waiting)
	}
	t.Logf(
		"restart reservations=%d pending=%d original delay=%v verified holder reattached; total starts=%d",
		len(restored.Leases),
		len(restored.Waiting),
		next.Waiting[0].Age,
		rig.starts.Load(),
	)
	t.Run("probe and cancellation", checkRulingProbe)
	t.Run("concurrent choices", checkRulingCompetition)
	t.Run("hold exceptions", checkRulingExceptions)
	t.Run("independent release before use", checkRulingRelease)
}

func seatRequest(rig *rulingRig, id string) Request {
	req := rig.request(id, 10)
	req.Pools = []pools.Pool{{Host: testHost, Name: "seats", Cap: 1, Members: []string{"seat"}}}
	req.Needs = []Need{{Pool: "seats", Count: 1}}
	rig.inventory.Inventory.Pools = []fleet.Pool{{Host: testHost, Name: "seats", Cap: 1, Members: []string{"seat"}}}
	return req
}

func checkRulingProbe(t *testing.T) {
	ctx := t.Context()
	rig := newRulingRig(t)
	broker := rig.broker
	stream := rig.queue(t, seatRequest(rig, "probe"))
	page := rig.board(t)
	action := choose(t, page, "probe", testHost)
	entered, release := make(chan struct{}), make(chan struct{})
	broker.rulings.Inventory = func(context.Context, fleet.Binding, time.Time) (fleet.InventoryVersion, error) {
		close(entered)
		<-release
		return rig.inventory, nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := broker.Apply(ctx, fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{action}})
		done <- err
	}()
	<-entered
	if err := broker.Hold(ctx, testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	if err := broker.Free(ctx, testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	if err := broker.Cancel(ctx, *action.Target, "withdraw"); err != nil {
		t.Fatal(err)
	}
	if err := stream.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	pinned, err := broker.FleetPage(ctx, fleet.PageRequest{Snapshot: page.Snapshot, Limit: 1})
	if err != nil || len(pinned.Waiting) != 1 || pinned.Next == "" {
		t.Fatal(pinned, err)
	}
	close(release)
	err = <-done
	if !errors.Is(err, fleet.ErrStaleRuling) || len(storedGrants(t, rig.db)) != 0 || rig.starts.Load() != 0 {
		t.Fatal(err)
	}
	t.Logf(
		"probe withheld: operator hold/free and pinned reads responsive, cancelled=%s stale=%v grants=0 unruled starts=%d",
		action.Target.RequestID,
		err,
		rig.starts.Load(),
	)
}

func checkRulingCompetition(t *testing.T) {
	rig := newRulingRig(t)
	rig.queue(t, rig.request("one", 40))
	rig.queue(t, rig.request("two", 40))
	page := rig.board(t)
	done := make(chan error, 2)
	for _, id := range []string{"one", "two"} {
		action := choose(t, page, id, testHost)
		go func() {
			_, err := rig.broker.Apply(
				t.Context(),
				fleet.Batch{Snapshot: page.Snapshot, Actions: []fleet.Action{action}},
			)
			done <- err
		}()
	}
	outcomes := []error{<-done, <-done}
	next := rig.board(t)
	if len(next.Waiting) != 1 || len(next.Leases) != 1 || !slices.Contains(outcomes, nil) ||
		!slices.ContainsFunc(outcomes, func(err error) bool { return errors.Is(err, fleet.ErrStaleRuling) }) {
		t.Fatal(outcomes, next)
	}
	t.Logf(
		"concurrent grants outcomes=%v attempts=%d omitted requests still waiting=%d",
		outcomes,
		len(next.Running),
		len(next.Waiting),
	)
}

func checkRulingExceptions(t *testing.T) {
	rig := newRulingRig(t)
	rig.queue(t, seatRequest(rig, "held"))
	rig.queue(t, rig.request("other", 5))
	page := rig.board(t)
	look := page.AsOf.Add(time.Minute)
	rig.apply(
		t,
		page,
		fleet.Action{
			Kind:     fleet.Hold,
			HoldID:   "cool",
			Scope:    &fleet.HoldScope{Fleet: true},
			Reason:   "pressure",
			NextLook: &look,
		},
	)
	page = rig.board(t)
	held := choose(t, page, "held", testHost)
	other := choose(t, page, "other", testHost)
	exception := fleet.Action{Kind: fleet.Exception, Target: held.Target, HoldID: "cool", Reason: "allow this one"}
	rig.stale(t, page, exception, held, other)
	if err := rig.broker.Hold(t.Context(), testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	rig.stale(t, page, exception, held)
	blocked := rig.board(t)
	for _, item := range blocked.Waiting {
		if item.Project == "held" && len(item.Eligible) > 0 {
			t.Fatal(item)
		}
	}
	if err := rig.broker.Free(t.Context(), testHost, "seat"); err != nil {
		t.Fatal(err)
	}
	page = rig.board(t)
	held = choose(t, page, "held", testHost)
	rig.apply(t, page, exception, held)
	after := rig.board(t)
	if len(after.Holds) != 1 || len(after.Waiting) != 1 || after.Waiting[0].Project != "other" {
		t.Fatal(after)
	}
	t.Logf(
		"operator free grants nothing; exact exception admits=%s hold remains=%s other waiting=%s",
		after.Running[0].Use.Version.RequestID,
		after.Holds[0].ID,
		after.Waiting[0].Project,
	)
}

func checkRulingRelease(t *testing.T) {
	rig := newRulingRig(t)
	ctx := t.Context()
	stream := rig.queue(t, rig.request("released", 30))
	page := rig.board(t)
	rig.apply(t, page, choose(t, page, "released", testHost))
	grant := stream.next(t).Grant
	if err := rig.db.EndGrant(ctx, grant.ID); err != nil {
		t.Fatal(err)
	}
	err := grant.Fleet.BeforeStart(ctx)
	if !errors.Is(err, fleet.ErrStaleRuling) || rig.starts.Load() != 0 {
		t.Fatalf("released grant used: %v starts=%d", err, rig.starts.Load())
	}
	t.Logf(
		"released request=%s attempt=%s use=%v starts=%d",
		grant.Fleet.Use.Version.RequestID,
		grant.Fleet.Use.Attempt.AttemptID,
		err,
		rig.starts.Load(),
	)
}

func TestRuledRemoteOnlyExcludesOrigin(t *testing.T) {
	rig := newRulingRig(t)
	req := rig.request("remote-check", 0)
	req.Kind = KindStepGate
	req.Host = testHost
	req.RemoteOnly = true
	req.Routes[0].Argv = []string{"runner"}
	req.Routes[0].MachineEnv = "DEST"
	rig.inventory.Addresses = map[string]string{"other": "worker.example"}
	stream := rig.queue(t, req)
	page := rig.board(t)
	item := page.Waiting[0]
	if len(item.Eligible) != 1 || item.Eligible[0].Placement.RouteID != "other" {
		t.Fatalf("remote-only work offered %d routes, want just other", len(item.Eligible))
	}
	rig.apply(t, page, choose(t, page, "remote-check", "other"))
	grant := stream.next(t).Grant
	if grant.Placed.Address != "worker.example" || grant.Placed.Runner != "run" {
		t.Fatalf("lost approved runner destination: %+v", grant.Placed)
	}
	rig.inventory.Addresses["other"] = "replacement.example"
	if err := grant.Fleet.BeforeStart(t.Context()); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatalf("substituted destination: %v", err)
	}
}

func TestRuledSubmissionOnBoard(t *testing.T) {
	rig := newRulingRig(t)
	req := rig.request("sized", 12)
	req.Submitted = &fleetv1.FleetDimensions{CpuCores: new(2.5), RamBytes: new(int64(5))}
	rig.queue(t, req)
	wait := rig.board(t).Waiting[0]
	if wait.Estimate.CPUCores == nil || *wait.Estimate.CPUCores != 2.5 ||
		wait.Estimate.RAMBytes == nil || *wait.Estimate.RAMBytes != 12 {
		t.Fatalf("board lost submitted CPU or hard memory minimum: %+v", wait.Estimate.Wire())
	}
}
