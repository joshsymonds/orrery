package enginehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/redact"
	"github.com/joshsymonds/orrery/internal/store"
)

// commandHostName is the engine host the command runs of these tests are asked of, which runs them on this machine.
const commandHostName = "local"

// commandCaller is the caller the command runs of these tests are asked by.
const commandCaller = "orrery-test"

// commandRunLimit is the limit the command runs of these tests are given. The limit test reaches it by its limit signal instead.
const commandRunLimit = time.Minute

// commandTestTime returns the clock the command runs of these tests read, so their times are fixed.
func commandTestTime() time.Time {
	return time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
}

// commandProjectRunner is the project file of the fixed-class placed tests: one runner that reaches the fixed class and reads its
// machine from GATE_MACHINE, and runs the argv behind it. It is the route lostRoutes gives the fixed class.
const commandProjectRunner = `[[release.runners]]
name = "alpha"
argv = ["/bin/sh", "-c", "exec \"$@\"", "alpha"]
note = "Runs the argv behind it on a fixed host."
machines = ["fixed-class"]
machine_env = "GATE_MACHINE"
`

// commandFixedHost is the fixed host the lost-machine test's runs are placed on.
const commandFixedHost = "queued-box"

// commandObserved is one event a command run published, with the row id of its run.
type commandObserved struct {
	id int64
	ev CommandEvent
}

// commandFixture is a CommandRuns over a real store, on pools, whose events are read in the order the runs publish them.
type commandFixture struct {
	t      *testing.T
	st     *store.Store
	runs   *CommandRuns
	events chan commandObserved
}

// newCommandFixture returns a CommandRuns over a fresh store, granting its gates on pools. limit is the FIFO whose opening
// reaches each run's limit, or empty for a run that has none to reach.
func newCommandFixture(t *testing.T, pools PoolCommands, limit string) *commandFixture {
	t.Helper()
	f := &commandFixture{
		t:      t,
		st:     openTestStore(t, filepath.Join(t.TempDir(), "orrery.db")),
		events: make(chan commandObserved, 64),
	}
	f.runs = NewCommandRuns(CommandRunsConfig{
		Store:        f.st,
		Pools:        pools,
		Hosts:        hostexec.Map{commandHostName: hostexec.NewLocal()},
		GateStateDir: gateShortStateDir(t),
		Environ:      startingGateEnviron(t),
		Now:          commandTestTime,
		observe:      func(id int64, ev CommandEvent) { f.events <- commandObserved{id: id, ev: ev} },
		limitSignal:  limit,
	})
	return f
}

// add stores a queued command run of argv, from dir of repository, which executes runArgv for at most commandRunLimit, and
// returns it with its row id.
func (f *commandFixture) add(runArgv, argv []string, dir, repository string) store.CommandRun {
	f.t.Helper()
	run := store.CommandRun{
		Caller: commandCaller, Host: commandHostName, Dir: dir, Repository: repository, Argv: argv, Run: runArgv,
		Limit: commandRunLimit, State: store.CommandQueued, Created: commandTestTime(),
	}
	id, err := f.st.AddCommandRun(f.t.Context(), run)
	if err != nil {
		f.t.Fatalf("AddCommandRun: %v", err)
	}
	run.ID = id
	return run
}

// launchAsync launches run on its own goroutine, and returns the channel its launch returns on.
func (f *commandFixture) launchAsync(run store.CommandRun) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- f.runs.launch(f.t.Context(), run)
	}()
	return done
}

// next waits for the next event a command run publishes, and returns it.
func (f *commandFixture) next() commandObserved {
	f.t.Helper()
	select {
	case ev := <-f.events:
		return ev
	case <-f.t.Context().Done():
		f.t.Fatal("no command run event before the test ended")
		return commandObserved{}
	}
}

// stored returns the command run of run as the store holds it.
func (f *commandFixture) stored(run store.CommandRun) store.CommandRun {
	f.t.Helper()
	got, err := f.st.CommandRunByID(f.t.Context(), run.ID)
	if err != nil {
		f.t.Fatalf("CommandRunByID %d: %v", run.ID, err)
	}
	return got
}

// commandWaitPools is a PoolCommands whose request queues at place 1 of the gate pool, waiting for memory, on a machine the board
// names. It is granted only once release is closed, and holds the grant until its call's context ends.
type commandWaitPools struct {
	release chan struct{}

	mu      sync.Mutex
	waiting bool
	waiter  grants.WaiterStatus
}

