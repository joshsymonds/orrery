package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// The tests in this file run a pinned workflow of check nodes through the real orreryd, with the holder scope a
// restart re-adopts a check's gate under. The workflow plans nothing, so the epic holds no task and no planner pass
// runs for it. Each check writes to a file outside the repository, which the test counts: a check that ran twice
// writes twice. They live in internal/integration because they SIGKILL the orreryd binary and restart it over the
// same store.

// nodesName is the name of the workflow the epics pin, and nodesFile is the repository file its text is read from.
const (
	nodesName = "nodes"
	nodesFile = ".orrery/workflows/" + nodesName + ".yaml"
)

// nodesCommandNode and nodesGateNode are the ids of the command and gate nodes the tests run. nodesGate is the epic
// gate the gate node names.
const (
	nodesCommandNode = "append"
	nodesGateNode    = "verify"
	nodesGate        = "check"
)

// nodeCheckPart is the part a check node run's check is stored under: NodeWorkID of the run and its attempt with it.
const nodeCheckPart = "check"

// nodesCommandText returns a workflow whose one command node runs argv at the base.
func nodesCommandText(argv []string) string {
	text := "name: " + nodesName + "\nnodes:\n  - id: " + nodesCommandNode +
		"\n    kind: command\n    argv:\n"
	for _, arg := range argv {
		text += fmt.Sprintf("      - %q\n", arg)
	}
	return text + "    limit: 60\n    at: base\n"
}

// nodesGateText returns a workflow whose one gate node runs the epic gate nodesGate at the base.
func nodesGateText() string {
	return "name: " + nodesName + "\nnodes:\n  - id: " + nodesGateNode +
		"\n    kind: gate\n    gate: " + nodesGate + "\n    at: base\n"
}

// nodesPin returns the workflow text as an epic pins it: the canonical text Load gives, its sha256 and its nodes in
// preorder.
func nodesPin(t *testing.T, text string) store.EpicWorkflow {
	t.Helper()
	pinned, err := workflow.Load(nodesName, func(path string) ([]byte, bool, error) {
		if path != nodesFile {
			return nil, false, nil
		}
		return []byte(text), true, nil
	})
	if err != nil {
		t.Fatalf("load workflow %s: %v", nodesName, err)
	}
	return store.EpicWorkflow{
		Name:   pinned.Name,
		Text:   pinned.Text,
		SHA256: pinned.SHA256,
		Nodes:  flowNodeRows(pinned.Workflow.Nodes, ""),
	}
}

// newNodesRig builds the rig's repository under the fixture's root, with the default gate pool the project file
// declares for this host, and one commit. The machine's pool file is kept out by an empty config directory.
func newNodesRig(t *testing.T) *buildRig {
	t.Helper()
	f, scope, _ := scopedFixture(t)
	f.env = append(f.env,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"XDG_CONFIG_HOME="+filepath.Join(f.root, "config"),
	)
	repo := filepath.Join(f.root, "repo")
	stepReadoptGit(t, f.root, "init", "-q", "-b", "main", repo)
	stepReadoptWrite(t, filepath.Join(repo, "README"), "base\n")
	host := testHost
	stepReadoptWrite(t, filepath.Join(repo, ".orrery", "project.toml"), fmt.Sprintf(
		"[pools.%s]\nhost = %q\ncap = 1\nmembers = [\"m1\"]\n"+
			"wake = [%q, \"-c\", \"exit 0\"]\nwake_limit = 60\n"+
			"status = [%q, \"-c\", \"exit 0\"]\nstatus_limit = 60\n"+
			"admit = [%q, \"-c\", \"exit 0\"]\nadmit_limit = 60\n",
		gates.DefaultPool, host, f.shell, f.shell, f.shell))
	stepReadoptGit(t, repo, "add", "-A")
	stepReadoptGit(t, repo, "commit", "-q", "-m", "base")
	return &buildRig{
		f:        f,
		scope:    scope,
		stateDir: filepath.Dir(f.dbPath),
		repo:     repo,
		base:     stepReadoptGit(t, repo, "rev-parse", "HEAD"),
	}
}

