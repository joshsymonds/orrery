package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// The epics the drive tests run. driveHeld runs on the held host, whose calls the test holds; the other two run on the
// local host, which answers at once.
const (
	driveHeld  = "orrery-1a2b3c4/held-epic"
	driveFlowB = "orrery-1a2b3c4/flow-b"
	driveFlowC = "orrery-1a2b3c4/flow-c"
	heldHost   = "held"
)

// Compile-time check that driveChecks is the Checks a Runner takes.
var _ Checks = (*driveChecks)(nil)

// errHostUnreachable is what a gatedHost's failing call returns.
var errHostUnreachable = errors.New("host unreachable")

// gatedHost is a host whose Git calls wait until its gate opens, and then run on the host they wrap. A call that waits
// is under way, as a host that is slow or unreachable looks to the engine. failFirst makes the first call after the
// gate opens fail with errHostUnreachable. gitCalls counts the Git calls the host received, failed or not.
type gatedHost struct {
	hostexec.Host
	gate chan struct{}
	once sync.Once

	mu       sync.Mutex
	failNext bool
	git      int
}

// newGatedHost returns a closed-off gatedHost over base, whose gate is shut.
func newGatedHost(base hostexec.Host) *gatedHost {
	return &gatedHost{Host: base, gate: make(chan struct{})}
}

// open opens the gate, so the waiting calls run and every later call runs at once.
func (h *gatedHost) open() {
	h.once.Do(func() { close(h.gate) })
}

// failFirst makes the first call after the gate opens fail.
func (h *gatedHost) failFirst() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failNext = true
}

// gitCalls returns how many Git calls the host has received.
func (h *gatedHost) gitCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.git
}

// Git waits for the gate, then fails once if failFirst was called, and otherwise runs the call on the host it wraps.
func (h *gatedHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	<-h.gate
	h.mu.Lock()
	h.git++
	fail := h.failNext
	h.failNext = false
	h.mu.Unlock()
	if fail {
		return nil, errHostUnreachable
	}
	return h.Host.Git(ctx, call)
}

// driveChecks is the check service of the drive tests. It stores each check once, as the real service does, and records
// each call. Drives run concurrently, so it locks.
type driveChecks struct {
	store *store.Store
	mu    sync.Mutex
	calls []store.NodeCheck
}

// Run records check, then returns the stored check under its id, storing check first when it is not stored yet.
func (c *driveChecks) Run(ctx context.Context, check store.NodeCheck) (store.NodeCheck, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, check)
	stored, err := c.store.NodeCheck(ctx, check.ID)
	if err == nil {
		return stored, nil
	}
	if !errors.Is(err, store.ErrNoNodeCheck) {
		return store.NodeCheck{}, fmt.Errorf("read node check %s: %w", check.ID, err)
	}
	if err = c.store.AddNodeCheck(ctx, check, runClock()); err != nil {
		return store.NodeCheck{}, fmt.Errorf("add node check %s: %w", check.ID, err)
	}
	return c.store.NodeCheck(ctx, check.ID)
}

// checksOf returns the checks run for epic, in the order they were run.
func (c *driveChecks) checksOf(epic string) []store.NodeCheck {
	c.mu.Lock()
	defer c.mu.Unlock()
	var checks []store.NodeCheck
	for _, check := range c.calls {
		if check.Epic == epic {
			checks = append(checks, check)
		}
	}
	return checks
}

// flowCounter is the Store a drive test's Runner runs over: the store, which counts the flow reads of each epic. A
// decision reads an epic's flow, and so does a drive's start and end, so a count that does not move while a drive hangs
// shows the pass did not decide the epic.
type flowCounter struct {
	Store
	mu    sync.Mutex
	reads map[string]int
}

// EpicFlow counts the read of epic's flow, then reads it.
func (c *flowCounter) EpicFlow(ctx context.Context, epic string) (store.EpicFlow, error) {
	c.mu.Lock()
	c.reads[epic]++
	c.mu.Unlock()
	return c.Store.EpicFlow(ctx, epic)
}

