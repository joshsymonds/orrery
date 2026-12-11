package enginehost

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/store"
)

// The names of the machine loss tests: the runner their gates are sent through, the class of instances that runner reaches,
// the variable it names the machine in, the fixed class of a fixed host, and the epic the gates run for.
const (
	lostRunner     = "alpha"
	lostClass      = "gates"
	lostFixedClass = "fixed-class"
	lostMachineEnv = "GATE_MACHINE"
	lostEpic       = "lost-epic"
)

// lostFleet is the grants broker of the machine loss tests. It is the PoolCommands the gates acquire grants from, and the
// MachineBroker a MachineLoss asks. Each Acquire is granted on the next place of placements, in arrival order, and holds its
// grant until its call's context ends. StopRun sends its ruling to the call it names, as the broker does. MachineGone returns
// the granted runs on the machine, and MachineLost, Status and the stops are recorded for the test to read.
type lostFleet struct {
	classes []hosts.Class
	granted chan string

	mu         sync.Mutex
	placements []grants.Candidate
	requests   []grants.Request
	calls      map[string]func(grants.Event) error
	placed     map[string]grants.Candidate
	stops      []grants.RunStop
	gone       []string
	lost       []lostReport
}

// lostReport is one MachineLost call: the machine and the runs it was given.
type lostReport struct {
	machine string
	runs    []string
}

// newLostFleet returns a fleet whose classes are classes and whose grants are placed on placements in order. A grant past the
// placements is placed on no place, which runs its gate on this machine.
func newLostFleet(classes []hosts.Class, placements ...grants.Candidate) *lostFleet {
	return &lostFleet{
		classes: classes, granted: make(chan string, 16), placements: placements,
		calls: make(map[string]func(grants.Event) error), placed: make(map[string]grants.Candidate),
	}
}

// Acquire records req, grants it on the next place, and holds the grant until its call's context ends.
func (f *lostFleet) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	id := fmt.Sprintf("grant-%d", len(f.requests))
	var placed grants.Candidate
	if len(f.placements) > 0 {
		placed, f.placements = f.placements[0], f.placements[1:]
	}
	f.calls[id] = send
	f.placed[id] = placed
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.calls, id)
		delete(f.placed, id)
		f.mu.Unlock()
	}()
	grant := grants.Grant{ID: id, Members: fakeGateMembers(req.Needs), Placed: placed}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	f.granted <- id
	<-ctx.Done()
	return ctx.Err()
}

// Status returns the classes the fleet was given, and nothing else.
func (f *lostFleet) Status() grants.Status {
	return grants.Status{Classes: f.classes}
}

// Hold places no hold: the machine loss tests hold no member.
func (f *lostFleet) Hold(context.Context, string, string) error {
	return nil
}

// Free ends no hold: the machine loss tests hold no member.
func (f *lostFleet) Free(context.Context, string, string) error {
	return nil
}

// MachineGone returns the granted runs placed on machine, in grant id order, and records the machine as gone.
func (f *lostFleet) MachineGone(machine string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gone = append(f.gone, machine)
	var runs []string
	for id, placed := range f.placed {
		if placed.Machine == machine {
			runs = append(runs, id)
		}
	}
	slices.Sort(runs)
	return runs
}

// MachineLost records the runs a lost machine was given.
func (f *lostFleet) MachineLost(machine string, runs []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lost = append(f.lost, lostReport{machine: machine, runs: slices.Clone(runs)})
}

// StopRun records the ruling and sends it to the call of the granted run it names. A run with no call is not running.
func (f *lostFleet) StopRun(ruling grants.RunStop) error {
	f.mu.Lock()
	send, ok := f.calls[ruling.Grant]
	f.stops = append(f.stops, ruling)
	f.mu.Unlock()
	if !ok {
		return fmt.Errorf("grant %s: %w", ruling.Grant, grants.ErrNotRunning)
	}
	return send(grants.Event{Ruled: &ruling})
}

// awaitGranted waits for the next grant the fleet makes, and returns its id.
func (f *lostFleet) awaitGranted() string {
	return <-f.granted
}

// queuedRequests returns the requests the fleet acquired, in order.
func (f *lostFleet) queuedRequests() []grants.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// goneMachines returns the machines MachineGone was called for, in order.
func (f *lostFleet) goneMachines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.gone)
}

