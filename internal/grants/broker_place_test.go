package grants

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// The placement tests run their requests from testHost, the broker's own host, unless they say otherwise. placeFixed is
// a fixed host a class's routes reach, and placeGate is the launched class whose instances the tests list.
const (
	placeFixed = "vermissian"
	placeGate  = "gate"
)

// placeState is a host read with cpus CPUs of which busy are in use, and 64 GiB of memory free.
func placeState(cpus int, busy float64) HostState {
	state := admitState(64*gib, 0)
	state.MemTotal = 64 * gib
	state.CPUs, state.BusyCPUs = cpus, busy
	return state
}

// placeCores is the expectation of a measured command that keeps cores cores busy and peaks at admitPeak bytes.
func placeCores(cores int64) Expectation {
	return Expectation{PeakBytes: admitPeak, CPUUsec: cores * 1_000_000, WorkUsec: 1_000_000, Measured: true}
}

// placeRun asks for one member of def for admitProject, sent from host, for a capture that runs command under the
// holder directory named name. Routes are the places the request may run; with none, it is a run orreryd did not send.
func placeRun(def pools.Pool, host, name, command string, routes ...Route) Request {
	req := fromHost(admitProject, def, host)
	req.Kind = KindCapture
	req.Holder = filepath.Join("/holders", name)
	req.Ref = name
	req.Command = []string{command}
	req.Routes = routes
	return req
}

// placeFixedClass is the fixed class "fixed" whose machines are members, reached from testHost. Its address is the
// machine's name between orrery@ and .tailnet.
func placeFixedClass(members ...string) hosts.Class {
	return hosts.Class{Name: "fixed", Address: "orrery@{name}.tailnet", Reach: []string{testHost}, Hosts: members}
}

// placeGateClass is the launched class placeGate, whose instances are launched by testHost and reached from it.
func placeGateClass() hosts.Class {
	return hosts.Class{
		Name: placeGate, Launcher: testHost, Most: 2, Address: "orrery@{name}.tailnet", Reach: []string{testHost},
	}
}

// soleCandidates returns the candidates of the one request waiting on b, as Plan reads them. It fails the test when
// another number of requests waits.
func soleCandidates(t *testing.T, b *Broker) []Candidate {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	views := b.waitingViewsLocked()
	if len(views) != 1 {
		t.Fatalf("waiting requests = %+v, want exactly one", views)
	}
	return views[0].Candidates
}

// recordPlacement seeds a historical placed grant for the legacy accounting,
// loss and listing tests. Only test code supplies this exact assignment; the
// production planner never makes one. Require the live candidate and a free,
// prepared member, and keep the broker's durable grant and capacity checks.
func recordPlacement(t *testing.T, b *Broker, machine string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	views := b.waitingViewsLocked()
	if len(views) != 1 || b.waiting[0].reason != WaitPlacement {
		t.Fatalf("expected one request awaiting placement: %+v", views)
	}
	view := views[0]
	at := slices.IndexFunc(view.Candidates, func(c Candidate) bool { return c.Machine == machine })
	if at < 0 {
		t.Fatalf("missing selected machine %s: %+v", machine, view.Candidates)
	}
	byKey := make(map[poolKey]PoolView)
	for _, pool := range b.poolViewsLocked() {
		byKey[poolKey{host: pool.Host, name: pool.Name}] = pool
	}
	taken := planNeeds(byKey, view, make(map[Member]bool))
	if !taken.granted || len(taken.members) != 1 {
		t.Fatalf("member unavailable: %+v", taken)
	}
	b.grantLocked(t.Context(), Assignment{Request: view.ID, Placed: view.Candidates[at], Members: taken.members})
	if b.queuedLocked(view.ID) != nil {
		t.Fatal("selected grant was not committed")
	}
	b.settleLocked(t.Context())
}

func placedRun(t *testing.T, b *Broker, ends <-chan struct{}, req Request, machine string) *Grant {
	t.Helper()
	c := fitQueue(t.Context(), t, b, ends, req)
	recordPlacement(t, b, machine)
	grant := c.next(t).Grant
	if grant == nil {
		t.Fatal("missing selected grant")
	}
	return grant
}