// markedPlanner is the planner of the drive tests: a fakePlanner that records, for each pass, whether the pass runs
// marked as the pass's (hostexec.WithPass).
type markedPlanner struct {
	fakePlanner
	marked []bool
}

// PassOnly records whether ctx is the pass's, then passes as fakePlanner does.
func (p *markedPlanner) PassOnly(ctx context.Context, open func(epic string) bool) {
	p.marked = append(p.marked, hostexec.InPass(ctx))
	p.fakePlanner.PassOnly(ctx, open)
}

// driveRig is a Runner over a store, with the fakes and hosts the drive tests run epics on. held is the host driveHeld
// runs on, hosts is the Hosts the Runner is given, which a guard wraps, counted counts the Runner's flow reads, and
// planner is the Runner's planner.
type driveRig struct {
	s       *store.Store
	runner  *Runner
	checks  *driveChecks
	held    *gatedHost
	hosts   hostexec.Hosts
	counted *flowCounter
	planner *markedPlanner
}

// flowReads returns how many times the Runner has read epic's flow.
func (rig *driveRig) flowReads(epic string) int {
	rig.counted.mu.Lock()
	defer rig.counted.mu.Unlock()
	return rig.counted.reads[epic]
}

// newDriveRig returns a Runner over s whose Hosts are the local host and the gated held host. When guard is set, the
// Hosts are wrapped in hostexec.GuardPass with it, and when passed is set, the Runner calls it after each pass
// (Config.Passed). The test's cleanup opens the gate and waits for every drive to end, so no drive outlives the test.
func newDriveRig(t *testing.T, s *store.Store, guard func(host, op string), passed func()) *driveRig {
	t.Helper()
	held := newGatedHost(hostexec.NewLocal())
	hosts := hostexec.Map{"": hostexec.NewLocal(), heldHost: held}
	var resolved hostexec.Hosts = hosts
	if guard != nil {
		resolved = hostexec.GuardPass(hosts, guard)
	}
	checks := &driveChecks{store: s}
	counted := &flowCounter{Store: s, reads: make(map[string]int)}
	planner := &markedPlanner{}
	runner := New(Config{
		Store: counted, Planner: planner, Builder: &fakeBuilder{}, Checks: checks,
		Getenv: func(string) string { return "" }, Now: runClock, Hosts: resolved, Passed: passed,
	})
	t.Cleanup(func() {
		held.open()
		waitDrives(runner)
	})
	return &driveRig{
		s: s, runner: runner, checks: checks, held: held, hosts: resolved, counted: counted, planner: planner,
	}
}

// pass runs one pass over every epic, then waits for the drives of the epics named in settle, so the work they started
// is in the store when pass returns. The drive of an epic not named is left under way.
func (rig *driveRig) pass(ctx context.Context, settle ...string) {
	rig.runner.Pass(ctx)
	for _, epic := range settle {
		waitDrive(rig.runner, epic)
	}
}

// waitDrive returns once the drive under way for epic, if there is one, has ended: its store writes and its wake are
// made.
func waitDrive(r *Runner, epic string) {
	r.mu.Lock()
	done, ok := r.drives[epic]
	r.mu.Unlock()
	if ok {
		<-done
	}
}

// waitDrives returns once no drive is under way: it waits for each drive under way when it is called.
func waitDrives(r *Runner) {
	r.mu.Lock()
	dones := make([]chan struct{}, 0, len(r.drives))
	for _, done := range r.drives {
		dones = append(dones, done)
	}
	r.mu.Unlock()
	for _, done := range dones {
		<-done
	}
}

// settlePasses bounds the passes a settled pass runs, so a flow that never rests fails its test rather than hanging it.
const settlePasses = 100

// passSettled runs passes until one of them woke no epic: see settle.
func (r *Runner) passSettled(ctx context.Context) {
	r.settle(func() { r.Pass(ctx) })
}

// passFlowSettled runs passFlow on epic's flow until one pass woke no epic: see settle.
func (r *Runner) passFlowSettled(ctx context.Context, epic store.ChangeRow, flow workflow.Workflow) {
	r.settle(func() { r.passFlow(ctx, epic, flow) })
}