// lostReports returns the MachineLost calls, in order.
func (f *lostFleet) lostReports() []lostReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lost)
}

// stopsSent returns the rulings the fleet was asked to stop runs with, in order.
func (f *lostFleet) stopsSent() []grants.RunStop {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.stops)
}

// lostRoutes returns the routes of the machine loss tests' gates: a runner that runs the argv behind its own, and reads the
// machine it runs on from lostMachineEnv, and that reaches class.
func lostRoutes(class string) []grants.Route {
	return []grants.Route{{
		Runner: lostRunner, Argv: []string{"/bin/sh", "-c", `exec "$@"`, lostRunner}, MachineEnv: lostMachineEnv,
		Classes: []string{class},
	}}
}

// lostGateRow is the fleet host of the instance gates-1 that the machine loss tests start with: live of the class gates, with
// the size of an 8-CPU machine, listed at the first list.
func lostGateRow() store.FleetHost {
	return store.FleetHost{
		Name: "gates-1", Class: lostClass, State: store.FleetHostLive, CPUs: 8, MemBytes: 16 << 30,
		Listed: machineListedAt(),
	}
}

// lostInstance returns the place of the instance gates-1 of the class gates, which the runner alpha reaches.
func lostInstance() grants.Candidate {
	const name = "gates-1"
	return grants.Candidate{
		Machine: name, Runner: lostRunner, Address: name + ".example", Class: lostClass, Instance: name,
	}
}

// lostFixed returns the place of the fixed host of the class lostFixedClass, which the runner alpha reaches.
func lostFixed(host string) grants.Candidate {
	return grants.Candidate{Machine: host, Runner: lostRunner, Address: host + ".example", Class: lostFixedClass}
}

// lostRequest returns the request a machine loss test's gate queues: a step gate that may run on the routes it is given.
func lostRequest(routes []grants.Route) grants.Request {
	return grants.Request{
		Project: "orrery", Kind: grants.KindStepGate, Epic: lostEpic, Needs: []grants.Need{{Pool: "gate", Count: 1}},
		Command: []string{"lost-gate"}, Routes: routes,
	}
}

// lostWaitArgv is the argv of a gate that waits on the fifo named by WAIT when it runs on a machine. It exits 0 on this machine.
func lostWaitArgv() []string {
	return []string{"/bin/sh", "-c", `if [ -n "$GATE_MACHINE" ]; then read line < "$WAIT"; fi; exit 0`}
}

// lostExitArgv is the argv of a gate that exits 75 on a machine, as a machine that is gone does. It exits 0 on this machine.
func lostExitArgv() []string {
	return []string{"/bin/sh", "-c", `if [ -n "$GATE_MACHINE" ]; then exit 75; fi; exit 0`}
}

// lostFifo returns the path of a named pipe in a test directory. A gate that reads it blocks until a writer opens it, so the gate
// runs until its holder is stopped.
func lostFifo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wait")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("mkfifo %s: %v", path, err)
	}
	return path
}

// lostGate returns the gate run of the machine loss tests: argv, with environ, on this machine, judged by loss, and entered in
// ledger.
func lostGate(t *testing.T, argv, environ []string, loss *MachineLoss, ledger *placeLedger) gateRun {
	t.Helper()
	return gateRun{
		Argv: argv, Dir: t.TempDir(), Limit: time.Minute, Environ: environ, Host: gateTestHost(),
		StateDir: gateShortStateDir(t), Ledger: gateLedger{ledger: ledger}, Lost: loss,
		Run: store.ProcessRun{Epic: lostEpic, Output: "machine loss test"},
	}
}

// lostOutcome is what a gate run returned.
type lostOutcome struct {
	result gateResult
	err    error
}

// lostRunAsync runs the gate run of req and run on its own goroutine, and returns the channel its outcome is sent on.
func lostRunAsync(ctx context.Context, pools PoolCommands, req grants.Request, run gateRun) <-chan lostOutcome {
	out := make(chan lostOutcome, 1)
	go func() {
		result, err := runGrantedGate(ctx, pools, req, run)
		out <- lostOutcome{result: result, err: err}
	}()
	return out
}