// seedNodesEpic stores the rig's epic pinned to the workflow text, with the epic gates the text names. The epic has no
// planner turn: its workflow plans nothing, so the planner never passes for it.
func seedNodesEpic(t *testing.T, r *buildRig, text string, epicGates []store.EpicGate) {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, r.f.dbPath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	created := time.Unix(1700000000, 0)
	if err = st.CreateEpic(ctx, store.EpicRow{
		ID:          buildRigEpic,
		Repository:  r.repo,
		Base:        r.base,
		Title:       "Run a pinned check workflow",
		Approved:    "approved text",
		Intent:      "run each check node of a workflow once",
		Care:        "severe",
		Approach:    "check nodes",
		ReleaseThen: "release it",
		Checks:      "just check",
		Phase:       "accepted",
		Created:     created,
		Changed:     created,
		Workflow:    nodesPin(t, text),
		Gates:       epicGates,
		Requirements: []store.EpicRequirement{
			{ID: "R1", Text: buildRigRequirement, Evidence: "build test", Kind: "test"},
		},
		Exclusions: []string{buildRigExclusion},
		Decisions:  []store.EpicDecision{{Text: buildRigDecision}},
	}); err != nil {
		t.Fatalf("create epic: %v", err)
	}
	if err = st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
}

// nodeRun returns the node run at path in the rig's epic, failing the test when the epic holds none there.
func (r *buildRig) nodeRun(t *testing.T, path string) sqlcgen.EpicNodeRun {
	t.Helper()
	for _, run := range r.nodeRuns(t) {
		if run.Path == path {
			return run
		}
	}
	t.Fatalf("epic %s holds no node run at %s", buildRigEpic, path)
	return sqlcgen.EpicNodeRun{}
}

// retryNode reruns the parked run of node in the rig's epic through the Epics service, as `orrery epic retry` does.
func (r *buildRig) retryNode(t *testing.T, node string) {
	t.Helper()
	if _, err := r.epics().RetryEpic(t.Context(), connect.NewRequest(&v1.RetryEpicRequest{
		Id:   buildRigEpic,
		Node: node,
	})); err != nil {
		t.Fatalf("retry node %s of epic %s: %v", node, buildRigEpic, err)
	}
}

// startPassDaemon starts orreryd over the rig with --flow-ticks at a file of its own, named for name, and returns the
// daemon with that file. The flow passes at start and logs that pass as the file's first line. The handler is installed
// before the flow starts, so that line shows the handler is there, and no pass is signaled before it.
func (r *buildRig) startPassDaemon(t *testing.T, name string) (*orreryProcess, string) {
	t.Helper()
	ack := filepath.Join(r.f.root, name+".passes")
	daemon := r.f.startOrreryd(t, true, "--holder-scope", r.scope, "--flow-ticks", ack)
	waitUntil(t, func() bool { return passCount(t, ack) > 0 })
	return daemon, ack
}

// startDrivenPassDaemon is startPassDaemon for an orreryd that restarts over a store a SIGKILL left with grants. It starts
// orreryd on the driven clock of driver (see startDrivenOrreryd), then waits for its first pass as startPassDaemon does.
func (r *buildRig) startDrivenPassDaemon(t *testing.T, name string, driver *clock.Driver) (*orreryProcess, string) {
	t.Helper()
	ack := filepath.Join(r.f.root, name+".passes")
	daemon := startDrivenOrreryd(t, r.f, driver, "--holder-scope", r.scope, "--flow-ticks", ack)
	waitUntil(t, func() bool { return passCount(t, ack) > 0 })
	return daemon, ack
}

// startDrivenOrreryd starts orreryd over f with sessions, as startOrreryd does, on the driven clock of driver, with extra
// as more flags, and returns it once its session socket listens. The start restores the stored grants before the session
// socket listens, and an ask of a grant's host waits on the clock there: the synthetic host's node starts only once the
// session socket listens, so no node answers the ask before then. The clock is advanced by pumpClock, which starts before
// orreryd does, so every wait orreryd arms, the start's ask included, ends on the test's clock. The node starts beside
// orreryd once the socket listens, as startProcess does.
func startDrivenOrreryd(t *testing.T, f *engineFixture, driver *clock.Driver, extra ...string) *orreryProcess {
	t.Helper()
	args := []string{
		"--host", testHost, "-L", f.server, "--socket", f.socket, "--claude", f.fakeClaude,
		"--sessions", "--session-shell", f.shell,
	}
	args = append(args, extra...)
	pumpClock(t, driver)
	daemon := launchProcess(t, "orreryd", clockEnv(f.env, driver), false, args...)
	// The node is registered first, so the cleanups end the daemon and then the node it launched, as startProcess does.
	var node *orreryProcess
	t.Cleanup(func() {
		if node != nil {
			terminate(node)
		}
	})
	t.Cleanup(func() { terminate(daemon) })
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("orreryd log: %s", daemon.logPath)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	advanced := make(chan error, 1)
	go func() { advanced <- advanceClockOnAsk(ctx, driver) }()
	waitUntil(t, func() bool { return socketListens(t, f.sessions) })
	cancel()
	if err := <-advanced; err != nil {
		t.Fatalf("advance the driven clock past the ask of orreryd's grants: %v; log %s", err, daemon.logPath)
	}
	node = startNodeBeside(t, daemon, f.socket, f.env, args)
	return daemon
}