// passDrives runs one pass, then waits for the drives it started, so the work they did is in the store when it returns.
// Unlike passSettled it runs no pass for the wakes those drives leave: a test that expects the state one pass leaves uses
// it.
func (r *Runner) passDrives(ctx context.Context) {
	r.Pass(ctx)
	waitDrives(r)
}

// settle runs pass, then waits for the drives it started and runs it again while those drives woke an epic. A pass starts
// the host drives of the epics it can, and a drive that changed its epic's flow wakes the epic, so the next pass carries
// the flow on. Waiting for each pass's drives makes the store hold the flow each epic reaches as the Run loop would leave
// it. It panics when the flows have not rested after settlePasses passes.
func (r *Runner) settle(pass func()) {
	for range settlePasses {
		pass()
		waitDrives(r)
		if len(r.takeWoken()) == 0 {
			return
		}
	}
	panic(fmt.Sprintf("settle: the flows had not rested after %d passes", settlePasses))
}

// createDriveEpic stores the epic id on host, at base in repo, accepted and pinned to the gate flow nodeLintFlow.
func createDriveEpic(t *testing.T, s *store.Store, id, host, repo, base string) {
	t.Helper()
	pinned, err := workflow.Load("nodes", func(string) ([]byte, bool, error) { return []byte(nodeLintFlow), true, nil })
	if err != nil {
		t.Fatalf("Load nodes: %v", err)
	}
	if err = s.CreateEpic(context.Background(), store.ChangeRow{
		ID: id, Host: host, Repository: repo, Base: base, Title: "Drive the gate", Phase: runPhase, Created: runClock(),
		Changed: runClock(), Gates: nodeGates(),
		Workflow: store.EpicWorkflow{
			Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: pinnedNodes(pinned.Workflow.Nodes, ""),
		},
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
}

// hostCallRow is one epic_host_calls row the tests read back.
type hostCallRow struct {
	seq                         int64
	call, host, outcome, detail string
}

// heldHostCalls reads the host call rows of the held epic from the store file at path, in seq order.
func heldHostCalls(t *testing.T, path string) []hostCallRow {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store file: %v", err)
		}
	}()
	const query = "SELECT seq, call, host, outcome, detail FROM epic_host_calls WHERE epic = $1 ORDER BY seq"
	rows, err := db.QueryContext(context.Background(), query, driveHeld)
	if err != nil {
		t.Fatalf("query host calls: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close rows: %v", err)
		}
	}()
	var calls []hostCallRow
	for rows.Next() {
		var call hostCallRow
		if err = rows.Scan(&call.seq, &call.call, &call.host, &call.outcome, &call.detail); err != nil {
			t.Fatalf("scan host call: %v", err)
		}
		calls = append(calls, call)
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("read host calls: %v", err)
	}
	return calls
}

// lintRunOf returns the lint gate's node run of epic.
func lintRunOf(t *testing.T, s *store.Store, epic string) store.NodeRun {
	t.Helper()
	runs, err := s.NodeRuns(context.Background(), epic)
	if err != nil {
		t.Fatalf("NodeRuns %s: %v", epic, err)
	}
	for _, run := range runs {
		if run.Path == "lint" {
			return run
		}
	}
	t.Fatalf("epic %s has no lint run among %d runs", epic, len(runs))
	return store.NodeRun{}
}