// lostPair runs the gate that waits on a machine first, and then the gate that exits 75 on a machine, each on routes under a
// grant the fleet places. It returns the waiting gate's outcome and the exiting gate's. The waiting gate is granted as grant-1
// and holds its place until its holder is stopped.
func lostPair(
	t *testing.T, fleet *lostFleet, loss *MachineLoss, ledger *placeLedger, routes []grants.Route,
) (lostOutcome, lostOutcome) {
	t.Helper()
	waiting := lostRunAsync(t.Context(), fleet, lostRequest(routes),
		lostGate(t, lostWaitArgv(), gateEnv("WAIT="+lostFifo(t)), loss, ledger))
	if got := fleet.awaitGranted(); got != "grant-1" {
		t.Fatalf("first grant = %s, want grant-1 for the waiting gate", got)
	}
	exiting := lostRunAsync(t.Context(), fleet, lostRequest(routes),
		lostGate(t, lostExitArgv(), gateEnv(), loss, ledger))
	return <-waiting, <-exiting
}

// checkLostRequeued checks the requests a lost machine's runs were queued with: the two first requests, then each run's
// queued again as a first run, with no grant named to reclaim.
func checkLostRequeued(t *testing.T, fleet *lostFleet, want int) {
	t.Helper()
	requests := fleet.queuedRequests()
	if len(requests) != want {
		t.Fatalf("requests = %d, want %d", len(requests), want)
	}
	for i, req := range requests {
		if req.GrantID != "" {
			t.Errorf("request %d names grant %q to reclaim, want a first run", i+1, req.GrantID)
		}
	}
}

// checkLostReport checks that the fleet's one MachineLost call named machine, with the runs given.
func checkLostReport(t *testing.T, fleet *lostFleet, machine string, runs ...string) {
	t.Helper()
	got := fleet.lostReports()
	if len(got) != 1 || got[0].machine != machine || !slices.Equal(got[0].runs, runs) {
		t.Fatalf("machine lost reports = %+v, want %s lost with %v", got, machine, runs)
	}
}

// checkLostEnded checks that both gates ended with their own result, exit 0, and no error.
func checkLostEnded(t *testing.T, outcomes ...lostOutcome) {
	t.Helper()
	for i, out := range outcomes {
		if out.err != nil {
			t.Fatalf("gate %d error = %v, want none", i, out.err)
		}
		if out.result.Exit != 0 {
			t.Errorf("gate %d exit = %d, want the rerun's 0", i, out.result.Exit)
		}
	}
}

// checkLostNoEnvironmentRecord checks that no process run the ledger kept ended with store.EnvironmentExit: the lost ends are not
// entered as failures.
func checkLostNoEnvironmentRecord(t *testing.T, ledger *placeLedger) {
	t.Helper()
	for _, run := range ledger.recorded() {
		if run.Exit != nil && *run.Exit == store.EnvironmentExit {
			t.Errorf("process run %+v recorded the lost environment exit, want none", run)
		}
	}
}

// TestMachineLostUnlistedInstanceQueuesRunsAgain checks that an environment exit on an instance the class's list does not name
// marks the instance gone in the store, and stops the other run granted on it through its holder. Each run is queued again as a
// first run, with no grant to reclaim, and no failure is recorded: the exit is not judged, so the gates return the reruns' exit 0.
// The Warden is woken with the run the machine carried, and the stop names the machine.
func TestMachineLostUnlistedInstanceQueuesRunsAgain(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, lostGateRow())
	f.list(t, "")
	fleet := newLostFleet([]hosts.Class{f.class}, lostInstance(), lostInstance())
	loss := &MachineLoss{Lister: f.reconcile.Lister, Store: f.store, Broker: fleet}
	ledger := &placeLedger{}
	exited, waited := lostPair(t, fleet, loss, ledger, lostRoutes(lostClass))
	checkLostEnded(t, waited, exited)
	checkLostRequeued(t, fleet, 4)
	if got := fleet.goneMachines(); !slices.Equal(got, []string{"gates-1"}) {
		t.Fatalf("machines gone = %v, want gates-1", got)
	}
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostGone {
		t.Fatalf("gates-1 in the store = %s, want gone", got)
	}
	checkLostReport(t, fleet, "gates-1", "grant-1")
	stops := fleet.stopsSent()
	if len(stops) != 1 || stops[0].Grant != "grant-1" || !stops[0].End {
		t.Fatalf("stops = %+v, want one ruling that ends grant-1", stops)
	}
	checkLostNoEnvironmentRecord(t, ledger)
}

