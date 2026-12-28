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

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// restartPrompt is the prompt of the session on host b. The fake claude streams its reply but waits until the release file
// exists in the session's directory before the last part, so the test holds the turn open through each restart and
// outage, and releases it last.
const restartPrompt = "TRICKLEHELD the session that survives restarts"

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

// launchLog records the sessions that agent b's holders launched, in order.
type launchLog struct {
	mu       sync.Mutex
	sessions []string
}

// add records a launch of the session id.
func (l *launchLog) add(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sessions = append(l.sessions, id)
}

// count returns how many launches of the session id are recorded.
func (l *launchLog) count(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, launched := range l.sessions {
		if launched == id {
			n++
		}
	}
	return n
}

// restartHolders is agent b's holder host: its Local, which launches each session under a holder of its own, and which
// records each launch in log. A launch is not released here, so the fake claude waits for the test.
type restartHolders struct {
	*holderhost.Local
	log *launchLog
}

// Launch starts the session as the Local does, and records the launch.
func (h restartHolders) Launch(ctx context.Context, spec holderhost.Spec) (*session.Attached, error) {
	sess, err := h.Local.Launch(ctx, spec)
	if err != nil {
		return nil, err
	}
	h.log.add(spec.Session)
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
	log        *launchLog
	// dir is the directory the session on b runs in.
	dir    string
	store  *store.Store
	host   *sessionHost
	keeper *fleetctl.Keeper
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
// their own. The directory the session runs in is made before the controller starts.
func newRestartFixture(t *testing.T) *restartFixture {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	f := &restartFixture{root: root, log: &launchLog{}, wake: make(chan struct{}, 1)}
	f.clock = newRestartClock(f.wake)
	t.Cleanup(func() { f.cleanup(t) })
	env := routingEnv{
		root: root, home: filepath.Join(root, "home"), config: filepath.Join(root, "config"),
		shell: testShell(t), claude: testClaude(t),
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
	f.dir = filepath.Join(env.home, "work")
	if err = os.MkdirAll(f.dir, 0o700); err != nil {
		t.Fatalf("make the session's directory: %v", err)
	}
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
	opts.nodeClock = f.clock
	keeper := newTestKeeper(st, []string{routingHostB, routingController}, f.now, f.clock.After)
	opts.fleet = &enginehost.Fleet{Router: discardRouter{}, Keeper: keeper, Work: keeper}
	f.keeper = keeper
	logger := slog.New(slog.DiscardHandler)
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	var host *sessionHost
	f.fireWhile(t, func() {
		runNodeOn(t, keeper, routingController, opts, f.getenv)
		host, err = startSessions(ctx, opts, routingController, st, discardRouter{}, logger, f.getenv)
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
	f.nextBeat(t) <- time.Time{}
}

func (f *restartFixture) nextBeat(t *testing.T) chan time.Time {
	t.Helper()
	var beat chan time.Time
	if !fireWaits(t.Context(), t, f.clocks(), f.agentDown(), func() (bool, <-chan struct{}) {
		beat = f.agentClock.takeBeat()
		return beat != nil, nil
	}) {
		t.Fatalf("the agent of %s armed no heartbeat", routingHostB)
	}
	return beat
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
	return f.log.count(id)
}

// requireWorking fails the test unless the session id is stored on b as working, was launched once, and has its holder on
// b. what names what the session has just come through.
func (f *restartFixture) requireWorking(t *testing.T, id, what string) {
	t.Helper()
	row, err := f.store.EngineSession(t.Context(), id)
	if err != nil {
		t.Fatalf("read engine row of session %s: %v", id, err)
	}
	if row.Host != routingHostB || row.State != string(protocol.StateWorking) {
		t.Errorf("after %s, session %s is stored on host %q in state %q, want host %q working",
			what, id, row.Host, row.State, routingHostB)
	}
	if n := f.launches(id); n != 1 {
		t.Errorf("after %s, b has launched session %s %d times, want 1", what, id, n)
	}
	holders, err := f.holders.Sessions(t.Context())
	if err != nil {
		t.Fatalf("list holders on %s: %v", routingHostB, err)
	}
	if !slices.Contains(holders, id) {
		t.Errorf("after %s, b has no holder of session %s: holders %v", what, id, holders)
	}
}

// awaitLive waits until the running controller holds a live session for id. While it waits, the fixture's due waits fire,
// so a follow that is handed to the agent again retries until the agent answers.
func (f *restartFixture) awaitLive(t *testing.T, id string) {
	t.Helper()
	waittest.Until(t, nil, "session "+id+" live on "+routingHostB, func() bool {
		f.fireNow()
		return slices.Contains(f.host.manager.Live(), id)
	})
}

// awaitDone waits until the stored state of session id is done, which is once its turn has ended. While it waits, the
// fixture's due waits fire, as awaitLive has them.
func (f *restartFixture) awaitDone(t *testing.T, id string) {
	t.Helper()
	awaitHistory(t, f.storePath, id, "session "+id+" is done", func(h store.EngineHistory) bool {
		f.fireNow()
		return h.State == string(protocol.StateDone)
	})
}

// TestRemoteRestart runs the controller and agent b in this process, and checks that a session on b outlives a restart of
// the controller, a restart of b's agent and an outage of b. The session runs on b throughout, and nothing relaunches it:
// each restart re-attaches it through b. While b does not answer, the session keeps its state. Once b answers, its turn
// goes on and ends.
func TestRemoteRestart(t *testing.T) {
	t.Parallel()
	f := newRestartFixture(t)
	id, err := f.host.manager.Start(t.Context(), enginehost.StartRequest{
		Dir: f.dir, Prompt: restartPrompt, Host: routingHostB,
	})
	if err != nil {
		t.Fatalf("start a session on %s: %v", routingHostB, err)
	}
	f.requireWorking(t, id, "its start")

	// A controller restart re-attaches the session, which keeps running.
	f.restartController(t)
	f.awaitLive(t, id)
	f.requireWorking(t, id, "the controller's restart")

	// A restart of b's agent keeps the session running. The controller's follow of its holder is handed to the new agent
	// again, which the end of the turn at the end of the test shows, since it comes through that follow.
	f.stopAgent(t)
	f.startAgent(t)
	f.awaitTake(t)
	f.requireWorking(t, id, "the restart of b's agent")

	// An outage of b leaves the session as it is, through a controller restart. The controller's time passes OfflineAfter
	// with no report from b, so b reads unreachable. Online counts a host heard exactly OfflineAfter ago as online, so the
	// time moves one step past it.
	f.stopAgent(t)
	f.advance(fleetctl.OfflineAfter + time.Second)
	if !f.awaitReach(t, false) {
		t.Fatalf("the controller never read %s unreachable", routingHostB)
	}
	f.requireWorking(t, id, "the outage of b")
	f.restartController(t)
	if !f.awaitReach(t, false) {
		t.Fatalf("the restarted controller never read %s unreachable", routingHostB)
	}
	f.requireWorking(t, id, "the controller's restart during the outage of b")

	// b answers again, so the session is live, and its turn ends once the test releases it.
	f.startAgent(t)
	f.awaitTake(t)
	f.beat(t)
	if !f.awaitReach(t, true) {
		t.Fatalf("the controller never read %s reachable again", routingHostB)
	}
	f.awaitLive(t, id)
	f.requireWorking(t, id, "the end of the outage of b")
	if err = os.WriteFile(filepath.Join(f.dir, fakeClaudeRelease), nil, 0o600); err != nil {
		t.Fatalf("release the fake claude of session %s: %v", id, err)
	}
	f.awaitDone(t, id)
	if n := f.launches(id); n != 1 {
		t.Errorf("session %s was launched %d times, want 1", id, n)
	}
}

// No pane or Design advertises this checkout, and it lies below folder suggestions.
func TestRemoteSessionCheckout(t *testing.T) {
	f := newRestartFixture(t)
	ctx := t.Context()
	repo := filepath.Join(f.dir, "team", "product", "app")
	child := filepath.Join(repo, "src")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	git := &hostexec.Local{Environ: f.env.environ}
	if _, err := git.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"init", "-q"}}); err != nil {
		t.Fatal(err)
	}
	const prior = "d311beeff00000000000000000000000"
	if err := f.store.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: "parent", Host: routingHostB, Dir: repo},
		store.EngineAdd{ID: prior, Host: routingHostB, Dir: child},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	project := func(id string) *v1.ProjectResponse {
		t.Helper()
		req := &v1.ProjectRequest{Id: id}
		if id == "" {
			req.ActiveSessionIds = []string{"parent", prior}
		}
		res, err := f.host.delivery.Project(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	// Seed the early exchange before the node learns the directory. The
	// two-client test exercises admission and receipt recovery.
	initial := project("")
	var early string
	for _, row := range initial.Threads {
		if row.Dir == child {
			early = row.Id
		}
	}
	if early == "" {
		t.Fatal(initial)
	}
	if err := f.store.ApplyEngine(ctx, []store.EngineOp{
		store.EngineAdd{ID: early, Kind: store.KindService, Host: routingHostB, Dir: child, State: "done"},
		store.EnginePrompt{
			ID:            early,
			Sender:        store.PromptSenderOwner,
			OwnerVerified: true,
			PromptID:      "early",
			Text:          "Why?",
		},
		store.ServiceReply{ID: early, Message: "reply", Text: "Unconfigured"},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.reportCheckouts(t)
	list := project("")
	key := list.Repositories["parent"]
	if key == "" || list.Repositories[prior] != key || project(prior).Repositories[prior] != key {
		t.Fatalf("deep remote checkout split across projects: %v", list)
	}
	if len(list.Threads) != 2 || list.Threads[1].Dir != repo || list.Threads[1].Host != routingHostB ||
		list.Threads[1].RepositoryId != key {
		t.Fatal("expected just the Scheduler and one remote Shipper", list)
	}
	canonical := list.Threads[1].Id
	f.restartController(t)
	for _, id := range []string{canonical, early} {
		res := project(id)
		if len(res.Threads) != 1 || res.Threads[0].RepositoryId != key || res.Threads[0].Summary != "Unconfigured" ||
			len(res.HistoryIds) != 2 || !slices.Contains(res.HistoryIds, canonical) ||
			!slices.Contains(res.HistoryIds, early) {
			t.Fatal(res)
		}
	}
}

// Drain the fixture's initial report, then let the agent learn the directories
// and report their checkouts. A tick is rearmed before discovery finishes.
// Health follows the checkout callback when only one tick is fired at a time.
func (f *restartFixture) reportCheckouts(t *testing.T) {
	t.Helper()
	guard, stop := waittest.Guard(t)
	defer stop()
	for tick := range 3 {
		if tick != 0 {
			f.advance(fleetctl.HeartbeatInterval)
			f.beat(t)
		}
		waittest.Until(t, nil, "health after checkout report", func() bool {
			_, heard, err := f.keeper.Health(t.Context(), routingHostB)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-guard:
				t.Fatalf("last remote health report at %v, waiting for %v", heard, f.now())
			default:
			}
			return heard.Equal(f.now())
		})
	}
}
