package grants

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/pools"
	"github.com/joshsymonds/orrery/internal/store"
)

// The fit tests judge remote gates on fitBox, a gate box with no node agent, whose size the store's fleet_machines
// keeps: fitBoxCPUs CPUs and fitBoxMem bytes. Their requests run for fitProject.
const (
	fitBox     = "orrery-gate"
	fitBoxCPUs = 64
	fitBoxMem  = 128 << 30
	fitProject = "orrery"
)

// fitSizes stands in for a broker's Expect: the expectation of each command, by the first word of its argv, which a
// test sets, and how many times the broker has read one.
type fitSizes struct {
	mu    sync.Mutex
	sizes map[string]Expectation
	reads int
}

// newFitSizes returns sizes with no command's expectation set, so every command reads as unsized on its host.
func newFitSizes() *fitSizes {
	return &fitSizes{sizes: make(map[string]Expectation)}
}

// expect is the Expect of a broker. It counts the read, and returns the expectation of argv's first word.
func (f *fitSizes) expect(_ context.Context, _, _, _ string, _ Kind, argv []string) (Expectation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.sizes[argv[0]], nil
}

// set sets the expectation of the command whose first word is command.
func (f *fitSizes) set(command string, expected Expectation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes[command] = expected
}

// read returns how many times the broker has read an expectation.
func (f *fitSizes) read() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// boxGate is the expectation of a gate measured on fitBox to keep cores cores busy and to peak at peak bytes.
func boxGate(cores, peak int64) Expectation {
	return Expectation{
		PeakBytes: peak, CPUUsec: cores * 1_000_000, WorkUsec: 1_000_000, Measured: true, Machine: fitBox,
	}
}

// fitBroker returns a broker on s that reads host states from hosts and expectations through expect, follows the hosts
// in follows, counts a client alive as alive reports, and has restored what s holds, the machine sizes among it. Its
// sample timers never fire. Each end of a member command or host sample comes on the returned channel. The broker is
// closed when the test ends.
func fitBroker(
	t *testing.T, s *store.Store, hosts *admitHosts, expect expectFunc, follows map[string]HostProcesses,
	alive func(int, int64) bool,
) (*Broker, <-chan struct{}) {
	t.Helper()
	timers := &retryTimers{}
	b := NewBroker(Config{
		Host: testHost, Hosts: follows, Store: s, Environ: commandEnv(), Now: fixedNow,
		Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: hosts.sample, Expect: expect,
		Alive: alive,
	})
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return b, endSignals(b)
}

// fitRequest asks for one member of def for fitProject, for a step gate that runs argv under the holder directory named
// name.
func fitRequest(def pools.Pool, name string, argv ...string) Request {
	req := request(fitProject, def, 1)
	req.Kind = KindStepGate
	req.Holder = filepath.Join("/holders", name)
	req.Command = argv
	return req
}

// fitBoxSize records in s a run that reported fitBox with cpus CPUs and mem bytes of memory, which the store keeps as the
// box's size.
func fitBoxSize(t *testing.T, s *store.Store, cpus int, mem int64) {
	t.Helper()
	if _, err := s.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: store.ProcessRunCapture, Repository: "sizer", Argv: []string{"true"}, Host: testHost,
		Machine: fitBox + "/64", MachineCPUs: cpus, MachineMemBytes: mem, Ended: fixedNow(),
	}); err != nil {
		t.Fatalf("RecordProcessRun of the box's size: %v", err)
	}
}

// fitQueue starts req on b under ctx, takes its queue position, and returns its call once no member command and no host
// sample runs, so the broker has decided whether the request is granted.
func fitQueue(ctx context.Context, t *testing.T, b *Broker, ends <-chan struct{}, req Request) *call {
	t.Helper()
	c := start(ctx, b, req)
	if e := c.next(t); e.Grant != nil {
		t.Fatalf("event of %s = %+v, want its queue position first", req.Holder, e)
	}
	awaitQuiet(b, ends)
	return c
}

// wantRuns fails the test unless the runs b holds are those named want, in order.
func wantRuns(t *testing.T, b *Broker, why string, want ...string) {
	t.Helper()
	if got := runNames(b); !slices.Equal(got, want) {
		t.Fatalf("runs %v granted %s, want %v", got, why, want)
	}
}

