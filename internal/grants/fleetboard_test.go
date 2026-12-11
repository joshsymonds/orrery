package grants

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// fleetGateEpic is the epic whose runs the fleet board tests measure on gate-1, the instance of class gate. Every other
// run is measured on the broker's own host.
const fleetGateEpic = "gate"

// fleetExpectation is what a run of epic is expected to cost. A run of fleetGateEpic peaks at admitPeak bytes, keeps 6
// cores busy and is judged on gate-1; any other run keeps 2 cores busy and is judged on the broker's own host.
func fleetExpectation(epic string) Expectation {
	if epic == fleetGateEpic {
		return Expectation{
			PeakBytes: admitPeak, CPUUsec: 6_000_000, WorkUsec: 1_000_000, Measured: true, Machine: "gate-1",
		}
	}
	return Expectation{PeakBytes: admitPeak, CPUUsec: 2_000_000, WorkUsec: 1_000_000, Measured: true}
}

// fleetBoardBroker returns a broker on s that reads host states from states, arms its sample timers on timers, follows
// the hosts in follows, and expects each run to cost what fleetExpectation says of its epic. Each end of a member
// command or host sample comes on the returned channel. The broker is closed when the test ends.
func fleetBoardBroker(
	t *testing.T, s *store.Store, states *admitHosts, timers *retryTimers, follows map[string]HostProcesses,
) (*Broker, <-chan struct{}) {
	t.Helper()
	b := NewBroker(Config{
		Host: testHost, Hosts: follows, Store: s, Environ: commandEnv(), Now: fixedNow,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: states.sample,
		Expect: func(_ context.Context, _, epic, _ string, _ Kind, _ []string) (Expectation, error) {
			return fleetExpectation(epic), nil
		},
	})
	t.Cleanup(b.Close)
	return b, endSignals(b)
}

// fleetHostState is a host's state read with cpus CPUs of which busy are in use, mem bytes of memory, gpus GPUs of which
// gpuBusy are in use, and vram bytes of video memory of which vramUsed is in use.
func fleetHostState(cpus int, busy float64, mem uint64, gpus int, gpuBusy float64, vram, vramUsed uint64) HostState {
	state := admitState(mem, 0)
	state.MemTotal = mem
	state.CPUs, state.BusyCPUs = cpus, busy
	state.GPUs, state.GPUBusy = gpus, gpuBusy
	state.VRAMBytes, state.VRAMUsed = vram, vramUsed
	return state
}

// TestFleetWardenBoardShowsEveryHostAndInstanceWithItsResources checks the board of three machines. The broker's own
// host is heard and runs one capture. gate-1 is an instance of class gate that is live and heard, and runs one step gate.
// gate-2 is an instance of class gate that is launching and is not heard. Each machine shows its CPUs, busy CPUs where
// read, cores granted, memory, GPUs, GPU busy, video memory, video memory used and runs. The class gate shows its live
// and launching instances and its most, and the class desk, which no class launches, is shown nowhere.
func TestFleetWardenBoardShowsEveryHostAndInstanceWithItsResources(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, fleetHostState(32, 6, 256*gib, 2, 1, 48*gib, 10*gib))
	states.set("gate-1", fleetHostState(64, 10, 256*gib, 4, 2, 96*gib, 20*gib))
	b, ends := fleetBoardBroker(t, s, states, &retryTimers{}, map[string]HostProcesses{"gate-1": nil})
	b.SetClasses([]hosts.Class{
		{Name: "gate", Launcher: "box", Most: 3},
		{Name: "desk", Most: 1},
	}, "")
	b.SetInstances("gate", []FleetInstance{
		{
			Name: "gate-1", State: string(store.FleetHostLive), CPUs: 64, MemBytes: 256 * gib,
			GPUs: 4, VRAMBytes: 96 * gib,
		},
		{
			Name: "gate-2", State: string(store.FleetHostLaunching), CPUs: 64, MemBytes: 256 * gib,
			GPUs: 4, VRAMBytes: 96 * gib,
		},
	}, "")
	fleet := awakePool(t, "fleet", 2, "m1", "m2")
	gate := onHost(awakePool(t, "gate", 2, "g1", "g2"), "gate-1")
	grantOf(t, b, boardRequest(fleet, "a"))
	step := fromHost(admitProject, gate, "gate-1")
	step.Kind, step.Epic = KindStepGate, fleetGateEpic
	grantOf(t, b, step)
	awaitQuiet(b, ends)

	want := FleetBoard{
		At: fixedNow(),
		Machines: []FleetBoardMachine{
			{
				Name: testHost, CPUs: 32, BusyCPUs: 6, BusyRead: true, Cores: 2, MemBytes: 256 * gib,
				GPUs: 2, GPUBusy: 1, VRAMBytes: 48 * gib, VRAMUsed: 10 * gib, Runs: 1,
			},
			{
				Name: "gate-1", Class: "gate", CPUs: 64, BusyCPUs: 10, BusyRead: true, Cores: 6, MemBytes: 256 * gib,
				GPUs: 4, GPUBusy: 2, VRAMBytes: 96 * gib, VRAMUsed: 20 * gib, Runs: 1,
			},
			{Name: "gate-2", Class: "gate", CPUs: 64, MemBytes: 256 * gib, GPUs: 4, VRAMBytes: 96 * gib},
		},
		Classes: []FleetBoardClass{{Name: "gate", Live: 1, Launching: 1, Most: 3}},
		Waiting: make(map[Kind]int),
	}
	if got := b.FleetBoard(); !reflect.DeepEqual(got, want) {
		t.Fatalf("fleet board = %+v, want %+v", got, want)
	}
}

