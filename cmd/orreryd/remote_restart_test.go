package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// restartStepID is the id of the no-epic step the test starts on host b, in the form a step id takes.
const restartStepID = "3c6f9a2e8b1d4f705e4a9c2b7d1f8e06"

// restartLostStepID is the id of a second step the test starts on host b beside the first. Its holder is cleared while
// b does not answer, so it is gone when b answers, and the step ends failed.
const restartLostStepID = "e5d2c8b1a7f04c3e9b6d1a8f2c7e4b90"

// restartPrompt is the prompt of each step. The fake claude answers it as a read-only step whose turn waits until the
// release file exists in its worktree, so the test holds each step open through each restart and outage, and releases
// it last.
const restartPrompt = "READDONE the step that survives restarts"

// restartFires bounds the waits that one fireWaits fires before it fails, so a signal that never arrives fails the
// test.
const restartFires = 100000

// restartClock is a clock of these tests. Each wait armed on it is recorded as it is armed, and fires only when fireAll
// fires it, so no wait runs on the real clock. A wait shorter than node.DefaultBound fires as soon as fireAll sees it, and
// a wait of node.DefaultBound or longer fires only when fireWaits may expire it. The clocks of a fixture share one signal,
// which each armed wait sends on, so a fireWaits that waits wakes on any of them.
type restartClock struct {
	mu      sync.Mutex
	pending []*restartWait
	signal  chan struct{}
}

// restartWait is one wait a restartClock arms. Its fire channel receives once, when the wait is fired.
type restartWait struct {
	d    time.Duration
	fire chan time.Time
}

// newRestartClock returns a restartClock with no waits armed, which signals on signal as each wait is armed.
func newRestartClock(signal chan struct{}) *restartClock {
	return &restartClock{signal: signal}
}

// After records a wait of d, and returns the channel that receives once the wait is fired.
func (c *restartClock) After(d time.Duration) <-chan time.Time {
	w := &restartWait{d: d, fire: make(chan time.Time, 1)}
	c.mu.Lock()
	c.pending = append(c.pending, w)
	c.mu.Unlock()
	select {
	case c.signal <- struct{}{}:
	default:
	}
	return w.fire
}

// fireOne fires the first pending wait that expire lets pass, and reports whether it fired one. A wait of
// node.DefaultBound or longer passes only when expire is set.
func (c *restartClock) fireOne(expire bool) bool {
	c.mu.Lock()
	i := slices.IndexFunc(c.pending, func(w *restartWait) bool { return expire || w.d < node.DefaultBound })
	if i < 0 {
		c.mu.Unlock()
		return false
	}
	w := c.pending[i]
	c.pending = slices.Delete(c.pending, i, i+1)
	c.mu.Unlock()
	w.fire <- time.Time{}
	return true
}

// fireAll fires each wait that the clocks hold and that expire lets pass, and returns how many it fired.
func fireAll(clocks []*restartClock, expire bool) int {
	fired := 0
	for _, c := range clocks {
		for c.fireOne(expire) {
			fired++
		}
	}
	return fired
}

// fireWaits fires the waits of clocks, as they are armed, until done reports that the signal the test awaits has arrived.
// done returns whether it has, and the channel that closes at the signal's next change, which wakes the loop. A wait of
// node.DefaultBound or longer fires only when expire is set (see restartClock). It returns false when ctx ends first, and
// fails the test once restartFires waits have fired without the signal.
func fireWaits(
	ctx context.Context, t *testing.T, clocks []*restartClock, expire bool, done func() (bool, <-chan struct{}),
) bool {
	t.Helper()
	fired := 0
	for {
		arrived, changed := done()
		if arrived {
			return true
		}
		if n := fireAll(clocks, expire); n > 0 {
			fired += n
			if fired >= restartFires {
				t.Fatalf("the signal did not arrive after %d waits fired", restartFires)
			}
			continue
		}
		select {
		case <-changed:
		case <-clocks[0].signal:
		case <-ctx.Done():
			return false
		}
	}
}

// agentClock is the clock of an agent in these tests. Its reconnect waits are armed on waits, which fireWaits fires as it
// fires the controller's. Its heartbeat waits are held in beats instead, so the agent reports a heartbeat only when the test
// fires one (see restartFixture.beat).
type agentClock struct {
	waits *restartClock
	mu    sync.Mutex
	beats []chan time.Time
}