// TestBrokerAdmitCountsGrantsOnTheJudgedMachine checks that a granted run counts on the machine it was judged on from
// its grant. The box has 64 cores and no node agent, and each remote gate was measured there at 24 cores and 8 GiB. Two
// are granted in separate settles, and neither reports its machine. Both count on the box, so a third, which would
// pass its cores, waits with the reason cores, which Status shows. The gates' peaks are the box's to hold: the host has
// 1000 bytes free, and a local gate that peaks at 300 is granted there beside them. Once a remote gate ends, the third
// is granted.
func TestBrokerAdmitCountsGrantsOnTheJudgedMachine(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(24, 8<<30))
	sizes.set("local-check", Expectation{PeakBytes: admitPeak, Measured: true})
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	def := awakePool(t, "fleet", 4, "m1", "m2", "m3", "m4")

	ctx, endFirst := context.WithCancel(t.Context())
	first := fitQueue(ctx, t, b, ends, fitRequest(def, "a", "remote-check"))
	wantRuns(t, b, "on the idle box", "a")
	fitQueue(t.Context(), t, b, ends, fitRequest(def, "b", "remote-check"))
	wantRuns(t, b, "with 24 of the box's 64 cores granted", "a", "b")
	third := fitQueue(t.Context(), t, b, ends, fitRequest(def, "c", "remote-check"))
	wantRuns(t, b, "with 48 of the box's 64 cores granted", "a", "b")
	waiter := soleWaiter(t, b)
	if waiter.Reason != WaitCores || waiter.Expected != boxGate(24, 8<<30) {
		t.Fatalf("waiter = %+v, want it waiting for cores at %+v", waiter, boxGate(24, 8<<30))
	}

	fitQueue(t.Context(), t, b, ends, fitRequest(def, "l", "local-check"))
	wantRuns(t, b, "with the remote gates' peaks counted on the box, not the host", "a", "b", "l")

	awaitGrant(t, first)
	endFirst()
	if err := first.finish(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("first Acquire = %v, want context.Canceled", err)
	}
	awaitGrant(t, third)
	wantRuns(t, b, "once a remote gate ended", "b", "c", "l")
}

// TestBrokerAdmitResizesOnARecordedRun checks that a waiting gate's size is read again when a run of its command is
// recorded. The gate peaks at more than its host has free, so it waits with the reason memory. A recorded run of
// another command, or of its command in another project, reads nothing again. Once its command's expectation has
// shrunk, a recorded run of it reads the gate's size again and the gate is granted at that size. After Close, a
// recorded run reads nothing.
func TestBrokerAdmitResizesOnARecordedRun(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("check", Expectation{PeakBytes: 2 * admitMemory, Measured: true})
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	def := awakePool(t, "fleet", 2, "m1", "m2")
	argv := []string{"check", "./..."}

	gate := fitQueue(t.Context(), t, b, ends, fitRequest(def, "a", argv...))
	wantRuns(t, b, "while the gate peaks at twice what its host has free")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitMemory {
		t.Fatalf("waiter = %+v, want it waiting for memory", waiter)
	}
	if got := sizes.read(); got != 1 {
		t.Fatalf("expectation read %d times as the gate queued, want once", got)
	}

	sizes.set("check", Expectation{PeakBytes: admitPeak, Measured: true})
	b.CommandRecorded(fitProject, []string{"check", "./other"})
	b.CommandRecorded("elsewhere", argv)
	if got := sizes.read(); got != 1 {
		t.Fatalf("expectation read %d times after runs of other commands were recorded, want still once", got)
	}
	wantRuns(t, b, "after runs of other commands were recorded")

	b.CommandRecorded(fitProject, argv)
	if got := sizes.read(); got != 2 {
		t.Fatalf("expectation read %d times after a run of the gate's command was recorded, want twice", got)
	}
	granted := gate.next(t).Grant
	if granted == nil || granted.Expected != (Expectation{PeakBytes: admitPeak, Measured: true}) {
		t.Fatalf("grant = %+v, want the gate granted at its command's new size", granted)
	}

	sizes.set("check", Expectation{PeakBytes: 2 * admitMemory, Measured: true})
	fitQueue(t.Context(), t, b, ends, fitRequest(def, "b", argv...))
	wantRuns(t, b, "while the second gate waits for memory", "a")
	b.Close()
	b.CommandRecorded(fitProject, argv)
	if got := sizes.read(); got != 3 {
		t.Fatalf("expectation read %d times, want 3: a recorded run reads nothing after Close", got)
	}
}