// boardMachine returns the machine named name on b's fleet board, failing the test when the board has none.
func boardMachine(t *testing.T, b *Broker, name string) FleetBoardMachine {
	t.Helper()
	for _, machine := range b.FleetBoard().Machines {
		if machine.Name == name {
			return machine
		}
	}
	t.Fatalf("fleet board has no machine %s", name)
	return FleetBoardMachine{}
}

// TestBrokerPlaceHostOutsideReachNeverSent checks that a request from otherHost, whose route names a class that does not
// reach otherHost, is never sent to that class's host, though that host is heard and has the most room. placeFixed is
// heard first, through a probe run of testHost that is judged on it, and it has 16 CPUs, of which the probe takes one.
// otherHost has 4 CPUs in all. The request needs 8 cores, which its only candidate, otherHost, does not provide in total,
// so it is refused, and the refusal names otherHost alone: placeFixed, which has the cores, is not a place it may run.
func TestBrokerPlaceHostOutsideReachNeverSent(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 0))
	states.set(otherHost, placeState(4, 0))
	states.set(placeFixed, placeState(16, 0))
	probe := placeCores(1)
	probe.Machine = placeFixed
	sizes := newFitSizes()
	sizes.set("probe", probe)
	sizes.set("wide", placeCores(8))
	follows := map[string]HostProcesses{otherHost: nil, placeFixed: nil}
	b, ends := fitBroker(t, s, states, sizes.expect, follows, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(placeFixed)}, "")
	grantOf(t, b, placeRun(awakePool(t, "probe", 1, "p1"), testHost, "probe", "probe"))
	def := onHost(awakePool(t, "fleet", 4, "m1", "m2", "m3"), otherHost)
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}
	c := start(t.Context(), b, placeRun(def, otherHost, "a", "wide", route))
	c.next(t)
	awaitQuiet(b, ends)
	want := "request refused: no machine fits the request: it requires cores 8, memory 300 bytes, GPUs 0 and VRAM 0 " +
		"bytes, and no machine it may run on provides that in total: desk provides cores 4, memory 64 GiB, GPUs 0 and " +
		"VRAM 0 bytes"
	if err := c.finish(t); err == nil || err.Error() != want {
		t.Fatalf("Acquire = %v, want the refusal %q", err, want)
	}
	wantRuns(t, b, "after the refusal", "probe")
}

// TestBrokerPlaceUnheardFixedHostNeverCandidate checks that a fixed host the broker has not heard is never a candidate.
// The class names gnomon, which is heard with 8 CPUs, and fitBox, the gate box whose size fleet_machines keeps at 64
// CPUs, which no sample reads. The request needs 20 cores, which neither of its candidates, testHost and gnomon, provides
// in total, so it is refused. The refusal names those two and not fitBox, which would provide the cores.
func TestBrokerPlaceUnheardFixedHostNeverCandidate(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 0))
	states.set("gnomon", placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("wide", placeCores(20))
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{"gnomon": nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(fitBox, "gnomon")}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2")
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}
	c := start(t.Context(), b, placeRun(def, testHost, "a", "wide", route))
	c.next(t)
	awaitQuiet(b, ends)
	want := "request refused: no machine fits the request: it requires cores 20, memory 300 bytes, GPUs 0 and VRAM 0 " +
		"bytes, and no machine it may run on provides that in total: box provides cores 2, memory 64 GiB, GPUs 0 and " +
		"VRAM 0 bytes; gnomon provides cores 8, memory 64 GiB, GPUs 0 and VRAM 0 bytes"
	if err := c.finish(t); err == nil || err.Error() != want {
		t.Fatalf("Acquire = %v, want the refusal %q", err, want)
	}
}