// After arms a reconnect wait on waits, or a heartbeat wait in beats, and returns the channel that receives once it fires.
func (c *agentClock) After(d time.Duration) <-chan time.Time {
	if d != fleetctl.HeartbeatInterval {
		return c.waits.After(d)
	}
	beat := make(chan time.Time, 1)
	c.mu.Lock()
	c.beats = append(c.beats, beat)
	c.mu.Unlock()
	select {
	case c.waits.signal <- struct{}{}:
	default:
	}
	return beat
}

// takeBeat removes the oldest heartbeat wait the agent has armed, and returns it. It returns nil when none is armed.
func (c *agentClock) takeBeat() chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.beats) == 0 {
		return nil
	}
	beat := c.beats[0]
	c.beats = c.beats[1:]
	return beat
}

// restartHolders is agent b's holder host: its Local, which launches each session under a holder of its own, and which
// records each launch in log. A launch is not released here, so the fake claude waits for the test.
type restartHolders struct {
	*holderhost.Local
	log *routingLog
}

// Launch starts the session as the Local does, and records the launch.
func (h restartHolders) Launch(ctx context.Context, spec holderhost.Spec) (*session.Attached, error) {
	sess, err := h.Local.Launch(ctx, spec)
	if err != nil {
		return nil, err
	}
	h.log.add(routingEvent{kind: "launch", host: routingHostB, session: spec.Session, agent: spec.Agent})
	return sess, nil
}

// restartFixture is the controller and agent b of these tests, in this process over a real relay. The controller restarts
// over the same store and state directory, and its relay keeps the address it had. Agent b restarts over the same state
// directory, so its holders outlive each restart of either side, and its Take reconnects to the restarted controller.
//
// The controller's clock is the clock of its holder and retry waits and of its Keeper's timers, and the agent's is its
// clock. The Keeper's time is routingNow, moved forward by advance, so b reads unreachable once the test moves it past
// fleetctl.OfflineAfter with no report from b.
type restartFixture struct {
	env        routingEnv
	getenv     func(string) string
	secretFile string
	root       string
	storePath  string
	agentDir   string
	relay      string
	holders    *holderhost.Local
	log        *routingLog
	repo       string
	base       string
	store      *store.Store
	host       *sessionHost
	keeper     *fleetctl.Keeper
	// wake is the signal the clocks of the fixture share.
	wake       chan struct{}
	clock      *restartClock
	agentClock *agentClock
	agent      *relayAgent
	// offset is how far the Keeper's time has moved past routingNow, in nanoseconds (see advance).
	offset atomic.Int64
	// cancel ends the controller's context, which serve's signal context ends before sessions.stop() runs.
	cancel context.CancelFunc
}

// newRestartFixture starts agent b and the controller, which lists b in its hosts file, over a store and state directory of
// their own. The repository the steps run in is made before the controller starts.
func newRestartFixture(t *testing.T) *restartFixture {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	f := &restartFixture{root: root, log: newRoutingLog(), wake: make(chan struct{}, 1)}
	f.clock = newRestartClock(f.wake)
	t.Cleanup(func() { f.cleanup(t) })
	env := routingEnv{
		root: root, home: filepath.Join(root, "home"), config: filepath.Join(root, "config"),
		shell: eventWakeShell(t), claude: eventWakeClaude(t),
	}
	env.claudeDir = filepath.Join(env.home, ".claude")
	env.secret = relaySecret
	stateEnv := map[string]string{
		"XDG_STATE_HOME":      filepath.Join(root, "state"),
		"XDG_CONFIG_HOME":     env.config,
		"HOME":                env.home,
		"CLAUDE_CONFIG_DIR":   env.claudeDir,
		"GIT_CONFIG_GLOBAL":   "/dev/null",
		"GIT_CONFIG_NOSYSTEM": "1",
	}
	env.environ = routingEnviron(stateEnv)
	f.env = env
	f.getenv = func(key string) string { return stateEnv[key] }
	f.agentDir = filepath.Join(root, "agent-"+routingHostB)
	if err = os.Mkdir(f.agentDir, 0o700); err != nil {
		t.Fatalf("make agent %s state directory: %v", routingHostB, err)
	}
	f.holders = holderhost.NewLocal(holderhost.LocalConfig{
		Shell: env.shell, Claude: env.claude, Environ: env.environ, StateDir: f.agentDir, CronHook: true,
	})
	f.secretFile = relaySecretFile(t)
	writeRoutingFile(t, filepath.Join(env.config, "orrery", "hosts.toml"), fmt.Sprintf(
		"name = %q\n\n[[hosts]]\nname = %q\naddress = %q\n", routingController, routingHostB,
		net.JoinHostPort(routingAddrB, "1"),
	))
	writeRoutingFile(t, filepath.Join(env.config, "orrery", "role-definitions.toml"),
		roleDefinitionsText(routingImplementer))
	f.repo, f.base = restartRepoIn(t, env.environ, filepath.Join(env.home, "repo"))
	f.storePath = mustStorePath(t, f.getenv)
	storetest.Seed(t, f.storePath)
	f.relay = reserveAddr(t)
	// Agent b starts first. Its Take cannot reach the relay until the controller listens, so it waits to reconnect, and the
	// wait fires as the controller starts.
	f.startAgent(t)
	f.startController(t)
	f.beat(t)
	if !f.awaitReach(t, true) {
		t.Fatalf("the controller never read %s reachable", routingHostB)
	}
	return f
}