// TestFleetWardenBoardCountsLiveLaunchingAndMost checks each launched class's counts. The live and launching instances
// are counted as its last list read them, an instance in any other state is counted as neither, and a class whose last
// list failed shows the error. The class of the classes file that no class launches is shown nowhere. A classes file
// that did not read is shown as such, with no class.
func TestFleetWardenBoardCountsLiveLaunchingAndMost(t *testing.T) {
	s := openStore(t)
	b, _ := fleetBoardBroker(t, s, newAdmitHosts(), &retryTimers{}, nil)
	b.SetClasses([]hosts.Class{
		{Name: "gate", Launcher: "box", Most: 2},
		{Name: "bench", Launcher: "box", Most: 1},
		{Name: "desk", Most: 1},
	}, "")
	b.SetInstances("gate", []FleetInstance{
		{Name: "gate-1", State: string(store.FleetHostLive)},
		{Name: "gate-2", State: string(store.FleetHostLaunching)},
		{Name: "gate-3", State: "retired"},
	}, "")
	b.SetInstances("bench", nil, "ssh exited 255")
	want := []FleetBoardClass{
		{Name: "gate", Live: 1, Launching: 1, Most: 2},
		{Name: "bench", Most: 1, ListErr: "ssh exited 255"},
	}
	if got := b.FleetBoard().Classes; !reflect.DeepEqual(got, want) {
		t.Fatalf("classes = %+v, want %+v", got, want)
	}

	b.SetClasses(nil, "read classes.toml: no such file")
	board := b.FleetBoard()
	if len(board.Classes) != 0 || board.ClassesErr != "read classes.toml: no such file" {
		t.Fatalf("board after a classes file that did not read = %+v, want no classes and its read error", board)
	}
}

// TestFleetWardenBoardCountsWaitingByKindAndListsFirstFive checks the waiting requests of the fleet. One capture is
// granted on the broker's own host, whose pool has one member, and six requests queue behind it, of three kinds. The
// board counts the six by kind and lists the first five of them in queue order.
func TestFleetWardenBoardCountsWaitingByKindAndListsFirstFive(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, fleetHostState(4, 0, admitMemory, 0, 0, 0, 0))
	b, ends := fleetBoardBroker(t, s, states, &retryTimers{}, nil)
	fleet := awakePool(t, "fleet", 1, "m1")
	queued := func(project string, kind Kind) Request {
		req := request(project, fleet, 1)
		req.Kind, req.Epic = kind, "epic "+project
		return req
	}
	grantOf(t, b, queued("p1", KindCapture))
	for _, w := range []struct {
		project string
		kind    Kind
	}{
		{"p2", KindCapture},
		{"p3", KindStepGate},
		{"p4", KindCapture},
		{"p5", KindNodeCheck},
		{"p6", KindStepGate},
		{"p7", KindCapture},
	} {
		start(t.Context(), b, queued(w.project, w.kind)).next(t)
	}
	awaitQuiet(b, ends)

	board := b.FleetBoard()
	wantWaiting := make(map[Kind]int)
	wantWaiting[KindCapture], wantWaiting[KindStepGate], wantWaiting[KindNodeCheck] = 3, 2, 1
	if !reflect.DeepEqual(board.Waiting, wantWaiting) {
		t.Fatalf("waiting by kind = %v, want %v", board.Waiting, wantWaiting)
	}
	if got := projectsOf(board.First); !slices.Equal(got, []string{"p2", "p3", "p4", "p5", "p6"}) {
		t.Fatalf("first waiting requests = %v, want the first five in queue order", got)
	}
}