// advanceClockOnAsk waits until orreryd arms the wait of an ask of a host's processes on driver's clock, and advances the
// clock by that wait's length, so the ask's bound passes. The wait is one of at least hostAskBound, the length of an ask.
// A ctx that ends before such a wait is armed means the start armed none, and advanceClockOnAsk returns nil.
func advanceClockOnAsk(ctx context.Context, driver *clock.Driver) error {
	length, err := driver.AwaitWait(ctx, hostAskBound)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return driver.Advance(length)
}

// socketListens reports whether a process listens on the unix socket at address: a dial of it connects.
func socketListens(t *testing.T, address string) bool {
	t.Helper()
	conn, err := net.Dial("unix", address)
	if err != nil {
		return false
	}
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatalf("close probe connection: %v", closeErr)
	}
	return true
}

// signalPass signals daemon to run one pass of its flow, and waits until the pass has logged its line in ack, and until
// no host call is under way. The line is written after the pass returns. A host call the pass started runs as the
// epic's drive off the pass (see interpret's driveHost), so the wait for the calls is what leaves the store holding
// their writes. A tick passes no epic for the wake a drive's end leaves, so the test signals the next pass itself.
func (r *buildRig) signalPass(t *testing.T, daemon *orreryProcess, ack string) {
	t.Helper()
	before := passCount(t, ack)
	if err := daemon.cmd.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatalf("signal orreryd to run a pass: %v", err)
	}
	waitUntil(t, func() bool { return passCount(t, ack) > before })
	waitUntil(t, func() bool { return r.openHostCalls(t) == 0 })
}

// openHostCalls returns how many host calls of the rig's store are under way.
func (r *buildRig) openHostCalls(t *testing.T) int {
	t.Helper()
	db := r.openReadOnlyStore(t)
	calls, readErr := sqlcgen.New(db).ListOpenHostCalls(t.Context())
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if readErr != nil {
		t.Fatalf("list open host calls: %v", readErr)
	}
	return len(calls)
}

// passCount returns how many passes the daemon has logged in ack: each pass appends one line.
func passCount(t *testing.T, ack string) int {
	t.Helper()
	raw, err := os.ReadFile(ack)
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read pass log: %v", err)
	}
	return strings.Count(string(raw), "\n")
}

// awaitCheck waits until the check of the node run at path has ended. The check's drive writes the end when the check
// exits, and no pass runs for that write, so the wait is on the write itself. The check is the one stored at the run's
// current attempt.
func (r *buildRig) awaitCheck(t *testing.T, path string) {
	t.Helper()
	run := r.nodeRun(t, path)
	id := store.NodeWorkID(run.ID, run.Attempt, nodeCheckPart)
	waitUntil(t, func() bool { return r.checkEnded(t, id) })
}

// openReadOnlyStore returns a read-only handle on the rig's store. The handle's busy timeout is the largest SQLite
// takes, so a read waits out any lock orreryd holds, and the caller closes the handle at once so orreryd keeps the file.
func (r *buildRig) openReadOnlyStore(t *testing.T) *sql.DB {
	t.Helper()
	query := url.Values{}
	query.Set("mode", "ro")
	query.Set("_busy_timeout", strconv.Itoa(math.MaxInt32))
	dsn := (&url.URL{Scheme: "file", Path: r.f.dbPath, RawQuery: query.Encode()}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open store read-only: %v", err)
	}
	return db
}

// checkEnded reports whether the node check id is stored and has ended.
func (r *buildRig) checkEnded(t *testing.T, id string) bool {
	t.Helper()
	check, ok := r.nodeCheck(t, id)
	return ok && check.State == store.NodeEnded
}

