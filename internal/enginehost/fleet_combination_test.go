package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/releasestep"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type rulingClock struct {
	mu     sync.Mutex
	now    time.Time
	timers map[*time.Time]func()
}

func (c *rulingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *rulingClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.AfterFunc(d, func() { ch <- c.Now() })
	return ch
}

func (c *rulingClock) AfterFunc(d time.Duration, fn func()) func() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.now.Add(d)
	c.timers[&at] = fn
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.timers[&at]
		delete(c.timers, &at)
		return ok
	}
}

func (c *rulingClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var ready []func()
	for at, fn := range c.timers {
		if !at.After(c.now) {
			delete(c.timers, at)
			ready = append(ready, fn)
		}
	}
	c.mu.Unlock()
	for _, fn := range ready {
		fn()
	}
}

// A synthetic installation: the controller still has to validate the pins,
// route, inventory, reservations, and live use through the normal broker.
type labBinder struct{}

func (labBinder) Bind(_ context.Context, b fleet.Binding) (*fleetv1.FleetRequest, error) {
	pin := paperComponent("lab")
	return &fleetv1.FleetRequest{
		RequestId:  b.RequestID,
		Keys:       b.Keys,
		Reproduces: b.Reproduces,
		Argv:       b.Argv,
		Origin:     b.Origin,
		Arrived:    timestamppb.New(b.Arrived),
		Minimum:    b.Minimum.Wire(),
		Estimate:   &fleetv1.FleetDimensions{RamBytes: new(int64(500))},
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

func (l labBinder) Revalidate(ctx context.Context, b fleet.Binding, r *fleetv1.FleetRequest) error {
	fresh, err := l.Bind(ctx, b)
	if err != nil || !proto.Equal(fresh, r) {
		return fleet.ErrStaleRuling
	}
	return nil
}

func labMachine(id string) *fleetv1.FleetMachine {
	return &fleetv1.FleetMachine{MachineId: id, Incarnation: "boot"}
}

func labInventory(now time.Time) fleet.InventoryVersion {
	origin := labMachine("origin")
	tool := fleet.Toolchain{Entry: "lab"}
	route := fleet.Route{Name: "run", Class: "fixed"}
	out := fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	profile := fleet.Profile{
		Locality:     fleet.LocalityPortable,
		Toolchain:    tool,
		Routes:       []fleet.Route{route},
		Capabilities: fleet.Capabilities{Platform: "linux"},
		Outputs:      out,
	}
	inv := fleet.Inventory{
		Known:     fleet.Catalog{Platforms: []string{"linux"}, Entries: []string{"lab"}},
		OutputCap: out,
		Policy:    paperComponent("lab"),
		Classes:   []fleet.Class{{Name: "fixed", Hosts: []string{"origin", "roomy"}, Reach: []string{"origin"}}},
	}
	routes := make(map[string]fleet.Candidate)
	for i, name := range []string{"origin", "roomy"} {
		machine := labMachine(name)
		inv.Hosts = append(
			inv.Hosts,
			fleet.Authority{
				Name:      name,
				Machine:   machine,
				OriginPC:  i == 0,
				Worker:    true,
				DeviceIDs: []string{"a", "b"},
			},
		)
		inv.Routes = append(inv.Routes, fleet.Reach{Route: route, Origin: origin, Destination: machine})
		inv.Facts.Machines = append(
			inv.Facts.Machines,
			fleet.Observation{
				Host:       name,
				Machine:    machine,
				Freshness:  fleet.Freshness{ObservedAt: now, ValidUntil: now.Add(time.Hour), Authenticated: true},
				Platform:   "linux",
				Toolchains: []fleet.Toolchain{tool},
				Hardware:   fleet.Dimensions{RAMBytes: new(int64(100)), CPUCores: new(8.0), GPUCount: new(int64(2))},
				Free:       fleet.Dimensions{RAMBytes: new(int64(i * 90))},
			},
		)
		routes[name] = fleet.Candidate{Origin: origin, Destination: machine, Route: route, Profile: profile}
	}
	members := []string{"m1", "m2"}
	inv.Pools = []fleet.Pool{{Name: "gate", Host: "origin", Members: members, Cap: 2}}
	inv.Facts.Machines[0].Resources = members
	inv.Facts.Origin = inv.Facts.Machines[0]
	return fleet.InventoryVersion{Version: "lab-1", Inventory: inv, Routes: routes}
}

type labTurn struct {
	fleet.BoardPage
	answer chan fleet.Batch
}

func (turn labTurn) decide(actions ...fleet.Action) {
	batch := fleet.Batch{Snapshot: turn.Snapshot, Actions: actions}
	for _, r := range turn.Reasons {
		if !r.Due.After(turn.AsOf) {
			batch.Ack = append(batch.Ack, r.ID)
		}
	}
	turn.answer <- batch
}

func (turn labTurn) wait(t *testing.T, id string) fleet.WaitingRequest {
	t.Helper()
	for _, w := range turn.Waiting {
		if w.Version.RequestID == id {
			return w
		}
	}
	t.Fatalf("missing request %s on %s", id, turn.Snapshot.ID)
	return fleet.WaitingRequest{}
}

func (turn labTurn) admit(t *testing.T, id string) fleet.Action {
	t.Helper()
	w := turn.wait(t, id)
	for _, e := range w.Eligible {
		if e.Placement.Destination.MachineId == "origin" {
			return fleet.Action{
				Kind:      fleet.Admit,
				Target:    &w.Version,
				Placement: &e.Placement,
				Reason:    "pack together on origin despite low free",
			}
		}
	}
	t.Fatalf("no origin for %s: %v", id, w.Findings)
	return fleet.Action{}
}

func labLook(due time.Time) fleet.Action {
	return fleet.Action{Kind: fleet.Look, Reason: "check for relief", NextLook: &due}
}

type controllerLab struct {
	t *testing.T
	*RuledController
	clk    *rulingClock
	path   string
	cfg    RuledControllerConfig
	turns  chan labTurn
	wakes  atomic.Int32
	starts atomic.Int32
	adjust func(*fleet.InventoryVersion)
}

func newControllerLab(t *testing.T) *controllerLab {
	t.Helper()
	clk := &rulingClock{now: commandTestTime(), timers: make(map[*time.Time]func())}
	l := &controllerLab{t: t, clk: clk, path: filepath.Join(t.TempDir(), "controller.db"), turns: make(chan labTurn)}
	storetest.Seed(t, l.path)
	l.cfg = RuledControllerConfig{
		Broker:  grants.Config{Host: "origin", Clock: clk, HolderAlive: func(string) bool { return true }},
		Ingress: FleetIngress{Binder: labBinder{}},
		Watchdog: WardenConfig{
			Owner:    &wardenFakeOwner{at: clk.Now()},
			HostLoad: func(context.Context, string) (node.Load, error) { return node.Load{}, nil },
		},
		Driver: FleetWardenConfig{Rulings: &FleetRulingConfig{Judge: l.judge}},
		Inventory: func(_ context.Context, _ fleet.Binding, now time.Time) (fleet.InventoryVersion, error) {
			inv := labInventory(now)
			if l.adjust != nil {
				l.adjust(&inv)
			}
			return inv, nil
		},
		PreStart: func(context.Context, fleet.Use) error { l.starts.Add(1); return nil },
		Shell: ShellPools{Lookup: func(context.Context, string, int, string) (ShellSource, error) {
			return ShellSource{
				Inputs: FleetInputs{Origin: labMachine("origin"), Selection: fleet.Selection{Repository: "shell"}},
			}, nil
		}},
	}
	t.Cleanup(l.close)
	return l
}

func (l *controllerLab) judge(ctx context.Context, page fleet.BoardPage, reader fleet.PageReader) (fleet.Batch, error) {
	l.wakes.Add(1)
	full, err := reader.FleetPage(ctx, fleet.PageRequest{Snapshot: page.Snapshot})
	if err != nil {
		return fleet.Batch{}, err
	}
	turn := labTurn{full, make(chan fleet.Batch, 1)}
	select {
	case l.turns <- turn:
	case <-ctx.Done():
		return fleet.Batch{}, ctx.Err()
	}
	select {
	case batch, ok := <-turn.answer:
		if !ok {
			return fleet.Batch{}, errors.New("offline")
		}
		return batch, nil
	case <-ctx.Done():
		return fleet.Batch{}, ctx.Err()
	}
}

func (l *controllerLab) open() {
	l.t.Helper()
	ctx := l.t.Context()
	st, err := store.Open(ctx, l.path, storetest.NoSync())
	if err != nil {
		l.t.Fatal(err)
	}
	l.cfg.Broker.Store = st
	l.RuledController, err = OpenRuledController(ctx, l.cfg)
	if err != nil {
		l.t.Fatal(err)
	}
}

func (l *controllerLab) close() {
	if l.RuledController != nil {
		l.Close()
		l.RuledController = nil
	}
	if db := l.cfg.Broker.Store; db != nil {
		if err := db.Close(); err != nil {
			l.t.Error(err)
		}
		l.cfg.Broker.Store = nil
	}
}

func (l *controllerLab) state() store.FleetRestore {
	l.t.Helper()
	s, err := l.cfg.Broker.Store.RestoreFleet(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	return s
}

func (l *controllerLab) idle() { l.Fleet.drives.Wait() }
func labRequest(project, id string, ram int64) grants.Request {
	in := FleetInputs{RequestID: id, Origin: labMachine("origin"), Selection: fleet.Selection{Repository: project}}
	b := in.binding(fleetv1.FleetWorkKind_FLEET_WORK_KIND_GATE, id, commandTestTime(), []string{"lab"})
	b.Minimum.RAMBytes = &ram
	return grants.Request{
		Project: project,
		Holder:  "holder-" + id,
		Kind:    grants.KindStepGate,
		Command: b.Argv,
		Fleet:   &grants.Occurrence{Binding: &b, Restartable: true},
		Routes:  []grants.Route{{Runner: "run", Classes: []string{"fixed"}}},
	}
}

type labStream struct {
	events chan grants.Event
	done   chan error
	cancel context.CancelFunc
}

func (l *controllerLab) queue(req grants.Request) labStream {
	l.t.Helper()
	ctx, cancel := context.WithCancel(l.t.Context())
	s := labStream{make(chan grants.Event, 3), make(chan error, 1), cancel}
	port := l.Managed
	go func() { s.done <- port.Acquire(ctx, req, func(e grants.Event) error { s.events <- e; return nil }) }()
	select {
	case ev := <-s.events:
		if ev.Position < 1 || ev.Grant != nil {
			l.t.Fatal(ev)
		}
	case err := <-s.done:
		l.t.Fatal(err)
	}
	return s
}

func (l *controllerLab) start(s labStream) *grants.Grant {
	l.t.Helper()
	g := (<-s.events).Grant
	if g == nil {
		l.t.Fatal("no grant")
	}
	if err := g.Fleet.BeforeStart(l.t.Context()); err != nil {
		l.t.Fatal(err)
	}
	return g
}

func TestFleetR2_ControllerAdmission(t *testing.T) {
	t.Run("order cancellation control and stale heads", labOrder)
	t.Run("concurrent decisions", labRace)
	t.Run("durable delay outage and due", labDelay)
	for _, mode := range []string{"total", "device", "shared", "exclusive"} {
		t.Run(mode, func(t *testing.T) { labUse(t, mode) })
	}
}

func labOrder(t *testing.T) {
	l := newControllerLab(t)
	l.open()
	ctx := t.Context()
	old := l.queue(labRequest("west", "cancel", 1))
	first := <-l.turns
	a := l.queue(labRequest("east", "older", 55))
	b := l.queue(labRequest("west", "newer", 45))
	old.cancel()
	if err := <-old.done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := l.Shell.Hold(ctx, "origin", "seat"); err != nil {
		t.Fatal(err)
	}
	if err := l.Shell.Free(ctx, "origin", "seat"); err != nil {
		t.Fatal(err)
	}
	if state := l.state(); len(state.Grants) != 0 || len(state.OperatorHolds) != 0 || len(state.Queue) != 3 ||
		l.starts.Load() != 0 {
		t.Fatal("blocked judge stalled control or started work")
	}
	first.decide(first.admit(t, "cancel"))
	turn := <-l.turns
	if len(turn.Waiting) != 2 || len(turn.Leases) != 0 || turn.wait(t, "older").Project != "east" ||
		turn.wait(t, "newer").Project != "west" {
		t.Fatal("lost waiter or granted stale decision")
	}
	choices := turn.wait(t, "older").Eligible
	if len(choices) != 2 || *choices[0].Free.RAMBytes != 0 || *choices[1].Free.RAMBytes != 90 {
		t.Fatal(choices)
	}
	one, two := turn.admit(t, "newer"), turn.admit(t, "older")
	turn.decide(one, two)
	l.idle()
	state := l.state()
	if len(state.Decisions) != 1 || len(state.Grants) != 2 || len(state.Decisions[0].Allocations) != 2 ||
		state.Decisions[0].Targets[0].Version.RequestID != "newer" {
		t.Fatalf("pack failed %+v", state.Pending)
	}
	gb, ga := l.start(b), l.start(a)
	if ga.Placed.Machine != "origin" || gb.Placed.Machine != "origin" || ga.ID == gb.ID ||
		!errors.Is(ga.Fleet.BeforeStart(ctx), fleet.ErrStaleRuling) ||
		l.starts.Load() != 2 {
		t.Fatal("wrong destinations or duplicate use")
	}
	if err := l.Broker.StopRun(grants.RunStop{Grant: ga.ID, Reason: "operator", End: true}); err != nil {
		t.Fatal(err)
	}
	if e := <-a.events; e.Ruled == nil || !e.Ruled.End || !l.Broker.Running(gb.ID) {
		t.Fatal("wrong stop")
	}
	t.Logf(
		"judge withheld starts=0 reads+owner hold/free responsive; cancelled stale grant=0 surviving waiters=2 east/west decision=%s order newer then older packing=45+55 origin free=0 vs roomy=90 attempts=%s,%s reservations=2 starts=%d duplicate=0 targeted stop=1 unrelated running=1",
		state.Decisions[0].ID,
		gb.Fleet.Use.Attempt.AttemptID,
		ga.Fleet.Use.Attempt.AttemptID,
		l.starts.Load(),
	)
	l.close()
	for _, s := range []labStream{a, b} {
		if !errors.Is(<-s.done, grants.ErrClosed) {
			t.Fatal("stream not closed")
		}
	}
	l.open()
	recovered := <-l.turns
	if len(recovered.Leases) != 2 || len(l.state().Claims) != 1 || l.starts.Load() != 2 {
		t.Fatal("restart lost stop or duplicated start")
	}
	if err := l.Broker.StopRun(grants.RunStop{Grant: ga.ID, Reason: "duplicate", End: true}); err != nil {
		t.Fatal(err)
	}
	if len(l.state().Claims) != 1 || !store.SameAttempt(l.state().Claims[0].Attempt, ga.Fleet.Use.Attempt) {
		t.Fatal("reclaimed an unresolved stop")
	}
	t.Logf("restart leases=%d unresolved stop claims=1 replay=0", len(recovered.Leases))
}

func labRace(t *testing.T) {
	l := newControllerLab(t)
	l.open()
	stream := l.queue(labRequest("east", "race", 1))
	turn := <-l.turns
	w := turn.wait(t, "race")
	if len(w.Eligible) != 2 {
		t.Fatal(w.Findings)
	}
	type result struct {
		destination string
		effects     fleet.Effects
		err         error
	}
	results := make(chan result, 2)
	for _, option := range w.Eligible {
		go func() {
			action := fleet.Action{
				Kind:      fleet.Admit,
				Target:    &w.Version,
				Placement: &option.Placement,
				Reason:    "choose this host",
			}
			effects, err := l.Broker.Apply(
				t.Context(),
				fleet.Batch{
					Snapshot: turn.Snapshot,
					Actions:  []fleet.Action{action},
					Ack:      []string{turn.Reasons[0].ID},
				},
			)
			results <- result{option.Placement.Destination.MachineId, effects, err}
		}()
	}
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || len(winner.effects.Uses) != 1 || !errors.Is(loser.err, fleet.ErrStaleRuling) ||
		len(loser.effects.Uses) != 0 {
		t.Fatalf("conflicting decisions: %v %v", winner.err, loser.err)
	}
	turn.decide(turn.admit(t, "race"))
	l.idle()
	g := l.start(stream)
	state := l.state()
	if g.Placed.Machine != winner.destination || g.Fleet.Use.DecisionID != winner.effects.DecisionID ||
		len(state.Decisions) != 1 ||
		len(state.Grants) != 1 ||
		l.starts.Load() != 1 {
		t.Fatal("lost winner or merged decisions")
	}
	t.Logf(
		"concurrent decisions=2 winner=%s on=%s stale loser=%s effects=0 delayed judge replay=0 reservations=1 starts=1",
		winner.effects.DecisionID,
		winner.destination,
		loser.destination,
	)
}

func labDelay(t *testing.T) {
	l := newControllerLab(t)
	l.open()
	req := labRequest("east", "delayed", 1)
	s := l.queue(req)
	turn := <-l.turns
	due := l.clk.Now().Add(time.Minute)
	l.clk.advance(3 * time.Second)
	turn.decide(
		fleet.Action{
			Kind:     fleet.Defer,
			Target:   &turn.Waiting[0].Version,
			Reason:   "protect interactive use",
			NextLook: &due,
		},
	)
	l.idle()
	state := l.state()
	if len(state.Pending) != 1 || !state.Pending[0].Due.Equal(due) || len(state.Grants) != 0 {
		t.Fatal(state.Pending)
	}
	l.close()
	if !errors.Is(<-s.done, grants.ErrClosed) {
		t.Fatal("lost stream")
	}
	l.open()
	l.idle()
	if l.wakes.Load() != 1 {
		t.Fatal("early restart wake")
	}
	l.clk.advance(57 * time.Second)
	retry := <-l.turns
	w := retry.wait(t, "delayed")
	if w.Age != time.Minute || w.DecisionLatency != 3*time.Second || w.Reason != "protect interactive use" ||
		len(w.Eligible) != 0 {
		t.Fatal(w)
	}
	close(retry.answer)
	l.idle()
	state = l.state()
	if len(state.Pending) != 2 || len(state.Grants) != 0 {
		t.Fatal(state.Pending)
	}
	var recovery time.Time
	for _, r := range state.Pending {
		if r.Cause == "fleet ruling recovery" {
			recovery = r.Due
		}
	}
	if !recovery.After(due) {
		t.Fatal(state.Pending)
	}
	l.clk.advance(recovery.Sub(due))
	back := <-l.turns
	s = l.queue(req)
	back.decide(labLook(recovery.Add(time.Minute)))
	current := <-l.turns
	if len(current.Waiting) != 1 || current.Waiting[0].Age != recovery.Sub(commandTestTime()) {
		t.Fatal("lost age")
	}
	current.decide(current.admit(t, "delayed"))
	l.idle()
	g := l.start(s)
	if len(l.state().Grants) != 1 || l.starts.Load() != 1 || l.wakes.Load() != 4 {
		t.Fatal("lost or duplicate recovery")
	}
	t.Logf(
		"easy fit delayed %q latency=%v; reopened deadline=%s age=%s missing live binding starts=0; judge outage grants=0 due recovery=%s wakes=%d rejoined decision=%s reservation=1 starts=1",
		w.Reason,
		w.DecisionLatency,
		due,
		w.Age,
		recovery,
		l.wakes.Load(),
		g.Fleet.Use.DecisionID,
	)
}

func labUse(t *testing.T, mode string) {
	t.Helper()
	l := newControllerLab(t)
	req := labRequest("lab", "use", 60)
	ctx := t.Context()
	total := new(int64(100))
	vram := int64(40)
	occupied := false
	if mode == "device" || mode == "shared" {
		req.Fleet.Binding.Minimum.GPUCount = new(int64(2))
		req.Fleet.Binding.Minimum.VRAMBytes = new(int64(40))
	}
	l.adjust = func(inv *fleet.InventoryVersion) {
		m := &inv.Inventory.Facts.Machines[0]
		m.Hardware.RAMBytes = total
		r := inv.Routes["origin"]
		if mode == "device" || mode == "shared" {
			r.DeviceIDs = []string{"a", "b"}
			m.Devices = []fleet.Device{
				{ID: "a", HeapIDs: []string{"x"}, Freshness: m.Freshness},
				{ID: "b", HeapIDs: []string{"y"}, Freshness: m.Freshness},
			}
			m.Heaps = []fleet.Heap{
				{ID: "x", Kind: fleet.HeapDedicated, TotalBytes: new(int64(80))},
				{ID: "y", Kind: fleet.HeapDedicated, TotalBytes: new(vram)},
			}
			if mode == "shared" {
				m.Devices[1].HeapIDs = []string{"x"}
				m.Heaps[0].Kind = fleet.HeapShared
			}
		}
		if mode == "exclusive" {
			r.Profile.Exclusive.Host = true
			if occupied {
				inv.Inventory.Facts.Leases = append(
					inv.Inventory.Facts.Leases,
					&fleetv1.FleetRecord{
						RecordId: "other",
						Body:     &fleetv1.FleetRecord_Lease{Lease: &fleetv1.FleetLease{Machine: m.Machine}},
					},
				)
			}
		}
		inv.Routes["origin"] = r
	}
	l.open()
	s := l.queue(req)
	turn := <-l.turns
	turn.decide(turn.admit(t, "use"))
	l.idle()
	if len(l.state().Grants) != 1 {
		t.Fatal(l.state().Pending)
	}
	g := (<-s.events).Grant
	refuse := func(why, diagnostic string) {
		t.Helper()
		err := g.Fleet.BeforeStart(ctx)
		if !errors.Is(err, fleet.ErrStaleRuling) || l.starts.Load() != 0 {
			t.Fatalf("%s: %v", why, err)
		}
		state, readErr := l.cfg.Broker.Store.RestoreFleet(ctx)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !slices.ContainsFunc(state.Pending, func(reason fleet.Reason) bool {
			return reason.Cause == "changed" && reason.Request != nil && *reason.Request == g.Fleet.Use.Version &&
				strings.Contains(reason.Explanation, diagnostic)
		}) {
			t.Fatal("missing changed fact for Warden", diagnostic)
		}
		t.Logf("use %s free=0 %s refused=%v durable changed fact=%s starts=0", mode, why, err, diagnostic)
	}
	switch mode {
	case "total":
		total = new(int64(59))
		refuse("need=60 insufficient total=59", "insufficient usable total")
		total = nil
		refuse("missing total probe", "missing usable total")
	case "shared":
		total = new(int64(99))
		refuse("shared RAM 60+40 total=99", "combined shared heap")
	case "device":
		vram = 20
		refuse("per-device VRAM need=40 totals=80+20", "minimum.vram_bytes")
	case "exclusive":
		occupied = true
		refuse("exclusive host collision", "exclusive.host")
	}
	total = new(int64(100))
	vram = 40
	occupied = false
	if err := g.Fleet.BeforeStart(ctx); err != nil {
		t.Fatal(err)
	}
	if l.starts.Load() != 1 || len(l.state().Grants) != 1 {
		t.Fatal("reservation mismatch")
	}
	t.Logf("%s sufficient total=100 free=0 lease=%s start=1 reservation=1", mode, g.Fleet.Use.Attempt.LeaseID)
}

func TestFleetR6_ControllerRecovery(t *testing.T) {
	t.Run("early wake relay", labEarlyWake)
	t.Run("empty pressure restart", labPressure)
	t.Run("watchdog shed reopen", labShed)
}

func labEarlyWake(t *testing.T) {
	lab := newControllerLab(t)
	var relay controllerRelay[grants.FleetWake]
	relay.wake(grants.FleetWake{Why: "before restore", At: lab.clk.Now()})
	lab.open()
	var received []string
	relay.connect(func(wake grants.FleetWake) {
		received = append(received, wake.Why)
		lab.Fleet.Wake(t.Context(), wake)
	})
	first := <-lab.turns
	relay.wake(grants.FleetWake{Why: "while judging", At: lab.clk.Now()})
	first.decide(labLook(lab.clk.Now().Add(time.Minute)))
	second := <-lab.turns
	if !slices.Equal(received, []string{"before restore", "while judging"}) || lab.wakes.Load() != 2 ||
		len(second.Reasons) != 1 ||
		len(lab.state().Decisions) != 1 {
		t.Fatal("lost early wake", received)
	}
	t.Logf(
		"early launcher wake before wiring=1 during judge=1 delivered=%d pending looks=%d",
		lab.wakes.Load(),
		len(second.Reasons),
	)
}

func (l *controllerLab) observe(pressure float64, oom uint64) {
	l.t.Helper()
	now := l.clk.Now()
	reading := func(v float64) fleet.Pressure {
		return fleet.Pressure{
			CPUFraction: &v,
			MemoryBytes: new(int64(v * 1000)),
			IOFraction:  &v,
			GPUFraction: &v,
			VRAMBytes:   new(int64(v * 100)),
		}
	}
	signal := fleet.Signal{
		BootID:       "boot",
		Destination:  labMachine("origin"),
		Observed:     now,
		OOMCount:     &oom,
		NetworkBytes: new(uint64(now.Unix())),
		Pressure:     reading(pressure),
		Successful: []fleet.PassingWindow{
			{
				Source:     "tests",
				Runs:       4,
				Confidence: "measured",
				Start:      now.Add(-time.Hour),
				End:        now.Add(-time.Minute),
				Low:        reading(.1),
				High:       reading(.4),
			},
		},
	}
	if err := l.Broker.Observe(l.t.Context(), signal); err != nil {
		l.t.Fatal(err)
	}
}

func labPressure(t *testing.T) {
	l := newControllerLab(t)
	l.open()
	l.observe(.3, 10)
	l.clk.advance(time.Second)
	l.observe(.3, 10)
	l.idle()
	if l.wakes.Load() != 0 {
		t.Fatal("baseline/network wake")
	}
	l.clk.advance(time.Second)
	l.observe(.8, 10)
	initial := <-l.turns
	if len(initial.Reasons) != 1 || len(initial.Waiting)+len(initial.Running) != 0 {
		t.Fatal(initial.Reasons)
	}
	reason := initial.Reasons[0]
	for _, name := range []string{"CPU", "memory", "IO", "GPU", "VRAM"} {
		if !strings.Contains(reason.Cause, name+" above passing") {
			t.Fatal(reason.Cause)
		}
	}
	if !strings.Contains(reason.Explanation, "confidence=measured") {
		t.Fatal(reason.Explanation)
	}
	l.close()
	l.open()
	restored := <-l.turns
	if len(restored.Reasons) != 1 || restored.Reasons[0].ID != reason.ID || l.wakes.Load() != 2 {
		t.Fatal("lost or duplicated wake")
	}
	due := l.clk.Now().Add(time.Minute)
	restored.decide(labLook(due))
	l.idle()
	l.clk.advance(time.Second)
	l.observe(.8, 2)
	l.idle()
	if l.wakes.Load() != 2 || !slices.Contains(l.Broker.FleetSignals()[0].Reset, "OOM") {
		t.Fatal("sustained or reset wake")
	}
	l.clk.advance(time.Second)
	l.observe(.2, 5)
	eased := <-l.turns
	var cause string
	for _, r := range eased.Reasons {
		if r.Signal != nil {
			cause = r.Cause
		}
	}
	if !strings.Contains(cause, "CPU relief") || !strings.Contains(cause, "OOM +3") {
		t.Fatal(cause)
	}
	eased.decide(labLook(due))
	l.idle()
	l.close()
	l.open()
	l.idle()
	if l.wakes.Load() != 3 {
		t.Fatal("replayed ack")
	}
	l.clk.advance(due.Sub(l.clk.Now()))
	look := <-l.turns
	if l.wakes.Load() != 4 || len(look.Reasons) != 2 || !look.AsOf.Equal(due) ||
		look.Reasons[0].ID == look.Reasons[1].ID {
		t.Fatal(look.Reasons)
	}
	t.Logf(
		"empty queue baseline .3 passing .1-.4 runs=4 measured network wakes=0 pressure .8 wakes=1 reason=%s id=%s restart wake=1 same ID; sustained/reset 10->2 wakes=0 eased .2 wake=1 reasons=%s acknowledged restart wakes=0 due=%s looks=2 coalesced wakes=1 total=%d",
		reason.Cause,
		reason.ID,
		cause,
		due,
		l.wakes.Load(),
	)
}

func (l *controllerLab) grant(req grants.Request) (labStream, *grants.Grant) {
	l.t.Helper()
	s := l.queue(req)
	turn := <-l.turns
	turn.decide(turn.admit(l.t, req.Fleet.Binding.RequestID))
	l.idle()
	return s, l.start(s)
}

func (l *controllerLab) handoffs(victim, other *grants.Grant) {
	t := l.t
	t.Helper()
	now := l.clk.Now()
	due := now.Add(time.Minute)
	var wg sync.WaitGroup
	for i, g := range []*grants.Grant{victim, other} {
		wg.Go(func() {
			ex := ExceptionalRun{
				Host:    "origin",
				Run:     grants.BoardRun{Grant: g.ID, Task: "task", Stalled: true},
				Choices: []ExceptionalChoice{ExceptionalLetRun},
				Woken:   []grants.WokenRun{{Grant: g.ID, For: grants.WakeForStall}},
				Pulse: &hostexec.Pulse{
					SampledAt:     now,
					CPUMinuteUsec: int64(i * 10000),
					StallUsec:     int64((1 - i) * 60000000),
				},
			}
			port := l.Watchdog.cfg.Fleet
			ex.OfferFleet(t.Context(), port, now)
			ruling := store.RunRuling{Grant: g.ID, At: now, NextLook: due, Reason: "crowded"}
			for range 2 {
				if _, err := ex.DeliverFleet(t.Context(), port, l.Broker, fmt.Sprint(i), ruling); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	l.Broker.MachineLost("lost", []string{"former"})
}

func labShed(t *testing.T) {
	l := newControllerLab(t)
	ctx := t.Context()
	var live FleetShedRun
	var stops, dumps, unrelated atomic.Int32
	l.cfg.Shed = FleetShed{Lookup: func(_ context.Context, id string) (FleetShedRun, error) {
		if id != live.Run.Use.Attempt.GrantID {
			unrelated.Add(1)
			return FleetShedRun{}, fleet.ErrStaleRuling
		}
		return live, nil
	}, Keep: func(_ context.Context, attempt fleet.AttemptFence, exit hostexec.Exit) (*fleetv1.FleetEvidence, error) {
		if exit.Stderr != "dump\nescalation\n" || exit.Reason != hostexec.ReasonStopped ||
			!store.SameAttempt(live.Run.Use.Attempt, attempt) {
			return nil, errors.New("wrong holder or dump order")
		}
		dumps.Add(1)
		return &fleetv1.FleetEvidence{
			ArtifactId: "lab-dump",
			SizeBytes:  int64(len(exit.Stderr)),
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(exit.Stderr))),
		}, nil
	}}
	l.open()
	l.observe(.2, 1)
	req := labRequest("east", "victim", 10)
	s, victim := l.grant(req)
	_, other := l.grant(labRequest("west", "healthy", 10))
	fence := victim.Fleet.Use.Attempt
	live = controlledShedHolder(t, fence.HolderID)
	live.Run = fleet.RunningAttempt{Use: victim.Fleet.Use, Started: l.clk.Now(), Restartable: true}
	live.Peer = labPeer{live.Peer, func() error {
		state, err := l.cfg.Broker.Store.RestoreFleet(ctx)
		if err != nil {
			return err
		}
		if len(state.Holds) != 1 || len(state.Claims) != 1 || !store.SameAttempt(state.Claims[0].Attempt, fence) {
			return errors.New("stop before hold and claim")
		}
		if err = l.Broker.StopRunContext(ctx,
			grants.RunStop{Grant: victim.ID, Reason: "watchdog"},
		); !errors.Is(
			err,
			fleet.ErrStaleRuling,
		) {
			return fmt.Errorf("watchdog won: %w", err)
		}
		if err = l.Broker.ClaimFleetEnd(
			ctx,
			fleet.AttemptClaim{ID: "completion", Attempt: fence, Claimed: l.clk.Now(), Cause: "completion"},
		); !errors.Is(
			err,
			fleet.ErrStaleRuling,
		) {
			return fmt.Errorf("completion won: %w", err)
		}
		stops.Add(1)
		return nil
	}}
	l.clk.advance(time.Second)
	l.observe(.8, 1)
	pressure := <-l.turns
	if len(pressure.Running) != 2 || !strings.Contains(pressure.Reasons[0].Cause, "CPU above passing") {
		t.Fatal("no loaded wake")
	}
	l.handoffs(victim, other)
	due := l.clk.Now().Add(time.Minute)
	pressure.decide(labLook(due))
	batch := <-l.turns
	var handoffs, loss int
	for _, r := range batch.Reasons {
		if r.Cause == "handoff" {
			if r.Handoff == nil || !r.Handoff.NextLook.Equal(due) || (!r.Due.Equal(due) && !r.Due.Equal(l.clk.Now())) {
				t.Fatal("wrong handoff deadline")
			}
			handoffs++
		}
		if r.Cause == string(grants.FleetWakeLost) {
			loss++
		}
	}
	if handoffs != 4 || loss != 1 || l.wakes.Load() != 4 || len(batch.Running) != 2 {
		t.Fatalf("wakes=%d reasons=%+v", l.wakes.Load(), batch.Reasons)
	}
	for _, run := range batch.Running {
		stuck := run.Use.Attempt.GrantID == victim.ID
		if !store.SameAttempt(run.Process.Attempt, run.Use.Attempt) || !l.Broker.Running(run.Use.Attempt.GrantID) ||
			stuck != run.Process.LastProgress.Before(l.clk.Now()) {
			t.Fatal("progress mismatch")
		}
		t.Logf(
			"attempt=%s stuck=%t progress=%s last=%s continuing=true",
			run.Use.Attempt.AttemptID,
			stuck,
			run.Process.Progress,
			run.Process.LastProgress,
		)
	}
	hold := fleet.Action{
		Kind:     fleet.Hold,
		HoldID:   "cool",
		Scope:    &fleet.HoldScope{Machine: fence.Machine},
		NextLook: &due,
		Reason:   "crowded host",
	}
	shed := fleet.Action{Kind: fleet.Shed, HoldID: "cool", Victim: &fence, Reason: "stalled restartable work"}
	stale := fence
	stale.AttemptID = "expired"
	bad := shed
	bad.Victim = &stale
	if _, err := l.Broker.Apply(
		ctx,
		fleet.Batch{Snapshot: batch.Snapshot, Actions: []fleet.Action{hold, bad}},
	); !errors.Is(err, fleet.ErrStaleRuling) || len(l.state().Holds) != 0 ||
		stops.Load() != 0 {
		t.Fatal("stale victim changed state", err)
	}
	batch.decide(hold, shed)
	reoffer := <-l.turns
	state := l.state()
	if len(state.Reoffers) != 1 || state.Reoffers[0].AttemptID != fence.AttemptID || len(state.Finishes) != 1 ||
		state.Finishes[0].ResultID != state.Reoffers[0].ResultID ||
		len(state.Grants) != 1 ||
		state.Grants[0].ID != other.ID ||
		stops.Load() != 1 ||
		dumps.Load() != 1 ||
		unrelated.Load() != 0 ||
		l.Broker.Running(victim.ID) {
		t.Fatal("incorrect shed or release")
	}
	if reoffer.wait(t, "victim").PriorAttemptID != fence.AttemptID {
		t.Fatal("unlinked reoffer")
	}
	s.cancel()
	if !errors.Is(<-s.done, context.Canceled) {
		t.Fatal("old stream damaged release")
	}
	t.Logf(
		"loaded pressure wake=1 concurrent handoffs=2 duplicate deliveries=0 rechecks=2 loss=1 coalesced wakes=1 deadline=%s; hold before claim, watchdog+completion lost; victim=%s dump=%d stop=%d stale=0 unrelated touched=%d running=%s reoffer result=%s",
		due,
		fence.AttemptID,
		dumps.Load(),
		stops.Load(),
		unrelated.Load(),
		other.ID,
		state.Reoffers[0].ResultID,
	)
	l.close()
	l.open()
	restart := <-l.turns
	if len(restart.Holds) != 1 || restart.Holds[0].ID != "cool" || !l.Broker.Running(other.ID) ||
		len(restart.Waiting) != 1 ||
		l.wakes.Load() != 6 {
		t.Fatal("missing hold on restart")
	}
	req.Fleet.Previous = &fence
	next := l.queue(req)
	restart.decide(labLook(due))
	held := <-l.turns
	choice := held.admit(t, "victim")
	if effects, err := l.Broker.Apply(
		ctx,
		fleet.Batch{Snapshot: held.Snapshot, Actions: []fleet.Action{choice}},
	); !errors.Is(err, fleet.ErrStaleRuling) || len(effects.Changed) != 1 ||
		effects.Changed[0].Field != "hold" {
		t.Fatal("hold bypass", err)
	}
	held.decide(
		fleet.Action{Kind: fleet.Exception, Target: choice.Target, HoldID: "cool", Reason: "bounded retry"},
		choice,
	)
	l.idle()
	if len(l.state().Grants) != 2 {
		t.Fatal(l.state().Pending)
	}
	replacement := l.start(next)
	if replacement.ID == victim.ID || replacement.Fleet.Use.DecisionID == victim.Fleet.Use.DecisionID ||
		l.starts.Load() != 3 {
		t.Fatal("wrong replacement")
	}
	l.clk.advance(time.Minute)
	lift := <-l.turns
	if !lift.AsOf.Equal(due) || len(lift.Holds) != 1 {
		t.Fatal("hold expired without ruling")
	}
	lift.decide(fleet.Action{Kind: fleet.Lift, Reason: "relieved", HoldID: "cool"})
	l.idle()
	if len(l.state().Holds) != 0 || !l.Broker.Running(other.ID) || l.wakes.Load() != 8 || stops.Load() != 1 {
		t.Fatal("lift lost work")
	}
	t.Logf(
		"restart wakes=1 restored hold=cool ordinary admission blocked=1 named exception=1 replacement request=%s attempt=%s decision=%s starts=1 due=%s lift=1 holds=0 untouched unrelated=1 stale stops=0 total wakes=%d",
		fence.RequestID,
		replacement.Fleet.Use.Attempt.AttemptID,
		replacement.Fleet.Use.DecisionID,
		lift.AsOf,
		l.wakes.Load(),
	)
}

type labPeer struct {
	FleetStopPeer
	before func() error
}

func (p labPeer) Stop() error {
	if err := p.before(); err != nil {
		return err
	}
	return p.FleetStopPeer.Stop()
}

func TestFleetR2_RecordingWardenEntries(t *testing.T) {
	t.Run("real control step", labStep)
	t.Run("legacy kindless RPC", labRPC)
	for _, entry := range []string{"step task", "workflow", "reproduction", "portable release", "agent sandbox", "evidence capture", "native agent command", "invalid route", "operator free", "rerun"} {
		t.Run(entry, func(t *testing.T) { labManaged(t, entry, nil) })
	}
}

func labStep(t *testing.T) {
	l := newControllerLab(t)
	fixture := newGuidanceFixture(t)
	fixture.steps.sessions = fleetSchemaSessions{fixture.sessions}
	steps := decisionSteps{Steps: fixture.steps, subscribed: make(chan string, 1)}
	home := guidanceRepo(t, nil, true)
	l.cfg.Driver = FleetWardenConfig{
		Controller: wardenTestController,
		Getenv:     wardenTestGetenv(t),
		Home:       func(context.Context) (string, error) { return home, nil },
		Steps:      steps,
	}
	l.open()
	s := l.queue(labRequest("lab", "easy", 1))
	id := <-steps.subscribed
	started := fixture.started(t, id)
	run, ok := started.Observer.(*stepRun)
	if !ok || !started.ReadOnly || len(l.state().Queue) != 1 || len(l.state().Grants) != 0 {
		t.Fatal("judge needed admission or started work")
	}
	line, _, _ := strings.Cut(strings.TrimPrefix(started.Prompt, fleetHeader), "\n")
	var pin fleetPin
	if err := json.Unmarshal([]byte(line), &pin); err != nil {
		t.Fatal(err)
	}
	page, err := l.Broker.FleetPage(t.Context(), fleet.PageRequest{Snapshot: pin.Ref})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Waiting) != 1 || len(page.Waiting[0].Eligible) != 2 || len(page.Reasons) != 1 {
		t.Fatal("wrong step view")
	}
	decisionTurn(
		t,
		run,
		fleetAnswer{
			Status: "done",
			Batch: fleet.Batch{
				Snapshot: pin.Ref,
				Ack:      []string{page.Reasons[0].ID},
				Actions: []fleet.Action{
					{
						Kind:   fleet.Decline,
						Target: &page.Waiting[0].Version,
						Reason: "protect workstation",
						Remedy: "ask after interactive work",
					},
				},
			},
		},
	)
	<-run.ended
	l.idle()
	if len(l.state().Decisions) != 1 {
		t.Fatal(l.state().Pending)
	}
	if err = <-s.done; !errors.Is(err, grants.ErrRefused) ||
		!strings.Contains(err.Error(), "ask after interactive work") ||
		l.starts.Load() != 0 {
		t.Fatal(err)
	}
	t.Logf(
		"control step=%s independent queue=1 read-only while blocked grants=0 easy fit destinations=2 declined decision=%s remedy delivered starts=0",
		id,
		l.state().Decisions[0].ID,
	)
}

func labRPC(t *testing.T) {
	l := newControllerLab(t)
	l.open()
	client := newPoolsClient(t, startPoolsServer(t, l.Shell))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := newAcquire()
	req.Needs, req.Pools = nil, nil
	stream, err := client.Acquire(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stream.Close(); err != nil {
			t.Error(err)
		}
	}()
	if !stream.Receive() || stream.Msg().GetQueued() == nil {
		t.Fatal("missing queued response", stream.Err())
	}
	turn := <-l.turns
	w := turn.Waiting[0]
	if w.Kind != "" || l.starts.Load() != 0 || len(l.state().Grants) != 0 {
		t.Fatal("legacy bypass")
	}
	turn.decide(turn.admit(t, w.Version.RequestID))
	l.idle()
	if state := l.state(); len(state.Grants) != 1 || len(state.Decisions) != 1 ||
		len(state.Decisions[0].Allocations) != 1 {
		t.Fatal(state.Pending)
	}
	if !stream.Receive() || stream.Msg().GetGranted().GetGrantId() != l.state().Grants[0].ID || l.starts.Load() != 1 {
		t.Fatal("legacy admission failed", stream.Err())
	}
	t.Logf(
		"legacy kindless RPC no-needs request=%s withheld starts=0 decision=%s grant=%s reservations=1 starts=1",
		w.Version.RequestID,
		l.state().Decisions[0].ID,
		stream.Msg().GetGranted().GetGrantId(),
	)
}

func labManaged(t *testing.T, entry string, proof *managedNeedsProof) {
	t.Helper()
	p := newManagedPort()
	l := newControllerLab(t)
	ctx := t.Context()
	l.cfg.Ingress.Resolve = p.resolve
	l.cfg.Ingress.Reoffer = p.reoffer
	home := t.TempDir()
	pool := "gate"
	if proof != nil {
		pool = proof.configure(l, p)
	}
	stepGateWriteFile(
		t,
		filepath.Join(home, "orrery", "pools.toml"),
		strings.ReplaceAll(stepGatePoolsText(pool), "test-host", "origin"),
	)
	l.cfg.Commands = CommandRunsConfig{
		Hosts:        hostexec.Map{commandStartHost: p.host},
		GateStateDir: gateShortStateDir(t),
		Environ:      gateEnv("XDG_CONFIG_HOME=" + home),
	}
	l.open()
	p.ingress = l.Managed
	attempts := 1
	if entry == "rerun" || entry == "operator free" {
		attempts = 2
		p.host.stop = make(chan struct{})
		p.host.running = make(chan struct{})
		p.host.record = &hostexec.Exit{Reason: hostexec.ReasonStopped}
	}
	var work func() error
	switch entry {
	case "step task", "omitted", "explicit-identical", "explicit-other", "restart", "legacy":
		r := labResolvedStep(t, l, p, entry)
		work = func() error { _, err := r.runDoneGate(ctx, 1); return err }
	case "evidence capture":
		repo, rev := captureTestRepo(t)
		c := evidenceCaptureFor(t, l.Managed).onHost("origin", p.host)
		c.now, c.environ = l.clk.Now, l.cfg.Commands.Environ
		work = func() error {
			end, err := c.run(ctx, repo, rev, "proof", evidence.Item{Capture: []string{"/bin/true"}, Limit: 42}, nil)
			if err == nil && end.LogHash != evidenceCaptureHash(managedReport) {
				return fmt.Errorf("capture: %s", end.NotCaptured)
			}
			return err
		}
	case "native agent command", "invalid route", "rerun":
		work = labCommand(t, l, p, entry)
	default:
		work = labCheck(t, l, p, entry)
	}
	done := make(chan error, 1)
	go func() { done <- work() }()
	var previous string
	for i := range attempts {
		var turn labTurn
		for len(turn.Waiting) == 0 {
			select {
			case turn = <-l.turns:
				if len(turn.Waiting) == 0 {
					close(turn.answer)
				}
			case err := <-done:
				t.Fatalf("%s ended without offer: %v", entry, err)
			}
		}
		if len(turn.Waiting) != 1 || int(p.host.calls.Load()) != i || len(l.state().Grants) != 0 {
			t.Fatal("unruled launch")
		}
		w := turn.Waiting[0]
		if entry == "invalid route" {
			if len(w.Eligible) != 0 || len(w.Findings) == 0 || w.Findings[0].Code != "route" {
				t.Fatal("invalid route executable")
			}
			turn.decide(
				fleet.Action{Kind: fleet.Decline, Target: &w.Version, Reason: "no route", Remedy: "repair declaration"},
			)
			if err := <-done; err != nil || p.host.calls.Load() != 0 || len(l.state().Decisions) != 1 {
				t.Fatal(err)
			}
			t.Logf(
				"%s request=%s diagnostic=%s decision=%s decline launches=0",
				entry,
				w.Version.RequestID,
				w.Findings[0].Code,
				l.state().Decisions[0].ID,
			)
			return
		}
		if w.PriorAttemptID != previous || int(l.starts.Load()) != i {
			t.Fatal("attempt link lost")
		}
		if entry == "operator free" && i == 1 {
			if len(turn.OperatorHolds) != 1 || len(w.Eligible) != 1 {
				t.Fatal("held demand lost", w.Findings)
			}
			member := turn.OperatorHolds[0].Member
			if err := l.Shell.Free(ctx, "origin", member); err != nil {
				t.Fatal(err)
			}
			turn.decide(turn.admit(t, w.Version.RequestID))
			turn = <-l.turns
			if len(turn.OperatorHolds) != 0 || len(turn.wait(t, w.Version.RequestID).Eligible) != 2 ||
				l.starts.Load() != 1 ||
				len(l.state().Grants) != 0 {
				t.Fatal("free authorized retry or lost it")
			}
			t.Logf(
				"operator held demand prior=%s blocked member=%s free restored choices=2 unruled retry starts=0",
				previous,
				member,
			)
		}
		action := turn.admit(t, w.Version.RequestID)
		if proof != nil {
			action = proof.choose(t, turn, action)
		}
		turn.decide(action)
		if attempts == 2 && i == 0 {
			select {
			case <-p.host.running:
			case err := <-done:
				t.Fatal("no running holder", err)
			}
			state := l.state()
			fence, _ := store.FleetOwner(state.Histories[0])
			previous = fence.AttemptID
			if entry == "operator free" {
				if err := l.Shell.Hold(ctx, "origin", state.Grants[0].Members[0].Member); err != nil {
					t.Fatal(err)
				}
			} else if err := l.Broker.StopRun(grants.RunStop{Grant: fence.GrantID, Reason: "model rerun"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	state := l.state()
	if len(p.host.launches) != attempts || len(state.Decisions) != attempts || int(l.starts.Load()) != attempts ||
		len(state.Grants) != 0 ||
		len(state.Finishes) != attempts ||
		len(state.Reoffers) != attempts-1 {
		t.Fatalf(
			"%s launches=%d decisions=%d finishes=%d reoffers=%d",
			entry,
			len(p.host.launches),
			len(state.Decisions),
			len(state.Finishes),
			len(state.Reoffers),
		)
	}
	if proof != nil {
		proof.verify(t, len(p.host.launches))
	}
	for _, decision := range state.Decisions {
		if len(decision.Allocations) != 1 || len(decision.Targets) != 1 {
			t.Fatal("wrong reservation count")
		}
		t.Logf(
			"%s request=%s revision=%d withheld new starts=0 decision=%s latency=%s reservations=1 starts=1 total starts=%d linked retries=%d",
			entry,
			decision.Targets[0].Version.RequestID,
			decision.Targets[0].Version.Revision,
			decision.ID,
			decision.Targets[0].Latency,
			attempts,
			len(state.Reoffers),
		)
	}
}

func labCommand(t *testing.T, l *controllerLab, p *managedPort, entry string) func() error {
	t.Helper()
	ctx := t.Context()
	repo, rev := managedPortableRepo(t)
	p.revision = rev
	p.missing = entry == "invalid route"
	add := store.StepAdd{ID: commandStartStep, Agent: "implementer", Prompt: "work", Host: commandStartHost}
	if err := l.cfg.Broker.Store.ApplyEngine(ctx, []store.EngineOp{add}, l.clk.Now()); err != nil {
		t.Fatal(err)
	}
	service := commandService{runs: l.Commands}
	req := connect.NewRequest(&v1.RunCommandRequest{Dir: repo, Argv: []string{"/bin/sh", "check.sh"}, Limit: 60})
	req.Header().Set(protocol.HeaderSession, commandStartStep)
	finished := make(chan error, 1)
	l.Commands.launchRun = func(ctx context.Context, row store.CommandRun) error {
		err := l.Commands.launch(ctx, row)
		finished <- err
		return err
	}
	return func() error {
		if _, err := service.RunCommand(ctx, req); err != nil {
			return err
		}
		return <-finished
	}
}

func labCheck(t *testing.T, l *controllerLab, p *managedPort, entry string) func() error {
	t.Helper()
	ctx := t.Context()
	home := t.TempDir()
	f := nodeCheckSetupWith(t, func(cfg *NodeChecksConfig) {
		cfg.Pools = l.Managed
		cfg.Now = l.clk.Now
		cfg.Hosts = hostexec.Map{"": p.host, "controller": p.host}
		cfg.Controller = "controller"
		cfg.Environ = append(slices.Clone(l.cfg.Commands.Environ), "HOME="+home)
		if entry == "agent sandbox" {
			cfg.Sandbox = "/sandbox"
		}
	})
	check := nodeCheckOf(f.head, 60, "/bin/true")
	run := store.NodeRun{ID: "node", Path: check.Path, Kind: "release", Attempt: 1}
	flow := store.EpicFlow{Epic: store.ChangeRow{ID: check.Epic, Base: f.head}, Runs: []store.NodeRun{run}}
	switch entry {
	case "operator free":
		check.Needs = []store.EpicGateNeed{{Pool: "gate", Count: 1}}
	case "workflow":
		check.Gate = "unit"
		check.Needs = []store.EpicGateNeed{{Pool: "gate", Count: 1, Provenance: gates.ImplicitDefault}}
	case "reproduction":
		check.Path = "T5"
		flow.Epic.Tasks = []store.ChangeTask{{Seq: 5, Red: &store.EvidenceRun{ID: "red", Epic: check.Epic}}}
	case "agent sandbox":
		addNodeCheckStep(t, f.st, f.repo)
		check.Step = nodeCheckStepID
		check.Epic = ""
	case "portable release":
		step := store.EpicReleaseStep{
			Kind:   releasestep.KindCommand,
			Params: releasestep.Params{Run: check.Argv, Check: []string{"/bin/false"}, Limit: 60},
		}
		check.ID = store.ReleaseStepWorkID(run, nil, 1)
		flow.Epic.ReleaseSteps = []store.EpicReleaseStep{step}
		check.Argv = releasestep.Argv(step.Kind, step.Params, f.head, "")
	}
	f.checks.store = managedNodeStore{f.checks.store, flow}
	return func() error {
		if _, err := f.checks.Run(ctx, check); err != nil {
			return err
		}
		end, err := f.checks.Await(ctx, check.ID)
		if err == nil && end.Stdout != managedReport {
			return fmt.Errorf("check did not execute: %s", end.NotRun)
		}
		return err
	}
}