// TestBrokerPlaceFixedHostCountsSentAndRequestedRuns checks that a fixed host's ledger counts the runs sent to it
// together with the runs requested on it. placeFixed has 4 CPUs, and testHost, the requesting host, is full. A run sent
// through a route is placed on placeFixed, and a run requested there, judged on placeFixed, takes its 2 cores beside it.
// A third run sent there then waits for cores, which the pools status shows.
func TestBrokerPlaceFixedHostCountsSentAndRequestedRuns(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	states.set(placeFixed, placeState(4, 0))
	sizes := newFitSizes()
	sizes.set("sent", placeCores(2))
	requested := placeCores(2)
	requested.Machine = placeFixed
	sizes.set("requested", requested)
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{placeFixed: nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(placeFixed)}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4")
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}

	sent := placedRun(t, b, ends, placeRun(def, testHost, "sent", "sent", route), placeFixed)
	if sent.Placed.Machine != placeFixed {
		t.Fatalf("sent run placed on %+v, want %s", sent.Placed, placeFixed)
	}
	grantOf(t, b, placeRun(def, testHost, "requested", "requested"))
	third := start(t.Context(), b, placeRun(def, testHost, "third", "sent", route))
	third.next(t)
	awaitQuiet(b, ends)
	wantRuns(t, b, "with both runs counted on "+placeFixed, "requested", "sent")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for cores", waiter)
	}
}

// TestBrokerPlaceUnsentRunCountsOnItsLiveInstance checks that a run no route sent counts on the instance its
// expectation names when that instance is live. gate-1 is a live instance of placeGate with 4 CPUs, and gate-2 is a
// launching one. Two runs that name gate-1 and one that names gate-2 are granted, and the board shows gate-1 with the
// two runs and their 4 cores, and testHost with the run that names gate-2.
func TestBrokerPlaceUnsentRunCountsOnItsLiveInstance(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(8, 0))
	onGate1 := placeCores(2)
	onGate1.Instance = "gate-1"
	onGate2 := placeCores(2)
	onGate2.Instance = "gate-2"
	sizes := newFitSizes()
	sizes.set("first", onGate1)
	sizes.set("second", onGate1)
	sizes.set("third", onGate2)
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	b.SetInstances(placeGate, []FleetInstance{
		{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib},
		{Name: "gate-2", State: string(store.FleetHostLaunching), CPUs: 4, MemBytes: 64 * gib},
	}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
	for _, name := range []string{"first", "second", "third"} {
		grantOf(t, b, placeRun(def, testHost, name, name))
	}
	awaitQuiet(b, ends)
	wantRuns(t, b, "all three unsent runs", "first", "second", "third")
	gate1 := boardMachine(t, b, "gate-1")
	if gate1.Class != placeGate || gate1.Runs != 2 || gate1.Cores != 4 {
		t.Fatalf("gate-1 on the board = %+v, want two runs and 4 cores of class %s", gate1, placeGate)
	}
	if box := boardMachine(t, b, testHost); box.Runs != 1 || box.Cores != 2 {
		t.Fatalf("%s on the board = %+v, want the one run that names gate-2 and its 2 cores", testHost, box)
	}
}

// TestBrokerPlaceFailedListLeavesInstancesOut checks that a launched class gives no candidate while its last list
// failed, and that its instances are candidates once a list reads them. testHost is full, and gate-1 is live with 4
// CPUs. The first list fails, so the request, which needs 2 cores, waits with testHost as its only candidate. The next
// list reads gate-1 and gate-2, which is launching with 64 CPUs, and the request is granted on gate-1 with its runner
// and address.
func TestBrokerPlaceFailedListLeavesInstancesOut(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	sizes := newFitSizes()
	sizes.set("sent", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, nil, nil)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	gate1 := FleetInstance{Name: "gate-1", State: string(store.FleetHostLive), CPUs: 4, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1}, "ssh exited 255")
	def := awakePool(t, "fleet", 4, "m1", "m2")
	route := Route{Runner: "ssh", Classes: []string{placeGate}}
	c := start(t.Context(), b, placeRun(def, testHost, "a", "sent", route))
	c.next(t)
	awaitQuiet(b, ends)
	if want := []Candidate{{Machine: testHost}}; !slices.Equal(soleCandidates(t, b), want) {
		t.Fatalf("candidates while the list failed = %+v, want %+v", soleCandidates(t, b), want)
	}
	wantRuns(t, b, "while the list failed")

	gate2 := FleetInstance{Name: "gate-2", State: string(store.FleetHostLaunching), CPUs: 64, MemBytes: 64 * gib}
	b.SetInstances(placeGate, []FleetInstance{gate1, gate2}, "")
	want := Candidate{
		Machine: "gate-1", Runner: "ssh", Address: "orrery@gate-1.tailnet", Class: placeGate, Instance: "gate-1",
	}
	if got := soleCandidates(t, b); !slices.Equal(got, []Candidate{{Machine: testHost}, want}) {
		t.Fatalf("after list, want origin and live instance only, got %+v", got)
	}
	recordPlacement(t, b, "gate-1")
	e := c.next(t)
	if e.Grant == nil {
		t.Fatalf("event = %+v, want the grant once the list reads", e)
	}
	if e.Grant.Placed != want {
		t.Fatalf("placed = %+v, want %+v", e.Grant.Placed, want)
	}
	wantRuns(t, b, "once the list reads gate-1", "a")
}