// TestMachineLostUnheardFixedHostQueuesRunsAgain checks that an environment exit on a fixed class's host whose node is not heard
// marks the host gone, and stops the other run granted on it through its holder. Each run is queued again as a first run, and no
// failure is recorded. The host has no fleet host, so the store holds nothing for it.
func TestMachineLostUnheardFixedHostQueuesRunsAgain(t *testing.T) {
	t.Parallel()
	st := epicTestStore(t)
	fixed := hosts.Class{Name: lostFixedClass, Hosts: []string{"fixed-box"}}
	fleet := newLostFleet([]hosts.Class{fixed}, lostFixed("fixed-box"), lostFixed("fixed-box"))
	loss := &MachineLoss{Store: st, Broker: fleet, Heard: func(string) bool { return false }}
	ledger := &placeLedger{}
	exited, waited := lostPair(t, fleet, loss, ledger, lostRoutes(lostFixedClass))
	checkLostEnded(t, waited, exited)
	checkLostRequeued(t, fleet, 4)
	if got := fleet.goneMachines(); !slices.Equal(got, []string{"fixed-box"}) {
		t.Fatalf("machines gone = %v, want fixed-box", got)
	}
	checkLostReport(t, fleet, "fixed-box", "grant-1")
	if rows, err := st.FleetHosts(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("fleet hosts = %+v, %v, want none for a fixed host", rows, err)
	}
	checkLostNoEnvironmentRecord(t, ledger)
}

// TestMachineLostListedInstanceGoesToTriage checks that an environment exit on an instance the class's list names is not a loss:
// the machine stays live, nothing is stopped or queued again, and the gate returns its exit 75 to be judged as it is.
func TestMachineLostListedInstanceGoesToTriage(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, lostGateRow())
	f.list(t, "gates-1\n")
	fleet := newLostFleet([]hosts.Class{f.class}, lostInstance())
	loss := &MachineLoss{Lister: f.reconcile.Lister, Store: f.store, Broker: fleet}
	out := <-lostRunAsync(t.Context(), fleet, lostRequest(lostRoutes(lostClass)),
		lostGate(t, lostExitArgv(), gateEnv(), loss, &placeLedger{}))
	if out.err != nil {
		t.Fatalf("gate error = %v, want none", out.err)
	}
	if out.result.Exit != store.EnvironmentExit {
		t.Fatalf("gate exit = %d, want the environment exit %d handed to triage",
			out.result.Exit, store.EnvironmentExit)
	}
	checkLostRequeued(t, fleet, 1)
	if got := fleet.goneMachines(); len(got) != 0 {
		t.Fatalf("machines gone = %v, want none for a listed instance", got)
	}
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostLive {
		t.Fatalf("gates-1 in the store = %s, want live", got)
	}
	if got := fleet.stopsSent(); len(got) != 0 {
		t.Fatalf("stops = %+v, want none", got)
	}
}

// TestMachineLostHeardFixedHostGoesToTriage checks that an environment exit on a fixed class's host whose node is heard is not a
// loss: nothing is marked gone or stopped, and the gate returns its exit 75 to be judged as it is.
func TestMachineLostHeardFixedHostGoesToTriage(t *testing.T) {
	t.Parallel()
	fixed := hosts.Class{Name: lostFixedClass, Hosts: []string{"fixed-box"}}
	fleet := newLostFleet([]hosts.Class{fixed}, lostFixed("fixed-box"))
	loss := &MachineLoss{Store: epicTestStore(t), Broker: fleet, Heard: func(string) bool { return true }}
	out := <-lostRunAsync(t.Context(), fleet, lostRequest(lostRoutes(lostFixedClass)),
		lostGate(t, lostExitArgv(), gateEnv(), loss, &placeLedger{}))
	if out.err != nil {
		t.Fatalf("gate error = %v, want none", out.err)
	}
	if out.result.Exit != store.EnvironmentExit {
		t.Fatalf("gate exit = %d, want the environment exit %d handed to triage",
			out.result.Exit, store.EnvironmentExit)
	}
	checkLostRequeued(t, fleet, 1)
	if got := fleet.goneMachines(); len(got) != 0 {
		t.Fatalf("machines gone = %v, want none for a heard host", got)
	}
}