// nodeCheck returns the node check id, and false while it is not stored.
func (r *buildRig) nodeCheck(t *testing.T, id string) (sqlcgen.EpicNodeCheck, bool) {
	t.Helper()
	db := r.openReadOnlyStore(t)
	check, readErr := sqlcgen.New(db).GetEpicNodeCheck(t.Context(), id)
	if closeErr := db.Close(); closeErr != nil {
		t.Fatalf("close store read-only: %v", closeErr)
	}
	if errors.Is(readErr, sql.ErrNoRows) {
		return sqlcgen.EpicNodeCheck{}, false
	}
	if readErr != nil {
		t.Fatalf("read node check %s: %v", id, readErr)
	}
	return check, true
}

// findNodeRun returns the node run at path of the rig's epic, and false while it is not stored.
func (r *buildRig) findNodeRun(t *testing.T, path string) (sqlcgen.EpicNodeRun, bool) {
	t.Helper()
	for _, run := range r.nodeRuns(t) {
		if run.Path == path {
			return run, true
		}
	}
	return sqlcgen.EpicNodeRun{}, false
}

// nodeEnded reports whether the node run at path is stored and ended.
func (r *buildRig) nodeEnded(t *testing.T, path string) bool {
	t.Helper()
	run, ok := r.findNodeRun(t, path)
	return ok && run.State == store.NodeEnded
}

// nodeParked reports whether the node run at path is stored and parked.
func (r *buildRig) nodeParked(t *testing.T, path string) bool {
	t.Helper()
	run, ok := r.findNodeRun(t, path)
	return ok && run.State == store.NodeParked
}

// attemptEnded reports whether the current attempt of the node run at path is over: its check has ended, or the epic is
// parked, so no pass starts it. A check that ran ends, and so does one that could not start, with its not-run reason. A
// node run not stored yet has not ended.
func (r *buildRig) attemptEnded(t *testing.T, path string) bool {
	t.Helper()
	if r.epic(t).GetParked() != "" {
		return true
	}
	run, ok := r.findNodeRun(t, path)
	return ok && r.checkEnded(t, store.NodeWorkID(run.ID, run.Attempt, nodeCheckPart))
}

// attemptState describes the node run at path, the check of its current attempt and the epic's park, for a failure
// message.
func (r *buildRig) attemptState(t *testing.T, path string) string {
	t.Helper()
	parked := r.epic(t).GetParked()
	run, ok := r.findNodeRun(t, path)
	if !ok {
		return fmt.Sprintf("no node run at %s, epic parked %q", path, parked)
	}
	check, stored := r.nodeCheck(t, store.NodeWorkID(run.ID, run.Attempt, nodeCheckPart))
	if !stored {
		return fmt.Sprintf("node %s %q at attempt %d with no check, epic parked %q", path, run.State, run.Attempt,
			parked)
	}
	return fmt.Sprintf("node %s %q at attempt %d, its check %q exit %d not run %q, epic parked %q", path, run.State,
		run.Attempt, check.State, check.Exit, check.NotRun, parked)
}

// TestWorkflowNodesSigkillCommandRunsOnce proves that orreryd killed while a pinned workflow's command node runs starts
// that node once. The command appends a line to a file outside the repository, then holds until a release file exists.
// The restarted orreryd takes the command up under its holder, so the node ends passed once the command is released,
// and the file holds exactly one line.
func TestWorkflowNodesSigkillCommandRunsOnce(t *testing.T) {
	t.Parallel()
	r := newNodesRig(t)
	lines := filepath.Join(r.f.root, "command.lines")
	release := filepath.Join(r.f.root, "command.release")
	script := fmt.Sprintf("echo run >> '%s'; while [ ! -e '%s' ]; do sleep 0.05; done", lines, release)
	seedNodesEpic(t, r, nodesCommandText([]string{r.f.shell, "-c", script}), nil)
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })
	// A command still held at the end of a failed test exits at once, so its holder is not left waiting.
	t.Cleanup(func() { stepReadoptTouch(t, release) })
	// The command holds once it has written its line, so the passes end on that line, or on an attempt that ended
	// without it.
	r.passUntil(t, daemon, ack, func() bool {
		return gateRunCount(t, lines) > 0 || r.attemptEnded(t, nodesCommandNode)
	})
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("command lines once it started = %d, want 1; %s", n, r.attemptState(t, nodesCommandNode))
	}

	killOrreryd(t, daemon)
	restarted, restartedAck := r.startDrivenPassDaemon(t, "restarted", newClockDriver(t))
	if run := r.nodeRun(t, nodesCommandNode); run.State != store.NodeRunning {
		t.Fatalf("command node after the restart is %q, want running", run.State)
	}
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("command lines after the restart = %d, want 1", n)
	}

	stepReadoptTouch(t, release)
	r.awaitCheck(t, nodesCommandNode)
	r.passUntil(t, restarted, restartedAck, func() bool { return r.nodeEnded(t, nodesCommandNode) })
	if run := r.nodeRun(t, nodesCommandNode); run.State != store.NodeEnded || run.Outcome != "passed" {
		t.Fatalf("command node %q with outcome %q, want ended passed; output %q", run.State, run.Outcome, run.Output)
	}
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("command lines after the node ended = %d, want 1", n)
	}
	wantExit(t, restarted.stop(t), 0)
}