// unsizedGateBroker returns a broker whose requesting host, testHost, has 2 CPUs, all busy, and whose class placeGate
// has one live instance, gate-1, listed with no CPUs and no memory, as a new instance lists until a run reports its
// size. Its commands take their expectations from sizes.
func unsizedGateBroker(t *testing.T, sizes *fitSizes) (*Broker, <-chan struct{}) {
	t.Helper()
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 2))
	b, ends := fitBroker(t, openStore(t), states, sizes.expect, nil, nil)
	b.SetClasses([]hosts.Class{placeGateClass()}, "")
	b.SetInstances(placeGate, []FleetInstance{{Name: "gate-1", State: string(store.FleetHostLive)}}, "")
	return b, ends
}

// TestBrokerPlaceUnsizedLiveInstanceTakesOneRun checks that a live instance with no reported size takes one run, which
// sizes it. testHost has no free cores, and the fixture selects gate-1, the instance with
// no CPUs and no memory. A second 1-core request then waits while the first runs on gate-1, and it is not refused. A
// request wider than testHost's 2 CPUs is granted on gate-1 too, not refused because gate-1 has no known total that
// lacks it.
func TestBrokerPlaceUnsizedLiveInstanceTakesOneRun(t *testing.T) {
	route := Route{Runner: "ssh", Classes: []string{placeGate}}
	gate1 := Candidate{
		Machine: "gate-1", Runner: "ssh", Address: "orrery@gate-1.tailnet", Class: placeGate, Instance: "gate-1",
	}

	t.Run("one run sizes it and a second waits", func(t *testing.T) {
		sizes := newFitSizes()
		sizes.set("first", placeCores(1))
		sizes.set("second", placeCores(1))
		b, ends := unsizedGateBroker(t, sizes)
		def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
		first := placedRun(t, b, ends, placeRun(def, testHost, "first", "first", route), gate1.Machine)
		if first.Placed != gate1 {
			t.Fatalf("first run placed = %+v, want %+v", first.Placed, gate1)
		}
		second := start(t.Context(), b, placeRun(def, testHost, "second", "second", route))
		second.next(t)
		awaitQuiet(b, ends)
		wantRuns(t, b, "while the first run sizes gate-1", "first")
		if count := boardMachine(t, b, gate1.Machine).Runs; count != 1 || soleWaiter(t, b).Reason == "" {
			t.Fatalf("unsized instance occupancy = %d, want one and a visible wait", count)
		}
	})

	t.Run("a request the requesting host cannot hold is not refused", func(t *testing.T) {
		sizes := newFitSizes()
		sizes.set("wide", placeCores(4))
		b, ends := unsizedGateBroker(t, sizes)
		def := awakePool(t, "fleet", 4, "m1", "m2", "m3")
		wide := placedRun(t, b, ends, placeRun(def, testHost, "wide", "wide", route), gate1.Machine)
		if wide.Placed != gate1 {
			t.Fatalf("wide run placed = %+v, want %+v", wide.Placed, gate1)
		}
	})
}