// restartRepo makes a repository at dir with one commit, as restartRepoIn does in the process's own environment, and
// returns its path and that commit.
func restartRepo(t *testing.T, dir string) (string, string) {
	t.Helper()
	return restartRepoIn(t, nil, dir)
}

// restartRepoIn makes a repository at dir with one commit, whose git runs in environ, and returns its path and that
// commit. The fake claude writes its release file into the worktree, so the repository excludes it.
func restartRepoIn(t *testing.T, environ []string, dir string) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make repository: %v", err)
	}
	fixtureGit(t, environ, dir, "init", "-q", "-b", "main")
	fixtureGit(t, environ, dir, "config", "user.name", "Test")
	fixtureGit(t, environ, dir, "config", "user.email", "test@example.invalid")
	fixtureGit(t, environ, dir, "config", "commit.gpgsign", "false")
	writeRoutingFile(t, filepath.Join(dir, ".git", "info", "exclude"), "fakeclaude.*\n")
	writeRoutingFile(t, filepath.Join(dir, "README"), "base\n")
	fixtureGit(t, environ, dir, "add", "-A")
	fixtureGit(t, environ, dir, "commit", "-q", "-m", "base")
	return dir, fixtureGit(t, environ, dir, "rev-parse", "HEAD")
}

// startAgent starts agent b, whose Take and Report dial the relay from b's loopback address. Its holders are under the
// fixture's agent directory, and its launches are recorded in the fixture's log. Each start has a clock of its own, so
// the waits of a stopped agent never fire.
func (f *restartFixture) startAgent(t *testing.T) {
	t.Helper()
	f.agentClock = &agentClock{waits: newRestartClock(f.wake)}
	f.agent = &relayAgent{cfg: relayAgentConfig{
		name: routingHostB, relay: f.relay, bind: routingAddrB, secret: f.env.secret,
		holders: restartHolders{Local: f.holders, log: f.log}, stateDir: f.agentDir,
		roots: []string{f.env.root}, configDir: f.env.config, claudeDir: f.env.claudeDir,
		clock: f.agentClock, environ: f.env.environ,
	}}
	f.agent.start(t)
}

// stopAgent stops agent b's Take and Report, so the relay has no stream from b, and b stops answering. It does nothing when
// the agent does not run.
func (f *restartFixture) stopAgent(t *testing.T) {
	t.Helper()
	if f.agent != nil {
		f.agent.stop(t)
	}
}

// agentDown reports whether no agent serves b now. Only then does a Bound wait fire: a request to a live agent is not
// cut short, and a request to a down agent fails whether its Bound passes or not.
func (f *restartFixture) agentDown() bool {
	return f.agent == nil || !f.agent.running()
}

// clocks returns the clocks of the fixture: the controller's and the current agent's reconnect waits.
func (f *restartFixture) clocks() []*restartClock {
	return []*restartClock{f.clock, f.agentClock.waits}
}

// fireNow fires each wait of the fixture's clocks that is due, once, without waiting for any.
func (f *restartFixture) fireNow() {
	fireAll(f.clocks(), f.agentDown())
}

// now returns the Keeper's time: routingNow, moved forward by advance.
func (f *restartFixture) now() time.Time {
	return routingNow().Add(time.Duration(f.offset.Load()))
}

// advance moves the Keeper's time forward by d. Each host the controller last heard before d has passed reads silent.
func (f *restartFixture) advance(d time.Duration) {
	f.offset.Add(int64(d))
}