// TestWorkflowNodesGateRetryAfterRestartRunsEachAttemptOnce proves that a gate node that fails parks its epic, and that
// after a restart `epic retry` of the node reruns it once under its next attempt. The gate appends a line to a file
// outside the repository on each run, and passes only once the allow file exists. The file holds one line per attempt.
func TestWorkflowNodesGateRetryAfterRestartRunsEachAttemptOnce(t *testing.T) {
	t.Parallel()
	r := newNodesRig(t)
	lines := filepath.Join(r.f.root, "gate.lines")
	allow := filepath.Join(r.f.root, "gate.allow")
	script := fmt.Sprintf("echo run >> '%s'; test -e '%s'", lines, allow)
	gate := store.EpicGate{Name: nodesGate, Argv: []string{r.f.shell, "-c", script}, Limit: 60}
	seedNodesEpic(t, r, nodesGateText(), []store.EpicGate{gate})
	daemon, ack := r.startPassDaemon(t, "first")
	t.Cleanup(func() { clearHolders(t, r.stateDir) })

	r.passUntil(t, daemon, ack, func() bool { return r.attemptEnded(t, nodesGateNode) })
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("gate lines once its first attempt ended = %d, want 1; %s", n, r.attemptState(t, nodesGateNode))
	}
	r.passUntil(t, daemon, ack, func() bool { return r.nodeParked(t, nodesGateNode) })
	if run := r.nodeRun(t, nodesGateNode); run.State != store.NodeParked || r.epic(t).GetParked() == "" {
		t.Fatalf("gate node %q with the epic parked %q, want both parked", run.State, r.epic(t).GetParked())
	}
	if run := r.nodeRun(t, nodesGateNode); run.Outcome != "failed" || run.Attempt != 0 {
		t.Fatalf("parked gate node = outcome %q attempt %d, want failed at attempt 0", run.Outcome, run.Attempt)
	}
	if causes := r.triggerCauses(t); !slices.ContainsFunc(causes, func(cause string) bool {
		return strings.Contains(cause, "workflow node "+nodesGateNode+" failed")
	}) {
		t.Fatalf("planner triggers %q do not name node %s", causes, nodesGateNode)
	}
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("gate lines before the restart = %d, want 1", n)
	}

	killOrreryd(t, daemon)
	restarted, restartedAck := r.startDrivenPassDaemon(t, "restarted", newClockDriver(t))
	if run := r.nodeRun(t, nodesGateNode); run.State != store.NodeParked {
		t.Fatalf("gate node after the restart is %q, want parked", run.State)
	}
	if n := gateRunCount(t, lines); n != 1 {
		t.Fatalf("gate lines after the restart = %d, want 1", n)
	}

	stepReadoptTouch(t, allow)
	r.retryNode(t, nodesGateNode)
	r.passUntil(t, restarted, restartedAck, func() bool { return r.attemptEnded(t, nodesGateNode) })
	if n := gateRunCount(t, lines); n != 2 {
		t.Fatalf("gate lines once the retried attempt ended = %d, want one per attempt, 2; %s", n,
			r.attemptState(t, nodesGateNode))
	}
	r.passUntil(t, restarted, restartedAck, func() bool { return r.nodeEnded(t, nodesGateNode) })
	if run := r.nodeRun(t, nodesGateNode); run.State != store.NodeEnded || run.Outcome != "passed" || run.Attempt != 1 {
		t.Fatalf("gate node %q with outcome %q at attempt %d, want ended passed at its next attempt, 1",
			run.State, run.Outcome, run.Attempt)
	}
	if parked := r.epic(t).GetParked(); parked != "" {
		t.Fatalf("epic parked after the retry: %q, want unparked", parked)
	}
	if n := gateRunCount(t, lines); n != 2 {
		t.Fatalf("gate lines after the retry = %d, want one per attempt, 2", n)
	}
	wantExit(t, restarted.stop(t), 0)
}