// TestBrokerPlaceGrantCarriesRunnerAndAddress checks that a grant placed on a fixed host carries the route's runner, the
// class's address with the host's name in place of {name}, and the class. testHost has 2 CPUs free and placeFixed 8,
// and the explicit selection names placeFixed.
func TestBrokerPlaceGrantCarriesRunnerAndAddress(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(2, 0))
	states.set(placeFixed, placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("sent", placeCores(2))
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{placeFixed: nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(placeFixed)}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2")
	route := Route{Runner: "ssh-runner", Classes: []string{"fixed"}}
	grant := placedRun(t, b, ends, placeRun(def, testHost, "a", "sent", route), placeFixed)
	want := Candidate{Machine: placeFixed, Runner: "ssh-runner", Address: "orrery@vermissian.tailnet", Class: "fixed"}
	if grant.Placed != want {
		t.Fatalf("placed = %+v, want %+v", grant.Placed, want)
	}

	// In the ruled queue the executable address is private adapter data,
	// not part of the public selector or a project-provided runner prefix.
	rig := placementRig(t, []HostView{
		{Host: testHost, Read: true, State: placeState(2, 0)},
		{Host: placeFixed, Read: true, State: placeState(8, 0)},
	}, nil)
	req := placementRequest(rig, "sent", placeCores(2))
	req.Routes = []Route{
		{Runner: "unselected", Classes: []string{"fixed"}, Argv: []string{"wrong"}},
		{Runner: want.Runner, Classes: []string{"fixed"}, Argv: []string{"private-adapter", grant.Placed.Address}},
	}
	c := rig.queue(t, req)
	selected := selectedGrant(t, rig, c, "sent", placeFixed)
	if selected.Placed.Runner != want.Runner || selected.Placed.Class != want.Class ||
		!slices.Equal(selected.Fleet.Route.Argv, []string{"private-adapter", want.Address}) {
		t.Fatalf("wrong selected adapter: %+v %+v", selected.Placed, selected.Fleet.Route)
	}
}

// TestRemoteOnlyPlacement checks that a remote-only request is never granted on the requesting host, even though that host
// has more capacity and is in the same-host class with placeFixed. Until the explicit selection of placeFixed there is no
// grant, and the selection grants the request on that machine, through its route's runner.
func TestRemoteOnlyPlacement(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(32, 0))
	states.set(placeFixed, placeState(8, 0))
	sizes := newFitSizes()
	sizes.set("check", placeCores(1))
	b, ends := fitBroker(t, s, states, sizes.expect, map[string]HostProcesses{placeFixed: nil}, nil)
	b.SetClasses([]hosts.Class{placeFixedClass(testHost, placeFixed)}, "")
	route := Route{Runner: "box", Classes: []string{"fixed"}, MachineEnv: "DEST", Argv: []string{"route"}}
	req := placeRun(awakePool(t, "fleet", 1, "m1"), testHost, "a", "check", route)
	req.RemoteOnly = true
	c := fitQueue(t.Context(), t, b, ends, req)
	if len(c.events) != 0 || len(c.result) != 0 {
		t.Fatalf(
			"remote-only request granted before its explicit selection: events=%d result=%d",
			len(c.events), len(c.result),
		)
	}
	want := Candidate{Machine: placeFixed, Runner: "box", Address: "orrery@vermissian.tailnet", Class: "fixed"}
	if got := soleCandidates(t, b); !slices.Equal(got, []Candidate{want}) {
		t.Fatalf("remote-only candidates = %+v, want only %+v", got, want)
	}
	recordPlacement(t, b, placeFixed)
	grant := c.next(t).Grant
	if grant == nil {
		t.Fatal("missing selected grant")
	}
	if grant.Placed.Machine != placeFixed || grant.Placed.Runner != "box" || grant.Placed != want {
		t.Fatalf("remote-only chose %+v; want %+v", grant.Placed, want)
	}
}

// TestRemoteOnlyNoDestination checks that a remote-only request with no eligible candidate waits for capacity. It is not
// planned on the requesting host, which is what an unrouted request would be.
func TestRemoteOnlyNoDestination(t *testing.T) {
	t.Parallel()
	waiting := []Waiting{{ID: "check", RemoteOnly: true}}
	got := Plan(nil, waiting, nil, nil, nil, nil)
	if len(got.Waits) != 1 || len(got.Grants) != 0 {
		t.Fatalf("want a wait without local fallback, got %+v", got)
	}
}