// startController starts the controller over the fixture's store and state directory, with b listed in its hosts file.
// Once it has started, the Take of b is open when agent b runs, so calls to b are answered.
func (f *restartFixture) startController(t *testing.T) {
	t.Helper()
	st, err := store.Open(t.Context(), f.storePath, storetest.NoSync())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	f.store = st
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", f.env.shell, "--claude", f.env.claude,
		"--socket", filepath.Join(f.root, "orreryd.sock"), "--host", routingController,
		"--fleet-secret", f.secretFile, "--relay-listen", f.relay,
	}, f.getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.orrery = routingController
	opts.environ = f.env.environ
	opts.relayWhoIs = routingWhoIs{}
	opts.fleetRuntime = syntheticFleetRuntime(t)
	opts.nodeClock = f.clock
	keeper := newTestKeeper(st, []string{routingHostB, routingController}, f.now, f.clock.After)
	opts.fleet = &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
	f.keeper = keeper
	logger := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	var host *sessionHost
	f.fireWhile(t, func() {
		runNodeOn(t, keeper, routingController, opts, f.getenv)
		host, err = startSessions(ctx, opts, routingController, st, &recordingRouter{}, logger, f.getenv)
	})
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	f.host = host
	if f.agent.running() {
		f.awaitTake(t)
	}
}

// fireWhile runs call, and fires the waits of the fixture's clocks until call returns, as fireWaits fires them. Its context
// never ends, so fireWaits returns once call has.
func (f *restartFixture) fireWhile(t *testing.T, call func()) {
	t.Helper()
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		call()
	}()
	fireWaits(context.Background(), t, f.clocks(), f.agentDown(), func() (bool, <-chan struct{}) {
		select {
		case <-returned:
			return true, returned
		default:
			return false, returned
		}
	})
}

// awaitTake waits until the open Take of b takes the controller's calls. While it waits, the fixture's due waits fire, so an
// agent that reconnects after a restart of the controller does.
func (f *restartFixture) awaitTake(t *testing.T) {
	t.Helper()
	awaitTakeOpen(t, f.keeper, routingHostB, f.wake, f.fireNow)
}

// beat makes agent b report a heartbeat: it fires the heartbeat wait that the agent armed, once its Report has armed one,
// and returns once the wait has fired. The fixture's clocks fire as it waits.
func (f *restartFixture) beat(t *testing.T) {
	t.Helper()
	var beat chan time.Time
	if !fireWaits(t.Context(), t, f.clocks(), f.agentDown(), func() (bool, <-chan struct{}) {
		beat = f.agentClock.takeBeat()
		return beat != nil, nil
	}) {
		t.Fatalf("the agent of %s armed no heartbeat", routingHostB)
	}
	beat <- time.Time{}
}

// awaitReach waits until the controller reads b reachable, or unreachable, as its Keeper reads it, and reports false when
// the test's context ends first. While it waits, the fixture's clocks fire.
func (f *restartFixture) awaitReach(t *testing.T, reachable bool) bool {
	t.Helper()
	return fireWaits(t.Context(), t, f.clocks(), f.agentDown(), func() (bool, <-chan struct{}) {
		now, changed := f.keeper.Reach(routingHostB)
		return now == reachable, changed
	})
}

// restartController stops the controller and starts it again over the same store and state directory, as a restart does.
func (f *restartFixture) restartController(t *testing.T) {
	t.Helper()
	if err := f.stopController(t); err != nil {
		t.Fatalf("stop controller: %v", err)
	}
	f.startController(t)
}

// stopController stops the controller as serve does: its context ends first, then its sessions stop, and then its store
// closes. It returns the errors that the stop and the close returned.
func (f *restartFixture) stopController(t *testing.T) error {
	t.Helper()
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
	var stopErr error
	if f.host != nil {
		f.fireWhile(t, func() { stopErr = f.host.stop() })
		f.host = nil
	}
	var closeErr error
	if f.store != nil {
		closeErr = f.store.Close()
		f.store = nil
	}
	return errors.Join(stopErr, closeErr)
}

// cleanup stops the controller, stops agent b and removes the state directory, in that order, so the controller's calls end
// before the agent leaves.
func (f *restartFixture) cleanup(t *testing.T) {
	t.Helper()
	if err := f.stopController(t); err != nil {
		t.Errorf("stop controller: %v", err)
	}
	f.stopAgent(t)
	if err := os.RemoveAll(f.root); err != nil {
		t.Errorf("remove %s: %v", f.root, err)
	}
}

// launches returns how many times b launched the session id.
func (f *restartFixture) launches(id string) int {
	n := 0
	for _, e := range f.log.snapshot() {
		if e.kind == "launch" && e.host == routingHostB && e.session == id {
			n++
		}
	}
	return n
}