// TestPassMakesNoHostCallCarry: a pass does not carry out a structural action's host work. Its work runs as the epic's
// one drive, off the pass, and a host call that hangs holds only its own epic: the pass goes on to the other epics, the
// epic waits on the call without failing, a finished call wakes it, and a wake that arrives while the call runs waits
// for it to end. Work the pass itself makes on a guarded Hosts is reported, and the drives' work is not.
func TestPassMakesNoHostCallCarry(t *testing.T) {
	t.Parallel()

	t.Run("other_epics_advance_while_a_call_hangs", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		createDriveEpic(t, s, driveFlowB, "", repo, base)
		createDriveEpic(t, s, driveFlowC, "", repo, base)
		rig := newDriveRig(t, s, nil, nil)

		// The first pass starts the held epic's prepare, which hangs, and the other two flows' prepares, which end.
		rig.pass(ctx, driveFlowB, driveFlowC)
		if !rig.runner.driving(driveHeld) {
			t.Fatal("the held epic has no drive under way after the first pass")
		}
		// The second pass starts each other flow's gate, while the held epic's call still hangs.
		rig.pass(ctx, driveFlowB, driveFlowC)
		for _, epic := range []string{driveFlowB, driveFlowC} {
			checks := rig.checks.checksOf(epic)
			if len(checks) != 1 || checks[0].Path != "lint" {
				t.Errorf("checks of %s = %+v, want the one lint check its flow starts", epic, checks)
			}
		}
		if checks := rig.checks.checksOf(driveHeld); len(checks) != 0 {
			t.Errorf("checks of the held epic = %+v, want none while its call hangs", checks)
		}
		if !rig.runner.driving(driveHeld) {
			t.Error("the held epic's drive ended while its call still hangs")
		}
	})

	t.Run("waits_not_fails", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, path := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		rig := newDriveRig(t, s, nil, nil)

		rig.pass(ctx)
		reads := rig.flowReads(driveHeld)
		rig.pass(ctx)
		rig.pass(ctx)
		if got := rig.flowReads(driveHeld); got != reads {
			t.Errorf("flow reads of the held epic in two passes under way = %d, want none: the pass does not decide it",
				got-reads)
		}

		rows := heldHostCalls(t, path)
		if len(rows) != 1 || rows[0].call != "work gate prepare" || rows[0].host != heldHost || rows[0].outcome != "" {
			t.Fatalf(
				"host calls of the held epic = %+v, want one call under way: work gate prepare on %s",
				rows,
				heldHost,
			)
		}
		flow, err := s.EpicFlow(ctx, driveHeld)
		if err != nil {
			t.Fatalf("EpicFlow: %v", err)
		}
		if flow.Epic.Parked != "" || flow.Epic.Phase != runPhase {
			t.Errorf("held epic parked %q in phase %q, want running in %q", flow.Epic.Parked, flow.Epic.Phase, runPhase)
		}
		if len(flow.Steps) != 0 {
			t.Errorf("held epic steps = %+v, want none", flow.Steps)
		}
		if run := lintRunOf(t, s, driveHeld); run.State == store.NodeEnded || run.Outcome != "" {
			t.Errorf("lint run = %+v, want not ended while its call hangs", run)
		}
		// The stall check, which an idle epic would be parked by, leaves an epic with a call under way alone. It is
		// given the epic at the revision it has, so the call alone keeps it from being judged.
		candidate := stallable{epic: driveHeld, revision: flow.Epic.Revision}
		if err = rig.runner.stallCheck(ctx, candidate, false); err != nil {
			t.Fatalf("stallCheck: %v", err)
		}
		if _, stalled, err := s.LatestStall(ctx, driveHeld); err != nil || stalled {
			t.Errorf("LatestStall = stalled %v, err %v, want no stall of the held epic", stalled, err)
		}
		if epic, err := s.Epic(ctx, driveHeld); err != nil || epic.Parked != "" {
			t.Errorf("held epic after the stall check = parked %q, err %v, want not parked", epic.Parked, err)
		}
	})

	t.Run("runs_on_when_answered", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, path := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		rig := newDriveRig(t, s, nil, nil)

		rig.pass(ctx)
		rig.held.open()
		waitDrive(rig.runner, driveHeld)
		if woken := rig.runner.takeWoken(); !slices.Contains(woken, driveHeld) {
			t.Fatalf("woken after the call ended = %v, want the held epic woken", woken)
		}
		rig.pass(ctx, driveHeld)

		if checks := rig.checks.checksOf(driveHeld); len(checks) != 1 {
			t.Errorf("checks of the held epic = %+v, want the lint check started by the next pass", checks)
		}
		rows := heldHostCalls(t, path)
		if len(rows) != 2 || rows[0].outcome != "done" || rows[1].outcome != "done" {
			t.Errorf("host calls of the held epic = %+v, want the prepare and the start both done", rows)
		}
	})

	t.Run("wake_held_during_drive", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, path := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		rig := newDriveRig(t, s, nil, nil)
		rig.held.failFirst()

		rig.pass(ctx)
		rig.runner.Wake([]string{driveHeld})
		// Wake signals the Run loop. Drain that signal, so the one the drive's end sends is the one checked below.
		select {
		case <-rig.runner.signal:
		default:
		}
		rig.pass(ctx)
		if woken := rig.runner.takeWoken(); len(woken) != 0 {
			t.Fatalf(
				"woken while the held epic's drive is under way = %v, want none: its wake waits for the drive",
				woken,
			)
		}
		if !rig.runner.driving(driveHeld) {
			t.Fatal("the held epic's drive ended while its call still hangs")
		}

		rig.held.open()
		waitDrive(rig.runner, driveHeld)
		rows := heldHostCalls(t, path)
		if len(rows) != 1 || rows[0].outcome != "failed" ||
			!strings.Contains(rows[0].detail, errHostUnreachable.Error()) {
			t.Fatalf("host calls of the held epic = %+v, want its one call failed with %v", rows, errHostUnreachable)
		}
		// The call failed and changed nothing, so only the wake held for it wakes the epic: the drive's end signals the
		// Run loop, as a wake does, and the epic is woken.
		select {
		case <-rig.runner.signal:
		default:
			t.Fatal("the failed drive ended with a wake held for its epic, and signaled no pass")
		}
		if woken := rig.runner.takeWoken(); !slices.Contains(woken, driveHeld) {
			t.Fatalf("woken after the failed call = %v, want the held wake to wake the epic", woken)
		}
		rig.pass(ctx, driveHeld)
		rows = heldHostCalls(t, path)
		if len(rows) != 2 || rows[1].call != "work gate prepare" || rows[1].outcome != "done" {
			t.Errorf("host calls of the held epic = %+v, want the next pass to run its prepare again, done", rows)
		}
	})

	t.Run("work_is_off_the_pass", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		var mu sync.Mutex
		var reports []string
		rig := newDriveRig(t, s, func(host, op string) {
			mu.Lock()
			defer mu.Unlock()
			reports = append(reports, host+" "+op)
		}, nil)
		rig.held.open()

		rig.pass(ctx, driveHeld)
		rig.pass(ctx, driveHeld)

		if checks := rig.checks.checksOf(driveHeld); len(checks) != 1 {
			t.Fatalf("checks of the held epic = %+v, want the lint check its drives started", checks)
		}
		if rig.held.gitCalls() == 0 {
			t.Fatal("the held host received no Git call, so its work never ran")
		}
		mu.Lock()
		if len(reports) != 0 {
			t.Errorf("host calls reported during the passes = %v, want none", reports)
		}
		mu.Unlock()
		if len(rig.planner.marked) != 2 || !slices.Equal(rig.planner.marked, []bool{true, true}) {
			t.Errorf("passes marked as the pass's = %v, want both passes marked", rig.planner.marked)
		}
		// The guard does report a call the pass makes, so no report above means no call was made.
		host, err := rig.hosts.Host(heldHost)
		if err != nil {
			t.Fatalf("Host: %v", err)
		}
		if _, err = host.Stat(hostexec.WithPass(ctx), repo); err != nil {
			t.Fatalf("Stat: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if want := []string{heldHost + " Stat"}; !slices.Equal(reports, want) {
			t.Errorf("host calls reported for a call made in the pass = %v, want %v", reports, want)
		}
	})

	t.Run("orphans_end_at_run_start", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, path := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, heldHost, repo, base)
		// A host call a previous orreryd started and never ended, which owns no Work, so the start ends it. A call that
		// owns an unsettled Work stays under way until its Result comes (see hostdrive_owner_test.go).
		if _, err := s.StartHostCall(ctx, store.HostCall{
			Epic: driveHeld, Call: "work gate prepare", Host: heldHost,
		}, runClock()); err != nil {
			t.Fatalf("StartHostCall: %v", err)
		}
		passed := make(chan struct{}, 1)
		rig := newDriveRig(t, s, nil, func() {
			select {
			case passed <- struct{}{}:
			default:
			}
		})

		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			rig.runner.Run(runCtx)
			close(done)
		}()
		<-passed
		stop()
		<-done
		// The stop cancelled the new prepare's work, which waits on the held host's gate and ignores its ctx. The gate
		// opens now, so the work returns, and the drive ends with the stop as its detail whatever the work returned.
		rig.held.open()
		rig.runner.WaitDrives()

		rows := heldHostCalls(t, path)
		if len(rows) != 2 || rows[0].outcome != "failed" || rows[0].detail != orphanedCallDetail {
			t.Fatalf("host calls of the held epic = %+v, want the orphan failed with %q", rows, orphanedCallDetail)
		}
		if rows[1].call != "work gate prepare" || rows[1].outcome != "failed" || rows[1].detail != orphanedCallDetail {
			t.Errorf(
				"host calls of the held epic = %+v, want the epic decided again: a new prepare the stop ended",
				rows,
			)
		}
	})

	t.Run("unchanged_call_does_not_wake", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		createDriveEpic(t, s, driveHeld, "", repo, base)
		rig := newDriveRig(t, s, nil, nil)
		read, err := s.EpicFlow(ctx, driveHeld)
		if err != nil {
			t.Fatalf("EpicFlow: %v", err)
		}

		// A call that ends done and leaves the epic's flow as it was does not wake the epic.
		started, err := rig.runner.driveHost(ctx, read, "noop", func(context.Context) error { return nil })
		if err != nil || !started {
			t.Fatalf("driveHost = started %v, err %v, want a drive started", started, err)
		}
		waitDrive(rig.runner, driveHeld)
		assertNoWake(t, rig.runner, "a done call that changed nothing")

		// A call that fails, with no wake held for its epic, does not wake it either: the next wake passes it.
		started, err = rig.runner.driveHost(
			ctx,
			read,
			"failing",
			func(context.Context) error { return errHostUnreachable },
		)
		if err != nil || !started {
			t.Fatalf("driveHost = started %v, err %v, want a drive started", started, err)
		}
		waitDrive(rig.runner, driveHeld)
		assertNoWake(t, rig.runner, "a failed call with no wake held")
	})

	t.Run("host_work_is_driven", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			act  Action
			want bool
		}{
			{Action{Kind: ActWork, NodeKind: kindGate, Work: "prepare"}, true},
			{Action{Kind: ActWork, NodeKind: gapReviewNodeKind, Work: "start"}, true},
			{Action{Kind: ActBatch, NodeKind: kindIntegrate}, true},
			{Action{Kind: ActStart}, false},
			{Action{Kind: ActEnd}, false},
		}
		for _, c := range cases {
			if got := hostWork(c.act); got != c.want {
				t.Errorf("hostWork(%s %s %s) = %v, want %v", c.act.Kind, c.act.NodeKind, c.act.Work, got, c.want)
			}
		}
		prepare := hostCallName(Action{Kind: ActWork, NodeKind: kindGate, Work: "prepare"})
		if want := "work gate prepare"; prepare != want {
			t.Errorf("hostCallName of a gate's prepare = %q, want %q", prepare, want)
		}
		batch := hostCallName(Action{Kind: ActBatch, NodeKind: kindIntegrate})
		if want := "batch integrate"; batch != want {
			t.Errorf("hostCallName of a batch = %q, want %q", batch, want)
		}
	})
}

// assertNoWake fails the test when r holds a wake for an epic or has signaled its Run loop. what names the case in the
// failure.
func assertNoWake(t *testing.T, r *Runner, what string) {
	t.Helper()
	if woken := r.takeWoken(); len(woken) != 0 {
		t.Errorf("%s woke %v, want no wake", what, woken)
	}
	select {
	case <-r.signal:
		t.Errorf("%s signaled the Run loop, want no signal", what)
	default:
	}
}