// Acquire queues req at place 1, then grants it once release is closed.
func (p *commandWaitPools) Acquire(ctx context.Context, req grants.Request, send func(grants.Event) error) error {
	p.mu.Lock()
	p.waiting = true
	p.waiter = grants.WaiterStatus{
		Position: 1, Project: req.Project, Command: req.Command, Count: 1, Since: commandTestTime(),
		Reason: grants.WaitMemory,
		Expected: grants.Expectation{
			PeakBytes: 3 << 30, CPUUsec: 2_000_000, WorkUsec: 1_000_000, Measured: true, Machine: "box",
		},
	}
	p.mu.Unlock()
	if err := send(grants.Event{Position: 1}); err != nil {
		return err
	}
	select {
	case <-p.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	p.mu.Lock()
	p.waiting = false
	p.mu.Unlock()
	grant := grants.Grant{ID: "grant-wait", Members: fakeGateMembers(req.Needs)}
	if err := send(grants.Event{Grant: &grant}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

// Status is the board while the request waits: the waiter at its place, and nothing once it is granted.
func (p *commandWaitPools) Status() grants.Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.waiting {
		return grants.Status{}
	}
	return grants.Status{Pools: []grants.PoolStatus{{
		Name: gates.DefaultPool, Cap: 1, Waiters: []grants.WaiterStatus{p.waiter},
	}}}
}

// Hold places no hold: the command run tests hold no member.
func (p *commandWaitPools) Hold(context.Context, string, string) error {
	return nil
}

// Free ends no hold: the command run tests hold no member.
func (p *commandWaitPools) Free(context.Context, string, string) error {
	return nil
}

// TestCommandRunAdmissionRequestsOneGateMember checks that a command run queues a grant request of kind command for one member of
// the gate pool, carrying its own argv, its ref and its repository. The run ends on its own, exit 0, once the grant holds.
func TestCommandRunAdmissionRequestsOneGateMember(t *testing.T) {
	t.Parallel()
	pools := &placePools{}
	f := newCommandFixture(t, pools, "")
	argv := []string{"/bin/sh", "-c", "echo ran"}
	run := f.add(argv, argv, t.TempDir(), "")
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	requested := pools.requested()
	if len(requested) != 1 {
		t.Fatalf("requests = %d, want one", len(requested))
	}
	req := requested[0]
	if req.Kind != grants.KindCommand {
		t.Errorf("kind = %q, want %q", req.Kind, grants.KindCommand)
	}
	if want := []grants.Need{{Pool: gates.DefaultPool, Count: 1}}; !slices.Equal(req.Needs, want) {
		t.Errorf("needs = %+v, want one member of the gate pool", req.Needs)
	}
	if !slices.Equal(req.Command, argv) {
		t.Errorf("command = %v, want the command's own argv %v", req.Command, argv)
	}
	if want := commandRunID(run.ID); req.Ref != want {
		t.Errorf("ref = %q, want %q", req.Ref, want)
	}
	if req.Repository != "" {
		t.Errorf("repository = %q, want none outside a work tree", req.Repository)
	}
}

// TestCommandRunAdmissionWaitsWithReasonThenLaunches checks that a run whose machine has no room queues with the reason and the
// machine the board gives it, the cores and memory it was sized at, and that it launches once it is granted, and records that.
func TestCommandRunAdmissionWaitsWithReasonThenLaunches(t *testing.T) {
	t.Parallel()
	pools := &commandWaitPools{release: make(chan struct{})}
	f := newCommandFixture(t, pools, "")
	argv := []string{"/bin/sh", "-c", "echo waited"}
	run := f.add(argv, argv, t.TempDir(), "")
	done := f.launchAsync(run)

	queued := f.next()
	if queued.ev.Queued == nil {
		t.Fatalf("first event = %+v, want the queued state", queued.ev)
	}
	want := CommandQueued{CPUs: 2, MemoryBytes: 3 << 30, Machine: "box", Reason: string(grants.WaitMemory)}
	if got := *queued.ev.Queued; got != want {
		t.Errorf("queued = %+v, want %+v", got, want)
	}
	close(pools.release)

	running := f.next()
	if running.ev.Running == nil || running.ev.Running.Machine != commandHostName {
		t.Fatalf("second event = %+v, want running on %s", running.ev, commandHostName)
	}
	if err := <-done; err != nil {
		t.Fatalf("launch: %v", err)
	}
	if got := f.stored(run); got.State != store.CommandEnded || got.End.State != commandExited || got.End.Exit != 0 {
		t.Errorf("stored run = state %s end %+v, want ended exited 0", got.State, got.End)
	}
}

// TestCommandRunAdmissionSizedFromEarlierRun checks that a command run's grant request carries the argv of its own earlier
// command run, and that the earlier run is recorded as a run of kind command under the command key sizing reads it by.
func TestCommandRunAdmissionSizedFromEarlierRun(t *testing.T) {
	t.Parallel()
	pools := &placePools{}
	f := newCommandFixture(t, pools, "")
	dir := t.TempDir()
	argv := []string{"/bin/sh", "-c", "echo sized"}
	first := f.add(argv, argv, dir, "")
	if err := f.runs.launch(t.Context(), first); err != nil {
		t.Fatalf("launch first: %v", err)
	}
	requested := pools.requested()
	if len(requested) != 1 {
		t.Fatalf("requests = %d, want one", len(requested))
	}
	// The sizing of the second run reads the newest run of its command key, which must be the first run.
	earlier, err := f.st.CommandRuns(t.Context(), requested[0].Project, store.CommandKey(argv, dir), 1)
	if err != nil {
		t.Fatalf("CommandRuns: %v", err)
	}
	if len(earlier) != 1 || earlier[0].Kind != string(grants.KindCommand) ||
		earlier[0].Output != "command "+commandRunID(first.ID) {
		t.Fatalf("earlier runs = %+v, want the first command run of kind command", earlier)
	}
	second := f.add(argv, argv, dir, "")
	if err := f.runs.launch(t.Context(), second); err != nil {
		t.Fatalf("launch second: %v", err)
	}
	requested = pools.requested()
	if len(requested) != 2 {
		t.Fatalf("requests = %d, want two", len(requested))
	}
	for i, req := range requested {
		if req.Kind != grants.KindCommand || !slices.Equal(req.Command, argv) {
			t.Errorf("request %d = kind %q command %v, want a command run of %v", i, req.Kind, req.Command, argv)
		}
	}
}

// TestCommandRunPlacedRunsRunnerArgvBeforeEnvironment checks that a run sent to another machine carries the routes of the project's
// runners, and runs the runner's argv, then the environment, then the argv, with the runner's machine variable set to the place.
func TestCommandRunPlacedRunsRunnerArgvBeforeEnvironment(t *testing.T) {
	t.Parallel()
	repo, _ := placeBase(t)
	pools := &placePools{placed: grants.Candidate{
		Machine: "fixed-box", Runner: "alpha", Address: "fixed-box.example", Class: "alpha-class",
	}}
	f := newCommandFixture(t, pools, "")
	argv := []string{"/bin/sh", "-c", `echo "ran $MARK"`}
	run := f.add(slices.Concat([]string{"/usr/bin/env", "MARK=here"}, argv), argv, repo, repo)
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	requested := pools.requested()
	if len(requested) != 1 || !slices.EqualFunc(requested[0].Routes, wantRoutes(), routesEqual) {
		t.Fatalf("requests = %+v, want one carrying the alpha and beta routes", requested)
	}
	got := f.stored(run)
	want := "runner alpha alpha=fixed-box.example beta=unset\nran here\n"
	if got.End.State != commandExited || string(got.End.Stdout) != want {
		t.Errorf("end = %+v, want exited with stdout %q", got.End, want)
	}
}

// TestCommandRunPlacedOutsideWorkTreeRunsOnItsHost checks that a run in a directory outside a git work tree has no routes, and runs
// on its own host with no runner's argv in front of its own.
func TestCommandRunPlacedOutsideWorkTreeRunsOnItsHost(t *testing.T) {
	t.Parallel()
	pools := &placePools{}
	f := newCommandFixture(t, pools, "")
	argv := []string{"/bin/sh", "-c", "echo own"}
	run := f.add(argv, argv, t.TempDir(), "")
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	requested := pools.requested()
	if len(requested) != 1 || len(requested[0].Routes) != 0 {
		t.Fatalf("requests = %+v, want one with no routes", requested)
	}
	got := f.stored(run)
	if got.Machine != commandHostName || string(got.End.Stdout) != "own\n" {
		t.Errorf(
			"run = machine %q stdout %q, want %s running its own argv",
			got.Machine,
			got.End.Stdout,
			commandHostName,
		)
	}
}

// TestCommandRunPlacedLostMachineQueuedAgain checks that a run whose gate ends with an environment exit on a fixed host that is not
// heard is queued again as a first run, each time it is placed on that host, and that it ends on its own once no place is left.
func TestCommandRunPlacedLostMachineQueuedAgain(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	stepGitTestCommit(t, repo, map[string]string{".orrery/project.toml": placeProject(commandProjectRunner)})
	fixed := hosts.Class{Name: lostFixedClass, Hosts: []string{commandFixedHost}}
	fleet := newLostFleet([]hosts.Class{fixed}, lostFixed(commandFixedHost), lostFixed(commandFixedHost))
	f := newCommandFixture(t, fleet, "")
	f.runs.cfg.Lost = &MachineLoss{Store: f.st, Broker: fleet, Heard: func(string) bool { return false }}
	argv := lostExitArgv()
	run := f.add(argv, argv, repo, repo)
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	checkLostRequeued(t, fleet, 3)
	if got := fleet.goneMachines(); !slices.Equal(got, []string{commandFixedHost, commandFixedHost}) {
		t.Fatalf("machines gone = %v, want %s twice", got, commandFixedHost)
	}
	if got := f.stored(run); got.End.State != commandExited || got.End.Exit != 0 {
		t.Errorf("end = %+v, want exited 0 once the reruns ran", got.End)
	}
}

// TestCommandRunPlacedProcessRunRecordedOnItsInstance checks that a run placed on an instance of a launched class is recorded as one
// process run of kind command, with the output of its command id, and the machine and instance it ran on.
func TestCommandRunPlacedProcessRunRecordedOnItsInstance(t *testing.T) {
	t.Parallel()
	repo, _ := placeBase(t)
	pools := &placePools{placed: grants.Candidate{
		Machine: "i-0abc", Runner: "alpha", Address: "i-0abc.example", Class: "alpha-class", Instance: "i-0abc",
	}}
	f := newCommandFixture(t, pools, "")
	argv := []string{"/bin/sh", "-c", "echo instance"}
	run := f.add(argv, argv, repo, repo)
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch: %v", err)
	}
	requested := pools.requested()
	if len(requested) != 1 {
		t.Fatalf("requests = %d, want one", len(requested))
	}
	recorded, err := f.st.ProcessRuns(t.Context(), requested[0].Project)
	if err != nil {
		t.Fatalf("ProcessRuns: %v", err)
	}
	if len(recorded) != 1 {
		t.Fatalf("process runs = %+v, want one", recorded)
	}
	got := recorded[0]
	if got.Kind != string(grants.KindCommand) || got.Output != "command "+commandRunID(run.ID) {
		t.Errorf("process run kind %q output %q, want kind command and output command %s", got.Kind, got.Output,
			commandRunID(run.ID))
	}
	if got.Machine != "i-0abc" || got.MachineInstance != "i-0abc" || got.Runner != "alpha" {
		t.Errorf("process run machine %q instance %q runner %q, want i-0abc, i-0abc and alpha",
			got.Machine, got.MachineInstance, got.Runner)
	}
	if !slices.Equal(got.Argv, argv) {
		t.Errorf("process run argv = %v, want the command's own %v", got.Argv, argv)
	}
}

// TestCommandRunPlacedStreamOffsets checks that a placed command run whose stdout and stderr each outgrow the tail a run keeps is
// stored with each stream's newest bytes and the offset of its first stored byte, and that a short run is stored with offsets 0.
func TestCommandRunPlacedStreamOffsets(t *testing.T) {
	t.Parallel()
	repo, _ := placeBase(t)
	pools := &placePools{placed: grants.Candidate{
		Machine: "fixed-box", Runner: "alpha", Address: "fixed-box.example", Class: "alpha-class",
	}}
	f := newCommandFixture(t, pools, "")

	// The runner writes its line to stdout before its argv runs, so each stream starts with what the run writes first. The
	// argv writes 11000 lines of 101 bytes on each stream, which is more than the tail a run keeps of a stream.
	const runnerLine = "runner alpha alpha=fixed-box.example beta=unset\n"
	const lines = 11000
	long := []string{"/bin/sh", "-c",
		`i=0; while [ $i -lt 11000 ]; do printf 'o%099d\n' $i; printf 'e%099d\n' $i >&2; i=$((i+1)); done`}
	var stdout, stderr strings.Builder
	stdout.WriteString(runnerLine)
	for i := range lines {
		fmt.Fprintf(&stdout, "o%099d\n", i)
		fmt.Fprintf(&stderr, "e%099d\n", i)
	}
	run := f.add(long, long, repo, repo)
	if err := f.runs.launch(t.Context(), run); err != nil {
		t.Fatalf("launch long: %v", err)
	}
	got := f.stored(run)
	if got.End.State != commandExited {
		t.Fatalf("long run end = state %s reason %q, want exited", got.End.State, got.End.Reason)
	}
	checkStreamTail(t, "stdout", got.End.Stdout, got.End.StdoutFrom, stdout.String())
	checkStreamTail(t, "stderr", got.End.Stderr, got.End.StderrFrom, stderr.String())

	short := []string{"/bin/sh", "-c", "echo out; echo err >&2"}
	shortRun := f.add(short, short, repo, repo)
	if err := f.runs.launch(t.Context(), shortRun); err != nil {
		t.Fatalf("launch short: %v", err)
	}
	gotShort := f.stored(shortRun)
	if want := runnerLine + "out\n"; string(gotShort.End.Stdout) != want || gotShort.End.StdoutFrom != 0 {
		t.Errorf("short run stdout = %q from %d, want %q from 0", gotShort.End.Stdout, gotShort.End.StdoutFrom, want)
	}
	if string(gotShort.End.Stderr) != "err\n" || gotShort.End.StderrFrom != 0 {
		t.Errorf("short run stderr = %q from %d, want \"err\\n\" from 0", gotShort.End.Stderr, gotShort.End.StderrFrom)
	}
}

// checkStreamTail checks that stored is the stored tail of a stream whose whole output is stream: the newest commandRunTail bytes
// of it, as redaction cuts a full tail, and that from is the offset of stored's first byte, the stream's bytes less stored's.
func checkStreamTail(t *testing.T, name string, stored []byte, from int64, stream string) {
	t.Helper()
	if len(stream) <= commandRunTail {
		t.Fatalf("%s holds %d bytes, want more than the tail of %d", name, len(stream), commandRunTail)
	}
	if want := redact.CutTail(stream[len(stream)-commandRunTail:]); string(stored) != want {
		t.Errorf("%s tail holds %d bytes, want the newest %d of the stream as redaction cuts them, %d bytes",
			name, len(stored), commandRunTail, len(want))
	}
	if want := int64(len(stream) - len(stored)); from != want {
		t.Errorf("%s offset = %d, want %d: the stream's %d bytes less the tail's %d",
			name, from, want, len(stream), len(stored))
	}
}

// TestCommandStopEndsRunStopped checks that Stop ends a running command run as stopped with its reason: its holder stops the child,
// and Stop returns once the end is recorded.
func TestCommandStopEndsRunStopped(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	// The child reads a FIFO nothing writes to, so it runs until its holder stops it.
	argv := []string{"/bin/sh", "-c", `read line < "$0"`, lostFifo(t)}
	run := f.add(argv, argv, t.TempDir(), "")
	done := f.launchAsync(run)
	if running := f.next(); running.ev.Running == nil {
		t.Fatalf("first event = %+v, want running", running.ev)
	}
	if err := f.runs.Stop(t.Context(), commandRunID(run.ID), "the owner asked"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("launch: %v", err)
	}
	got := f.stored(run)
	if got.State != store.CommandEnded || got.End.State != commandStopped || got.End.Reason != "the owner asked" {
		t.Errorf("stored run = state %s end %+v, want ended stopped with the reason", got.State, got.End)
	}
}

// TestCommandStopLimitEndsRunLimit checks that a run that reaches its limit while it runs ends as limit, and that its gate is killed
// at the limit.
func TestCommandStopLimitEndsRunLimit(t *testing.T) {
	t.Parallel()
	limit := gateLimitFIFO(t)
	f := newCommandFixture(t, &placePools{}, limit)
	argv := []string{"/bin/sh", "-c", `read line < "$0"`, lostFifo(t)}
	run := f.add(argv, argv, t.TempDir(), "")
	done := f.launchAsync(run)
	if running := f.next(); running.ev.Running == nil {
		t.Fatalf("first event = %+v, want running", running.ev)
	}
	gateSignalLimit(t, limit)
	if err := <-done; err != nil {
		t.Fatalf("launch: %v", err)
	}
	got := f.stored(run)
	if got.End.State != commandLimit || got.End.Reason != commandLimitReason {
		t.Errorf("end = %+v, want limit with reason %q", got.End, commandLimitReason)
	}
}

// TestCommandStopUnknownIDIsNotFound checks that Stop answers an id that names no command run with ErrCommandNotFound.
func TestCommandStopUnknownIDIsNotFound(t *testing.T) {
	t.Parallel()
	f := newCommandFixture(t, &placePools{}, "")
	for _, id := range []string{"c999", "c0", "c", "x1"} {
		if err := f.runs.Stop(t.Context(), id, "gone"); !errors.Is(err, ErrCommandNotFound) {
			t.Errorf("Stop(%q) = %v, want ErrCommandNotFound", id, err)
		}
	}
}