// restartState is what the test reads of the step on b: its engine row and its step row.
type restartState struct {
	engine store.EngineRow
	step   store.StepRow
}

// state reads the engine row and the step row of the step id on b.
func (f *restartFixture) state(t *testing.T, id string) restartState {
	t.Helper()
	engine, err := f.store.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read engine row of step %s: %v", id, err)
	}
	step, err := f.host.steps.Status(t.Context(), id)
	if err != nil {
		t.Fatalf("read step row of step %s: %v", id, err)
	}
	return restartState{engine: engine, step: step}
}

// same reports whether s and o hold the same host, state, reason, end and return of the step, which a restart or an
// outage leaves as it is.
func (s restartState) same(o restartState) bool {
	return s.engine.Host == o.engine.Host && s.engine.State == o.engine.State && s.engine.Reason == o.engine.Reason &&
		s.step.End == o.step.End && s.step.Status == o.step.Status && s.step.Result == o.step.Result &&
		s.step.Reason == o.step.Reason
}

// awaitStepEnds returns the rows of the steps that the subscription sub reports ended, by id, once n of them have
// ended, and fails the test when the test's context ends first. The subscription reports each end once. While it waits,
// it fires the fixture's clocks, so a follow that is handed to the agent again retries until the agent answers.
func (f *restartFixture) awaitStepEnds(t *testing.T, sub *enginehost.StepSubscription, n int) map[string]store.StepRow {
	t.Helper()
	ended := map[string]store.StepRow{}
	fireWaits(t.Context(), t, f.clocks(), f.agentDown(), func() (bool, <-chan struct{}) {
		for _, row := range sub.Take() {
			if row.End != "" {
				ended[row.ID] = row
			}
		}
		return len(ended) >= n, sub.Ready()
	})
	if len(ended) < n {
		t.Fatalf("%d of %d steps ended before the test did", len(ended), n)
	}
	return ended
}