// TestBrokerAdmitSizesFromFleetMachines checks that the broker judges a gate on a machine with no node agent by the
// size the store keeps of it, read as the broker restores and again when a run is recorded. The store holds the box at
// 8 CPUs and 1000 bytes, so one gate that peaks at 600 bytes is granted and a second waits for memory. A run that
// reports the box at 4000 bytes is then recorded, the store tells the broker as orreryd wires it to, and the second
// gate is granted.
func TestBrokerAdmitSizesFromFleetMachines(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, 8, 1000)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(0, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(4, 600))
	b, ends := fitBroker(t, s, hosts, sizes.expect, nil, nil)
	s.OnProcessRunRecorded(func(run store.ProcessRun) { b.CommandRecorded(run.Repository, run.Argv) })
	def := awakePool(t, "fleet", 2, "m1", "m2")

	fitQueue(t.Context(), t, b, ends, fitRequest(def, "a", "remote-check"))
	wantRuns(t, b, "on the box the store holds at 1000 bytes", "a")
	second := fitQueue(t.Context(), t, b, ends, fitRequest(def, "b", "remote-check"))
	wantRuns(t, b, "with 600 of the box's 1000 bytes granted", "a")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitMemory {
		t.Fatalf("waiter = %+v, want it waiting for the box's memory", waiter)
	}

	fitBoxSize(t, s, 8, 4000)
	awaitGrant(t, second)
	wantRuns(t, b, "once a recorded run reported the box at 4000 bytes", "a", "b")
}

// TestBrokerAdmitRestoredGrantCountsOnItsJudgedMachine checks that a grant a restart kept counts on the machine its
// command is judged on, once its reclaim names its request. A store row keeps the expectation the grant was granted
// with, so the reclaimed grant has its own: a gate measured on the box at 48 cores. A gate of 24 cores that queues
// after the reclaim would pass the box's 64 cores beside it, so it waits with the reason cores.
func TestBrokerAdmitRestoredGrantCountsOnItsJudgedMachine(t *testing.T) {
	s := openStore(t)
	fitBoxSize(t, s, fitBoxCPUs, fitBoxMem)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("remote-check", boxGate(48, 8<<30))
	sizes.set("remote-lint", boxGate(24, 8<<30))
	clients := &pidSet{live: map[int]bool{livePID: true}}
	def := awakePool(t, "fleet", 2, "m1", "m2")
	held := fitRequest(def, "a", "remote-check")
	held.ClientPID = livePID
	held.Epic, held.Task, held.Ref = "orrery-1/fit", "T7", "step-1"

	before, beforeEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	first := fitQueue(t.Context(), t, before, beforeEnds, held)
	grant := first.next(t).Grant
	if grant == nil {
		t.Fatal("the gate was not granted on the idle box")
	}
	closeWithBlockedCalls(t, before, first)

	after, afterEnds := fitBroker(t, s, hosts, sizes.expect, nil, clients.alive)
	reclaim := held
	reclaim.GrantID = grant.ID
	reclaimed := start(t.Context(), after, reclaim).next(t).Grant
	if reclaimed == nil || reclaimed.ID != grant.ID || reclaimed.Expected != boxGate(48, 8<<30) {
		t.Fatalf("reclaimed grant = %+v, want grant %s expected at %+v", reclaimed, grant.ID, boxGate(48, 8<<30))
	}

	fitQueue(t.Context(), t, after, afterEnds, fitRequest(def, "b", "remote-lint"))
	wantRuns(t, after, "with the restored gate's 48 cores counted on the box", "a")
	if waiter := soleWaiter(t, after); waiter.Reason != WaitCores {
		t.Fatalf("waiter = %+v, want it waiting for the box's cores", waiter)
	}
}

// TestBrokerAdmitReadsTheJudgedMachineItFollows checks that the broker reads the state of the machine a gate is judged
// on when that machine is a host it follows, though the gate's pool is on the broker's own host. The gate's command
// was last measured on desk, so it is judged there: this host has no memory free, which would hold it, and desk has
// room, so it is granted once desk is read.
func TestBrokerAdmitReadsTheJudgedMachineItFollows(t *testing.T) {
	s := openStore(t)
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(0, 0))
	hosts.set(otherHost, admitState(admitMemory, 0))
	sizes := newFitSizes()
	sizes.set("check", Expectation{PeakBytes: admitPeak, Measured: true, Machine: otherHost})
	b, ends := fitBroker(t, s, hosts, sizes.expect, map[string]HostProcesses{otherHost: nil}, nil)
	def := awakePool(t, "fleet", 1, "m1")

	fitQueue(t.Context(), t, b, ends, fitRequest(def, "a", "check"))
	wantRuns(t, b, "judged on desk, which has room", "a")
}