// TestMachineLostFailingListJudgedAsToday checks that an environment exit on an instance whose class's list fails is judged as it
// is today: the list that cannot run does not make the machine gone, so the gate returns its exit 75 and nothing is stopped.
func TestMachineLostFailingListJudgedAsToday(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, lostGateRow())
	f.list(t, "")
	f.fail(t)
	fleet := newLostFleet([]hosts.Class{f.class}, lostInstance())
	loss := &MachineLoss{Lister: f.reconcile.Lister, Store: f.store, Broker: fleet}
	out := <-lostRunAsync(t.Context(), fleet, lostRequest(lostRoutes(lostClass)),
		lostGate(t, lostExitArgv(), gateEnv(), loss, &placeLedger{}))
	if out.err != nil {
		t.Fatalf("gate error = %v, want none", out.err)
	}
	if out.result.Exit != store.EnvironmentExit {
		t.Fatalf("gate exit = %d, want the environment exit %d handed to triage",
			out.result.Exit, store.EnvironmentExit)
	}
	checkLostRequeued(t, fleet, 1)
	if got := fleet.goneMachines(); len(got) != 0 {
		t.Fatalf("machines gone = %v, want none while the list fails", got)
	}
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostLive {
		t.Fatalf("gates-1 in the store = %s, want live while the list fails", got)
	}
}

// TestMachineLostRetiredInstanceRunsQueuedAgain checks that MachineGone, the entry point the Warden's retire calls, queues the
// runs of a retired instance again the same way a lost machine's are: the instance is marked gone, its run is stopped through its
// holder and queued again as a first run, and the Warden is woken with it.
func TestMachineLostRetiredInstanceRunsQueuedAgain(t *testing.T) {
	t.Parallel()
	f := newListFixture(t, lostGateRow())
	f.list(t, "")
	fleet := newLostFleet([]hosts.Class{f.class}, lostInstance())
	loss := &MachineLoss{Lister: f.reconcile.Lister, Store: f.store, Broker: fleet}
	ledger := &placeLedger{}
	waiting := lostRunAsync(t.Context(), fleet, lostRequest(lostRoutes(lostClass)),
		lostGate(t, lostWaitArgv(), gateEnv("WAIT="+lostFifo(t)), loss, ledger))
	if got := fleet.awaitGranted(); got != "grant-1" {
		t.Fatalf("grant = %s, want grant-1", got)
	}
	if err := loss.MachineGone(t.Context(), "gates-1", "the Warden retired it"); err != nil {
		t.Fatalf("MachineGone: %v", err)
	}
	out := <-waiting
	checkLostEnded(t, out)
	checkLostRequeued(t, fleet, 2)
	if got := f.rows(t)["gates-1"].State; got != store.FleetHostGone {
		t.Fatalf("gates-1 in the store = %s, want gone", got)
	}
	checkLostReport(t, fleet, "gates-1", "grant-1")
	checkLostNoEnvironmentRecord(t, ledger)
}

// TestMachineLostLocalExitJudgedAsToday checks that an environment exit of a run that ran on this machine, placed on no runner, is
// not judged for a loss: no machine is marked gone or stopped, and the gate returns its exit 75.
func TestMachineLostLocalExitJudgedAsToday(t *testing.T) {
	t.Parallel()
	fleet := newLostFleet([]hosts.Class{{Name: lostClass, Launcher: "ultraviolet", Launch: []string{"launch-gate"}}})
	loss := &MachineLoss{Store: epicTestStore(t), Broker: fleet, Heard: func(string) bool { return false }}
	out := <-lostRunAsync(t.Context(), fleet, lostRequest(lostRoutes(lostClass)),
		lostGate(t, []string{"/bin/sh", "-c", "exit 75"}, gateEnv(), loss, &placeLedger{}))
	if out.err != nil {
		t.Fatalf("gate error = %v, want none", out.err)
	}
	if out.result.Exit != store.EnvironmentExit {
		t.Fatalf("gate exit = %d, want the environment exit %d", out.result.Exit, store.EnvironmentExit)
	}
	checkLostRequeued(t, fleet, 1)
	if got := fleet.goneMachines(); len(got) != 0 {
		t.Fatalf("machines gone = %v, want none for a run on this machine", got)
	}
}