// TestRemoteRestart runs the controller and agent b in this process, and checks that step sessions on b outlive a
// restart of the controller, a restart of b's agent and an outage of b. Both steps run on b throughout, and nothing
// relaunches them: each restart re-attaches them through b. While b does not answer, neither step ends or fails. Once b
// answers, the step whose holder is still there resumes and ends once with its return stored, and the step whose holder
// is gone ends failed.
func TestRemoteRestart(t *testing.T) {
	t.Parallel()
	f := newRestartFixture(t)
	steps := []string{restartStepID, restartLostStepID}
	t.Run("a controller restart re-attaches the steps on b, which keep running", func(t *testing.T) {
		for _, id := range steps {
			if _, err := f.host.steps.Start(t.Context(), enginehost.StepStart{
				ID: id, Agent: routingImplementer, Prompt: restartPrompt,
				Workspace: f.repo, Revision: f.base, ReadOnly: true, Host: routingHostB, Schema: routingStatusSchema,
			}); err != nil {
				t.Fatalf("start step %s on b: %v", id, err)
			}
			if n := f.launches(id); n != 1 {
				t.Fatalf("b launched step %s %d times before the restart, want 1", id, n)
			}
		}
		f.restartController(t)
		holders, err := f.holders.Sessions(t.Context())
		if err != nil {
			t.Fatalf("list holders on %s: %v", routingHostB, err)
		}
		for _, id := range steps {
			state := f.state(t, id)
			if state.engine.Host != routingHostB || state.engine.State != "working" {
				t.Errorf("the restarted controller stores step %s as host %q in state %q, want host %q working",
					id, state.engine.Host, state.engine.State, routingHostB)
			}
			if state.step.End != "" {
				t.Errorf("the controller restart ended step %s: %q", id, state.step.End)
			}
			if !f.host.manager.StepLive(id) {
				t.Errorf("the restarted controller holds no live session for step %s", id)
			}
			if n := f.launches(id); n != 1 {
				t.Errorf("the controller restart launched step %s again: %d launches, want 1", id, n)
			}
			if !slices.Contains(holders, id) {
				t.Errorf("b has no holder of step %s after the controller restart: holders %v", id, holders)
			}
		}
	})
	t.Run("a restart of b's agent keeps the steps running on b", func(t *testing.T) {
		// The controller's follow of each holder is handed to the new agent again. That the follow came through is shown
		// by the first step's return reaching the controller at the end of the test, since that return comes through the
		// follow, delivered again to the new agent.
		f.stopAgent(t)
		f.startAgent(t)
		f.awaitTake(t)
		for _, id := range steps {
			state := f.state(t, id)
			if state.engine.State != "working" || state.step.End != "" {
				t.Errorf("the restart of b's agent left step %s %q, ended %q, want working and not ended",
					id, state.engine.State, state.step.End)
			}
			if n := f.launches(id); n != 1 {
				t.Errorf("the restart of b's agent launched step %s again: %d launches, want 1", id, n)
			}
		}
	})
	t.Run("an outage of b neither ends nor fails the steps, through a controller restart", func(t *testing.T) {
		before := map[string]restartState{}
		for _, id := range steps {
			before[id] = f.state(t, id)
		}
		f.stopAgent(t)
		// The controller's time passes OfflineAfter with no report from b, so b reads unreachable. Online counts a host
		// heard exactly OfflineAfter ago as online, so the time moves one step past it.
		f.advance(fleetctl.OfflineAfter + time.Second)
		if !f.awaitReach(t, false) {
			t.Fatalf("the controller never read %s unreachable", routingHostB)
		}
		// The holder of the second step is cleared while b does not answer. The holder is under b's state directory,
		// which the clear reaches without the agent, and the clear stops the holder's process. So the step's holder is
		// gone when b answers.
		if err := f.holders.Clear(t.Context(), restartLostStepID); err != nil {
			t.Fatalf("clear the holder of step %s: %v", restartLostStepID, err)
		}
		f.restartController(t)
		// The restarted controller reads b unreachable too, which the test waits for before it reads the steps.
		if !f.awaitReach(t, false) {
			t.Fatalf("the restarted controller never read %s unreachable", routingHostB)
		}
		for _, id := range steps {
			after := f.state(t, id)
			if !before[id].same(after) {
				t.Errorf("the outage of %s and the controller restart changed step %s: before %+v, after %+v",
					routingHostB, id, before[id], after)
			}
			if after.step.End != "" {
				t.Errorf("step %s ended during the outage of %s: %q", id, routingHostB, after.step.End)
			}
		}
	})
	t.Run("b answering resumes the step with its holder, and fails the step whose holder is gone", func(t *testing.T) {
		// The last subtest: the ones above share f and run in order, so this one runs after they have all ended.
		// tparallel reads t.Parallel only in a body's first block, so it comes before the branches below.
		t.Parallel()
		f.startAgent(t)
		f.awaitTake(t)
		f.beat(t)
		if !f.awaitReach(t, true) {
			t.Fatalf("the controller never read %s reachable again", routingHostB)
		}
		sub, err := f.host.steps.Subscribe(t.Context(), steps)
		if err != nil {
			t.Fatalf("subscribe to the steps: %v", err)
		}
		defer sub.Close()
		state := f.state(t, restartStepID)
		if state.step.End != "" {
			t.Fatalf("step %s ended before it was released: %q", restartStepID, state.step.End)
		}
		if err = os.WriteFile(filepath.Join(state.step.Worktree, fakeClaudeRelease), nil, 0o600); err != nil {
			t.Fatalf("release the fake claude of step %s: %v", restartStepID, err)
		}
		ended := f.awaitStepEnds(t, sub, len(steps))
		// A step stores its end before its finish removes its worktree and stops its session on b. Stop returns once a
		// step's finish has ended, so the controller is stopped only after the finish's calls to b are answered.
		for _, id := range steps {
			if err := f.host.steps.Stop(t.Context(), id); err != nil {
				t.Fatalf("wait for the finish of step %s: %v", id, err)
			}
		}
		end := ended[restartStepID]
		if end.End != "done" || end.Result == "" {
			t.Errorf("step %s ended %q with %q, want done with its return stored", restartStepID, end.End, end.Result)
		}
		lost := ended[restartLostStepID]
		if lost.End != "failed" || lost.Reason == "" {
			t.Errorf("step %s ended %q for %q, want failed with its reason", restartLostStepID, lost.End, lost.Reason)
		}
		for _, id := range steps {
			if n := f.launches(id); n != 1 {
				t.Errorf("step %s was launched %d times, want 1", id, n)
			}
		}
		// Each end is stored once: a restart after the ends leaves each ended step as it is.
		f.restartController(t)
		for _, id := range steps {
			want, after := ended[id], f.state(t, id)
			if after.step.End != want.End || after.step.Result != want.Result || !after.step.Ended.Equal(want.Ended) {
				t.Errorf("step %s changed after its end and a restart: ended %q with %q, now %q with %q",
					id, want.End, want.Result, after.step.End, after.step.Result)
			}
		}
	})
}