// TestBrokerAdmitUnsizedRemoteGatesWaitForARulingUntilSized checks the queue around a release that starts measuring box
// runs, with sizes read from the store as orreryd reads them. The only run of the remote command is a box run recorded
// before the release: it reported the box and a cost and no work, so it sizes nothing and names the box. The box has no
// node agent and the store holds no size of it, so nothing can judge an unsized gate there: the remote gate waits with
// the reason unsized with no reading, until a ruling admits it. A second remote gate waits the same way, and an unsized
// local gate is granted beside them on the host's reading. Then a box run that reports its work, its cost and the
// box's size is recorded, and the store tells the broker, as orreryd wires it to: the waiting gate is sized from that
// run and granted beside the others, since it now fits the box by its size.
func TestBrokerAdmitUnsizedRemoteGatesWaitForARulingUntilSized(t *testing.T) {
	s := openStore(t)
	remote := []string{"remote-check"}
	notKilled := false
	if _, err := s.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: store.ProcessRunStepGate, Repository: fitProject, Argv: remote, Host: testHost,
		Machine: fitBox + "/64", RunUsec: 9_000_000, Cost: &store.GateCost{CPUUsec: 5_000_000, PeakBytes: 500},
		Killed: &notKilled, Ended: fixedNow(),
	}); err != nil {
		t.Fatalf("RecordProcessRun of the box run before the release: %v", err)
	}
	hosts := newAdmitHosts()
	hosts.set(testHost, admitState(admitMemory, 0))
	var calls []expectCall
	b, ends := fitBroker(t, s, hosts, expectFromStore(s, &calls), nil, nil)
	s.OnProcessRunRecorded(func(run store.ProcessRun) { b.CommandRecorded(run.Repository, run.Argv) })
	def := awakePool(t, "fleet", 3, "m1", "m2", "m3")

	first := fitQueue(t.Context(), t, b, ends, fitRequest(def, "a", remote...))
	wantRuns(t, b, "on a box with no reading and no stored size")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitNoReading || waiter.Expected != (Expectation{Machine: fitBox}) {
		t.Fatalf("waiter = %+v, want it unsized, judged on %s and waiting for a ruling", waiter, fitBox)
	}
	ruling := AdmitRuling{Request: b.Board(testHost).Waiting[0].Request, Maker: "warden", Reason: "the box is idle"}
	if err := b.Admit([]AdmitRuling{ruling}); err != nil {
		t.Fatalf("Admit: %v", err)
	}
	awaitGrant(t, first)
	awaitQuiet(b, ends)
	wantRuns(t, b, "once a ruling admitted it on the box", "a")
	second := fitQueue(t.Context(), t, b, ends, fitRequest(def, "b", remote...))
	wantRuns(t, b, "while the second unsized gate has no ruling", "a")
	if waiter := soleWaiter(t, b); waiter.Reason != WaitNoReading || waiter.Expected != (Expectation{Machine: fitBox}) {
		t.Fatalf("waiter = %+v, want it unsized, judged on %s and waiting for a ruling", waiter, fitBox)
	}
	fitQueue(t.Context(), t, b, ends, fitRequest(def, "l", "local-check"))
	wantRuns(t, b, "with the local gate judged by the host's reading", "a", "l")

	idle, held := 50.0, int64(0)
	if _, err := s.RecordProcessRun(t.Context(), store.ProcessRun{
		Kind: store.ProcessRunStepGate, Repository: fitProject, Argv: remote, Host: testHost,
		Machine: fitBox + "/64", RunUsec: 9_000_000, WorkUsec: 2_000_000,
		Cost:   &store.GateCost{CPUUsec: 48_000_000, PeakBytes: 8 << 30},
		Killed: &notKilled, Ended: fixedNow().Add(time.Second), MachineCPUs: fitBoxCPUs, MachineMemBytes: fitBoxMem,
		MachineLoadStart: &idle, MachineLoadEnd: &idle, HeldUsec: &held,
	}); err != nil {
		t.Fatalf("RecordProcessRun of the box run after the release: %v", err)
	}
	granted := second.next(t).Grant
	want := Expectation{
		PeakBytes: 8 << 30, CPUUsec: 48_000_000, RunUsec: 9_000_000, WorkUsec: 2_000_000, Measured: true,
		Machine: fitBox,
	}
	if granted == nil || granted.Expected != want {
		t.Fatalf("grant = %+v, want the waiting gate granted at %+v", granted, want)
	}
	wantRuns(t, b, "once a box run reported its size", "a", "b", "l")
}
