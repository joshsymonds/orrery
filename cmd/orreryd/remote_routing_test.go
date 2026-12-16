package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/gates"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
	"github.com/joshsymonds/orrery/internal/workflow"
)

// Synthetic names and addresses only. routingController is the controller's own host name, which --host names, and
// routingNode is the controller's node on the tailnet, which each agent admits. Agents a and b hold no listener: each
// dials the relay from its own loopback address, so the fake WhoIs names each by its address. routingEpic is the epic
// stored on host b, and routingLocalEpic the epic stored on the controller.
const (
	routingController   = "synthetic-controller-host"
	routingNode         = "synthetic-controller"
	routingEpic         = "synthetic-repo-0a1b2c3/epic-remote-routing"
	routingLocalEpic    = "synthetic-repo-4d5e6f7/epic-local-routing"
	routingHostA        = "a"
	routingHostB        = "b"
	routingAddrA        = "127.0.0.2"
	routingAddrB        = "127.0.0.3"
	routingControllerIP = "127.0.0.1"
	// routingStepID is the id of the no-epic step the test starts on host b, in the form a step id takes.
	routingStepID = "5e0bb2c4d7a1490f8e3c6d2a9b1f0e74"
)

// The implementer and release steps name their roles. The epic names the reviewer and judge roles itself.
const (
	routingImplementer = "implementer"
	routingReviewer    = "orrery-reviewer"
	routingJudge       = "orrery-judge"
	routingReleaseRole = "release"
)

// routingRelayListen is the --relay-listen of the routing fixture's controller: a free loopback port, which the relay's own
// bind picks, so no other listener can take the port between a choice and the bind, as one did while packages ran in
// parallel on the gate box ("bind: address already in use").
const routingRelayListen = "127.0.0.1:0"

// routingStepTrigger is the keyword the fake claude answers as the implementer. It is the unused $0 of the gate's argv,
// which the implementer's brief names as the gate it runs, and which the reviewer's prompt does not carry, so the
// reviewer is not answered as an implementer that commits.
const routingStepTrigger = "STEPDONE"

// routingReleaseStep is the release step the epic on host b runs, and routingReleaseThen the promise its release judge
// checks. The step's text holds RELEASEDONE, which the fake claude answers with one commit and the evidence that releases
// the epic. The promise holds no keyword, since the release step's prompt carries it too.
const (
	routingReleaseStep = "RELEASEDONE tag the release"
	routingReleaseThen = "the release is tagged on main"
)

// routingStatusSchema is the schema of a step's return that the no-epic step names: an object whose status is a string.
const routingStatusSchema = `{"type":"object","additionalProperties":false,"required":["status"],` +
	`"properties":{"status":{"type":"string"},"summary":{"type":"string"}}}`

// routingConclusion is the conclusion the evidence judge checks. It holds JUDGEHOLDS, which the fake claude answers as
// a judge that holds it.
const routingConclusion = "JUDGEHOLDS"

// routingWhoIs names each address by its IP. The controller, at routingControllerIP, is routingNode, and every address
// names the node whose Addresses hold its IP, so the relay admits a connection from an agent's loopback address as the
// host that address is listed as in hosts.toml. Every peer is signed in as relayOwnerLogin, the login the relay admits.
type routingWhoIs struct{}

// WhoIs implements node.WhoIs.
func (routingWhoIs) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("split %s: %w", addr, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", host, err)
	}
	// Each node has its own synthetic StableID, which the journal endpoint and the host principals are keyed by.
	peer := &tailcfg.Node{
		StableID:  tailcfg.StableNodeID("synthetic-node-" + host),
		Addresses: []netip.Prefix{netip.PrefixFrom(ip, ip.BitLen())},
	}
	if host == routingControllerIP {
		peer.ComputedName = routingNode
	}
	return &apitype.WhoIsResponse{Node: peer, UserProfile: &tailcfg.UserProfile{LoginName: relayOwnerLogin}}, nil
}

// routingEnv is what the controller and the agents share: the shell and the fake claude, the environment holders run
// under, the directories the agents admit, and the fleet secret.
type routingEnv struct {
	root, home, config, claudeDir string
	shell, claude                 string
	environ                       []string
	secret                        string
}

// routingEnviron returns the process's own environment with each key of env set to its value. A fixture passes the
// result to each process it runs and to each git it makes, so the fixture's state directories and config are read from
// it without setting them on the process, which would keep the fixture's tests from running in parallel.
func routingEnviron(env map[string]string) []string {
	var out []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if _, set := env[key]; !set {
			out = append(out, kv)
		}
	}
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	return out
}

// fixtureGit runs git in dir with environ as its environment, under a test identity, and returns its trimmed output. It
// fails the test on error. A nil environ is the process's own environment.
func fixtureGit(t *testing.T, environ []string, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = environ
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// routingEvent is one thing the test watches: a session that an agent's holders launched, or a git call the controller
// made on a host. A launch names the host, the session and the claude agent it named. A git call names the host, the
// repository and the arguments.
type routingEvent struct {
	kind    string
	host    string
	session string
	agent   string
	agents  string
	effort  string
	dir     string
	args    []string
}

// routingLog records the events of a run in the order they happened. await waits on a signal that closes each time an
// event is added, so a waiter sees every event recorded before it waits as well as each one after.
type routingLog struct {
	mu      sync.Mutex
	events  []routingEvent
	changed chan struct{}
}

// newRoutingLog returns an empty routingLog.
func newRoutingLog() *routingLog {
	return &routingLog{changed: make(chan struct{})}
}

// add records e, and wakes each waiter.
func (l *routingLog) add(e routingEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
	close(l.changed)
	l.changed = make(chan struct{})
}

// snapshot returns the events recorded so far.
func (l *routingLog) snapshot() []routingEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// await returns once ok holds for the events recorded so far, and reports false when ctx ends first.
func (l *routingLog) await(ctx context.Context, ok func([]routingEvent) bool) bool {
	for {
		l.mu.Lock()
		if ok(l.events) {
			l.mu.Unlock()
			return true
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// launchedAgents returns the claude agents named by the launches on host, each once.
func (l *routingLog) launchedAgents(host string) []string {
	var out []string
	for _, e := range l.snapshot() {
		if e.kind == "launch" && e.host == host && e.agent != "" && !slices.Contains(out, e.agent) {
			out = append(out, e.agent)
		}
	}
	return out
}

// routingHolders is an agent's holder host in these tests. Before a launch it writes the fake claude's release file into
// the session's directory, so the fake claude answers its turn as soon as it starts. After a launch it records the
// launch, and for a planner it answers the planner's turn. Every other op is the agent's Local's.
type routingHolders struct {
	*holderhost.Local
	host string
	log  *routingLog
	// planned answers a planner's launch, as the planner's own return would, with the planner's turn completed.
	planned func(ctx context.Context) error
}

// Launch releases the session's fake claude, starts the session as the Local does, records it, and, for a planner,
// answers its turn.
func (h routingHolders) Launch(ctx context.Context, spec holderhost.Spec) (*session.Attached, error) {
	if err := os.WriteFile(filepath.Join(spec.Dir, fakeClaudeRelease), nil, 0o600); err != nil {
		return nil, fmt.Errorf("release the fake claude of %s: %w", spec.Session, err)
	}
	sess, err := h.Local.Launch(ctx, spec)
	if err != nil {
		return nil, err
	}
	h.log.add(
		routingEvent{
			kind:    "launch",
			host:    h.host,
			session: spec.Session,
			agent:   spec.Agent,
			agents:  spec.Agents,
			effort:  spec.Effort,
		},
	)
	if spec.Agent == "planner" && h.planned != nil {
		if err = h.planned(ctx); err != nil {
			return nil, fmt.Errorf("answer the planner of %s: %w", spec.Session, err)
		}
	}
	return sess, nil
}

// fakeClaudeRelease is the file the fake claude waits for in its directory before it answers the turn that waits.
const fakeClaudeRelease = "fakeclaude.release"

// routingGit is a host the controller reaches in these tests: a Recorder of its calls, and the log each git call goes
// to after it returns. Once a worktree is added the fake claude of the step that runs in it is released, as the agents'
// holders release a session before it starts.
type routingGit struct {
	*hostexectest.Recorder
	host string
	log  *routingLog
}

// Git records the call through the Recorder, then logs it, and releases the fake claude of a worktree it adds.
func (g routingGit) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	out, err := g.Recorder.Git(ctx, call)
	if err != nil {
		return out, err
	}
	if path := worktreePath(call.Args); path != "" {
		if err = os.WriteFile(filepath.Join(path, fakeClaudeRelease), nil, 0o600); err != nil {
			return out, fmt.Errorf("release the fake claude of worktree %s: %w", path, err)
		}
	}
	g.log.add(routingEvent{kind: "git", host: g.host, dir: call.Dir, args: slices.Clone(call.Args)})
	return out, nil
}

// worktreePath returns the directory that the git arguments args add as a worktree, which is the first absolute path
// after worktree add, and the empty string when args add none.
func worktreePath(args []string) string {
	if len(args) < 2 || args[0] != "worktree" || args[1] != "add" {
		return ""
	}
	for _, arg := range args[2:] {
		if filepath.IsAbs(arg) {
			return arg
		}
	}
	return ""
}

// relayAgentConfig is what a relayAgent runs with: its host's name, the controller's relay address, the IP its connections
// to the relay dial from (empty for the default), the fleet secret, its holders, its state directory, its roots, the
// config and Claude directories it admits, the clock its Take and Report wait on, and the environment its git runs in.
type relayAgentConfig struct {
	name      string
	relay     string
	bind      string
	secret    string
	holders   holderhost.Host
	stateDir  string
	roots     []string
	configDir string
	claudeDir string
	clock     holder.Clock
	environ   []string
}

// relayAgent is an agent of a test's hosts file: a node.Agent that carries out the host-work Works its host is queued,
// with fleetagent's Take and Report running through the controller's relay. It holds no listener, so the controller reaches
// its host only through the relay, as a host's agent does in production.
type relayAgent struct {
	cfg     relayAgentConfig
	routing *routingTransport // only startRoutingAgent has a stable relay for the life of the agent
	cancel  context.CancelFunc
	done    chan struct{}
	errs    chan error
}

// start runs the agent's Take and Report until stop. It fails the test when the agent cannot be made.
func (a *relayAgent) start(t *testing.T) {
	t.Helper()
	agent, err := node.NewAgent(node.AgentConfig{
		Holders: a.cfg.holders, StateDir: a.cfg.stateDir,
		Roots: a.cfg.roots, ConfigDir: a.cfg.configDir, ClaudeDir: a.cfg.claudeDir,
		Local: &hostexec.Local{Environ: a.cfg.environ},
	})
	if err != nil {
		t.Fatalf("new agent %s: %v", a.cfg.name, err)
	}
	roots := a.cfg.roots
	cfg := fleetagent.Config{
		Host:     a.cfg.name,
		Fleet:    a.fleetClient(),
		Panes:    idlePanes{},
		Folders:  func() ([]string, []string) { return node.FoldersUnder(roots), roots },
		StateDir: a.cfg.stateDir,
		Clock:    a.cfg.clock,
		Logger:   slog.New(slog.DiscardHandler),
		HostWork: agent,
	}
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs <- fleetagent.Take(ctx, cfg)
	}()
	go func() {
		defer wg.Done()
		errs <- fleetagent.Report(ctx, cfg)
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	a.cancel, a.done, a.errs = cancel, done, errs
}

// running reports whether the agent's Take and Report run.
func (a *relayAgent) running() bool {
	return a.cancel != nil
}

// stop ends the agent's Take and Report, and fails the test with each error they returned. It does nothing when the agent
// does not run.
func (a *relayAgent) stop(t *testing.T) {
	t.Helper()
	if !a.running() {
		return
	}
	a.cancel()
	<-a.done
	if a.routing != nil {
		a.routing.CloseIdleConnections()
	}
	for range 2 {
		if err := <-a.errs; err != nil {
			t.Errorf("agent %s: %v", a.cfg.name, err)
		}
	}
	a.cancel, a.done, a.errs = nil, nil, nil
}

func (a *relayAgent) fleetClient() fleetv1connect.FleetClient {
	if a.routing != nil {
		return relayClientWithTransport(a.cfg.relay, a.cfg.secret, a.routing)
	}
	return relayFleetClient(a.cfg.relay, a.cfg.secret, a.cfg.bind)
}

// routingTransport pools connections for one agent. Count requests separately from connection acquisitions:
// Take and Report run concurrently, and a request can already be in flight when the epic ends.
type routingTransport struct {
	*http.Transport
	mu                         sync.Mutex
	requests, newConns, reused int
}

func (rt *routingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.requests++
	rt.mu.Unlock()
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		if info.Reused {
			rt.reused++
		} else {
			rt.newConns++
		}
	}}
	return rt.Transport.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
}

func (rt *routingTransport) checkReuse(t *testing.T) {
	t.Helper()
	rt.mu.Lock()
	requests, newConns, reused := rt.requests, rt.newConns, rt.reused
	rt.mu.Unlock()
	t.Logf("host b through release: requests=%d new connections=%d reused=%d", requests, newConns, reused)
	if newConns == 0 || requests <= newConns || reused == 0 {
		t.Error("want host b to open connections and reuse them across relay requests")
	}
}

// relayFleetClient returns the client of the controller's Fleet service that an agent makes its calls through. Each call
// goes to the relay at addr with the fleet secret in protocol.HeaderSecret, over a connection that dials from bind when bind
// is set, so the relay admits the call as the host bind is listed as. Each call uses a connection of its own, so a relay
// that restarts is dialed afresh.
func relayFleetClient(addr, secret, bind string) fleetv1connect.FleetClient {
	transport := &http.Transport{DialContext: relayDialer(bind).DialContext, DisableKeepAlives: true}
	return relayClientWithTransport(addr, secret, transport)
}

func relayClientWithTransport(addr, secret string, transport http.RoundTripper) fleetv1connect.FleetClient {
	return fleetv1connect.NewFleetClient(
		&http.Client{Transport: secretTransport{base: transport, secret: secret}}, "http://"+addr,
	)
}

// relayDialer returns the dialer of an agent's connections to the relay, which dial from bind when bind is set.
func relayDialer(bind string) *net.Dialer {
	dialer := &net.Dialer{}
	if bind != "" {
		dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(bind)}
	}
	return dialer
}

// secretTransport is the RoundTripper of an agent's calls to the relay. It sends each request with the fleet secret in
// protocol.HeaderSecret, as a host's forwarder does.
type secretTransport struct {
	base   http.RoundTripper
	secret string
}

// RoundTrip sends a copy of req with the fleet secret set.
func (t secretTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(protocol.HeaderSecret, t.secret)
	return t.base.RoundTrip(clone)
}

// idlePanes is the panes of an agent in these tests: a host with no tmux pane. Its listing is empty, its watch reports
// nothing until its context ends, and it has no load to report.
type idlePanes struct{}

// Handler serves the Panes service with an empty listing.
func (idlePanes) Handler() http.Handler {
	mux := http.NewServeMux()
	path, handler := orreryv1connect.NewPanesHandler(idlePanesService{})
	mux.Handle(path, handler)
	return mux
}

// Watch reports no pane, and returns once ctx ends.
func (idlePanes) Watch(ctx context.Context, _ func(node.PaneEvent) error) error {
	<-ctx.Done()
	return ctx.Err()
}

// DeclinePane declines nothing, since the host has no pane that asks a question.
func (idlePanes) DeclinePane(context.Context, string, string) error {
	return node.ErrQuestionNotOpen
}

// idlePanesService answers the Panes listing of idlePanes with no pane.
type idlePanesService struct {
	orreryv1connect.UnimplementedPanesHandler
}

// List returns no pane.
func (idlePanesService) List(
	context.Context, *connect.Request[orreryv1.PanesListRequest],
) (*connect.Response[orreryv1.PanesListResponse], error) {
	return connect.NewResponse(&orreryv1.PanesListResponse{}), nil
}

// idleClock is the clock of an agent in these tests whose timers never fire, so the agent sends no heartbeat of its own and
// makes no reconnect. A test that needs a heartbeat reports it itself.
type idleClock struct{}

// After returns a channel that never receives.
func (idleClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// newTestKeeper returns the controller's Keeper of the remote hosts names, over st, that a test's controller serves its Fleet
// service and its remote hosts through. It is the fleetctl Keeper that attachHostKeeper makes, with its clock and timers
// given, and it discards what it logs.
func newTestKeeper(
	st *store.Store, names []string, now func() time.Time, after func(time.Duration) <-chan time.Time,
) *fleetctl.Keeper {
	return fleetctl.New(fleetctl.Config{
		Store: st, Hosts: names, Now: now, After: after, Logger: slog.New(slog.DiscardHandler),
	})
}

// reportHeartbeat stores an empty heartbeat from host through keeper, so the controller hears host at the keeper's time. The
// heartbeat speaks the controller's protocol, so host is not behind.
func reportHeartbeat(t *testing.T, keeper *fleetctl.Keeper, host string) {
	t.Helper()
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Heartbeat{
		Heartbeat: &fleetv1.Heartbeat{Protocol: fleetctl.ProtocolVersion},
	}}
	if _, err := keeper.Report(t.Context(), host, req); err != nil {
		t.Fatalf("report the heartbeat of %s: %v", host, err)
	}
}

// awaitTakeOpen waits until the open Take of host takes the keeper's calls: until a probe call to host is answered. A call to a
// host with no open Take waits in the host's inbox until a Take sends it, so the probe runs on its own goroutine, and the wait
// selects on its answer. The agent's Take opens on its own goroutine. When the caller has a fake clock, fire fires the waits the
// agent armed meanwhile, such as the reconnect after a relay restart: once on entry, for a wait whose signal an earlier wait
// already took, and again each time armed, the clock's armed-wait signal, arrives, since a fire can arm the next wait. A caller
// with no clock passes nil for both. The probe is answered once it is sent, so it leaves no item behind. The wait fails with
// host named once waittest.Guard fires.
func awaitTakeOpen(t *testing.T, keeper *fleetctl.Keeper, host string, armed <-chan struct{}, fire func()) {
	t.Helper()
	probe := &fleetv1.Work{Kind: &fleetv1.Work_HolderAlive{HolderAlive: &fleetv1.HolderAlive{}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	answered := make(chan error, 1)
	go func() {
		_, err := keeper.CallHost(ctx, host, probe)
		answered <- err
	}()
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	if fire == nil {
		armed = nil // no clock to fire, so no signal to wait on
	} else {
		fire()
	}
	for {
		select {
		case err := <-answered:
			if err != nil {
				t.Fatalf("probe host %s: %v", host, err)
			}
			return
		case <-armed:
			fire()
		case <-guard:
			t.Fatalf("host %s never took the controller's calls", host)
		}
	}
}

// reserveAddr returns a loopback address that no listener holds when it is returned. A fixture's relay listens on it, so
// its address stays the same across a restart of the controller.
func reserveAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a relay address: %v", err)
	}
	addr := ln.Addr().String()
	if err = ln.Close(); err != nil {
		t.Fatalf("release the relay address %s: %v", addr, err)
	}
	return addr
}

// startRoutingAgent starts the agent named name, whose connections to the relay at relay dial from bind. The agent admits
// the controller's node, its config and claude directories, the managed agent directory, and everything under the test's
// root, where the epics' repositories and the controller's state directory are. Its launches are logged to log, and planned
// answers each planner it launches. The agent runs until its fixture stops it.
func startRoutingAgent(
	t *testing.T, env routingEnv, name, bind, relay string, log *routingLog,
	planned func(ctx context.Context) error,
) *relayAgent {
	t.Helper()
	stateDir := filepath.Join(env.root, "agent-"+name)
	if err := os.Mkdir(stateDir, 0o700); err != nil {
		t.Fatalf("make agent %s state directory: %v", name, err)
	}
	holders := holderhost.NewLocal(holderhost.LocalConfig{
		Shell: env.shell, Claude: env.claude, Environ: env.environ, StateDir: stateDir, CronHook: true,
	})
	agent := &relayAgent{cfg: relayAgentConfig{
		name: name, relay: relay, bind: bind, secret: env.secret,
		holders:   routingHolders{Local: holders, host: name, log: log, planned: planned},
		stateDir:  stateDir,
		roots:     []string{env.root},
		configDir: env.config,
		claudeDir: env.claudeDir,
		clock:     idleClock{},
		environ:   env.environ,
	}}
	agent.routing = &routingTransport{Transport: &http.Transport{DialContext: relayDialer(bind).DialContext}}
	agent.start(t)
	return agent
}

// routingFixture is the controller and its two agents, all in this process. The agents reach the controller through its
// relay, and their connections dial from their loopback addresses, so the relay admits each as its host. recorders holds
// the recorder of each host the controller reaches, by the host's name, so each host's calls are seen.
type routingFixture struct {
	env       routingEnv
	stateDir  string
	storePath string
	repo      string
	base      string
	localRepo string
	localBase string
	store     *store.Store
	host      *sessionHost
	recorders map[string]*hostexectest.Recorder
	// routed holds the host that startSessions puts in its hostexec.Map under each name, before the recorder wraps it.
	routed map[string]hostexec.Host
	log    *routingLog
	// ended closes when the store ends the epic on host b, which is when that epic is released.
	ended chan struct{}
	// cancel ends the controller's context, which serve's signal context ends before sessions.stop() runs.
	cancel context.CancelFunc
	agentB *relayAgent
}

// routingNow is the clock of the controller's Keeper in these tests. It does not move, so no host goes silent in them.
func routingNow() time.Time {
	return time.Unix(1_800_000_000, 0)
}

// routingCarriedReads returns the path of each ReadFile among calls of a file under the evidence blobs of stateDir, the
// controller's state directory: the reads that carry evidence to a judge on another host.
func routingCarriedReads(calls []hostexectest.Call, stateDir string) []string {
	blobs := filepath.Join(stateDir, "evidence", "blobs") + string(filepath.Separator)
	var paths []string
	for _, call := range calls {
		if call.Op == "ReadFile" && strings.HasPrefix(call.Path, blobs) {
			paths = append(paths, call.Path)
		}
	}
	return paths
}

// controllerWork returns the calls the controller's Local recorded, without two kinds that are the controller's own while
// work runs on another host: the reads routingCarriedReads finds, which it makes because only it keeps the evidence
// blobs, and the calls of the warden's steps, which run on the controller whatever host they judge (routingWardenCall).
func (f *routingFixture) controllerWork(t *testing.T) []hostexectest.Call {
	t.Helper()
	calls := f.recorders[routingController].Calls()
	carried := routingCarriedReads(calls, f.stateDir)
	worktrees := f.wardenWorktrees(t)
	return slices.DeleteFunc(slices.Clone(calls), func(call hostexectest.Call) bool {
		return call.Op == "ReadFile" && slices.Contains(carried, call.Path) ||
			routingWardenCall(call, f.stateDir, worktrees)
	})
}

// wardenWorktrees returns the worktrees of the warden's steps the store holds: the steps whose workspace is the warden's
// home under the controller's state directory.
func (f *routingFixture) wardenWorktrees(t *testing.T) []string {
	t.Helper()
	db, err := sql.Open("sqlite3", f.storePath)
	if err != nil {
		t.Fatalf("open store to read warden steps: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store read: %v", err)
		}
	}()
	rows, err := db.Query(`SELECT worktree FROM steps WHERE workspace = ?`, filepath.Join(f.stateDir, "warden"))
	if err != nil {
		t.Fatalf("read warden steps: %v", err)
	}
	defer rows.Close()
	var worktrees []string
	for rows.Next() {
		var worktree string
		if err := rows.Scan(&worktree); err != nil {
			t.Fatalf("scan warden step: %v", err)
		}
		worktrees = append(worktrees, worktree)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate warden steps: %v", err)
	}
	return worktrees
}

// routingWardenCall reports calls in the controller's warden home or one of its worktrees.
func routingWardenCall(call hostexectest.Call, stateDir string, worktrees []string) bool {
	under := func(dir string) bool {
		return call.Path == dir || strings.HasPrefix(call.Path, dir+string(filepath.Separator))
	}
	return under(filepath.Join(stateDir, "warden")) || slices.ContainsFunc(worktrees, under)
}

// newRoutingFixture starts the controller over a store of its own, and then agents a and b, which reach it through its relay.
// Each agent is listed in the hosts file, which names the address each agent's connections dial from, and the controller's
// Keeper holds each host's heartbeat from before it starts, so each host reads reachable. The epic on b is seeded before the
// controller starts. The epic on the controller is seeded by its own subtest, after the checks of b's work, so the
// controller's Local has no work of its own while b's runs.
func newRoutingFixture(t *testing.T, onReady func(*routingFixture, *fleetctl.Keeper, string)) *routingFixture {
	t.Helper()
	root, err := shortStateRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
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
	getenv := func(key string) string { return stateEnv[key] }

	f := &routingFixture{
		env: env, recorders: map[string]*hostexectest.Recorder{}, routed: map[string]hostexec.Host{},
		log: newRoutingLog(), ended: make(chan struct{}),
	}
	// Each host's address is the one its connections dial from: the relay admits a connection by the address its IP names.
	writeRoutingFile(t, filepath.Join(env.config, "orrery", "hosts.toml"), fmt.Sprintf(
		"name = %q\n\n[[hosts]]\nname = %q\naddress = %q\n\n[[hosts]]\nname = %q\naddress = %q\n",
		routingController,
		routingHostA, net.JoinHostPort(routingAddrA, "1"),
		routingHostB, net.JoinHostPort(routingAddrB, "1"),
	))
	writeRoutingFile(t, filepath.Join(env.config, "orrery", "role-definitions.toml"), roleDefinitionsText(
		"planner", "reviewer", "judge", "release", "warden", "evidence",
		routingReviewer, routingJudge, routingImplementer,
	)+`model = "chatgpt/astra"
effort = "medium"
writer_guide = "Write a bounded change."
`)
	secretFile := relaySecretFile(t)

	f.repo, f.base = f.routingRepo(t, filepath.Join(env.home, "repo"))
	f.localRepo, f.localBase = f.routingRepo(t, filepath.Join(env.home, "local-repo"))
	f.storePath = mustStorePath(t, getenv)
	f.store = openPaneStore(t, f.storePath)
	f.seedEpic(t, routingEpic, routingHostB, f.repo, f.base, true)
	maker := store.Maker{By: store.MakerOwner}
	if err := f.store.PauseEpic(t.Context(), routingEpic, maker, routingNow()); err != nil {
		t.Fatalf("hold epic until agents answer: %v", err)
	}
	stateDir, err := stateDirOf(getenv)
	if err != nil {
		t.Fatalf("state directory: %v", err)
	}
	f.stateDir = stateDir

	// The controller's Keeper hears each host and the controller's own name from before it starts, at a time that does not
	// move, so each host stays reachable for the whole test.
	keeper := newTestKeeper(
		f.store,
		[]string{routingHostA, routingHostB, routingController},
		routingNow,
		idleClock{}.After,
	)
	reportHeartbeat(t, keeper, routingHostA)
	reportHeartbeat(t, keeper, routingHostB)
	reportHeartbeat(t, keeper, routingController)

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	opts, err := parseFlags([]string{
		"--sessions", "--session-shell", env.shell, "--claude", env.claude,
		"--socket", filepath.Join(root, "orreryd.sock"), "--host", routingController, "--fleet-secret", secretFile,
		"--relay-listen", routingRelayListen,
	}, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	opts.orrery = routingController
	opts.environ = env.environ
	opts.relayWhoIs = routingWhoIs{}
	opts.fleetRuntime = syntheticFleetRuntime(t)
	opts.fleet = &enginehost.Fleet{Router: &recordingRouter{}, Keeper: keeper, Work: keeper}
	opts.hostWrap = func(name string, host hostexec.Host) hostexec.Host {
		f.routed[name] = host
		rec := hostexectest.NewRecorder(host)
		f.recorders[name] = rec
		return routingGit{Recorder: rec, host: name, log: f.log}
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	runNodeOn(t, keeper, routingController, opts, getenv)
	host, err := startSessions(ctx, opts, routingController, f.store, &recordingRouter{}, logger, getenv)
	if err != nil {
		cancel()
		t.Fatalf("startSessions: %v", err)
	}
	f.host = host
	// The relay bound a free port, so the agents dial the address it bound.
	relay := host.relayAddr
	if relay == "" {
		t.Fatalf("startSessions opened no relay on %s", routingRelayListen)
	}

	var agentA *relayAgent
	t.Cleanup(func() {
		f.cancel()
		f.stopHost(t, host)
		if agentA != nil {
			agentA.stop(t)
		}
		if f.agentB != nil {
			f.agentB.stop(t)
		}
		// OnEpicEnded also fires for unsuccessful endings. Verify the phase only after shutdown so the
		// stop-while-steps-end test never waits for a store read between the signal and cancellation.
		row, err := f.store.Epic(context.WithoutCancel(t.Context()), routingEpic)
		if err != nil {
			t.Fatalf("read release of %s: %v", routingEpic, err)
		}
		if row.Phase != "done" && row.Phase != "released" {
			t.Fatalf("host b epic ended in phase %q without releasing", row.Phase)
		}
		t.Logf("host b release completed (phase %s)", row.Phase)
	})
	// startSessions wraps the controller's Local and host b's remote host by name, so each one's calls are recorded.
	for _, name := range []string{routingController, routingHostB} {
		if f.recorders[name] == nil {
			t.Fatalf("startSessions reaches host %s through no recorder", name)
		}
	}
	// Install the end signal before making the epic runnable.
	var endOnce sync.Once
	f.store.OnEpicEnded(func(epic string) {
		if epic == routingEpic {
			endOnce.Do(func() { close(f.ended) })
		}
	})
	ready := func(name string) {
		t.Helper()
		awaitTakeOpen(t, keeper, name, nil, nil)
		if onReady != nil {
			onReady(f, keeper, name)
		}
	}
	agentA = startRoutingAgent(t, env, routingHostA, routingAddrA, relay, f.log, nil)
	ready(routingHostA)
	planned := func(ctx context.Context) error { return f.answerPlanner(ctx) }
	f.agentB = startRoutingAgent(t, env, routingHostB, routingAddrB, relay, f.log, planned)
	ready(routingHostB)
	if err := f.store.ResumeEpic(t.Context(), routingEpic, maker, routingNow()); err != nil {
		t.Fatalf("resume epic after agents answered: %v", err)
	}
	return f
}

// stopHost stops orreryd's sessions as a signal does, after its context has ended, and fails the test when the shutdown
// has not returned by the fixture's guard (see waittest.Guard): a phase that waits on host work the hosts can no longer
// reach holds it.
func (f *routingFixture) stopHost(t *testing.T, host *sessionHost) {
	t.Helper()
	stopped := make(chan error, 1)
	go func() { stopped <- host.stop() }()
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("stop sessions: %v", err)
			return
		}
		t.Log("orreryd shutdown completed")
	case <-guard:
		t.Errorf(
			"orreryd's shutdown had not returned with the test binary's timeout %s away: a shutdown phase waits on "+
				"host work",
			waittest.GuardReserve,
		)
	}
}

// mustStorePath returns the store's path under getenv, failing the test when it has none.
func mustStorePath(t *testing.T, getenv func(string) string) string {
	t.Helper()
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	return path
}

// writeRoutingFile writes content to path, making its directory first.
func writeRoutingFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("make directory of %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// roleDefinitionsText returns a role-definitions file that gives each of names the claude harness and nothing else: one
// table per name, in the order given.
func roleDefinitionsText(names ...string) string {
	tables := make([]string, 0, len(names))
	for _, name := range names {
		tables = append(tables, fmt.Sprintf("[%q]\nharness = \"claude\"\n", name))
	}
	return strings.Join(tables, "\n")
}

// routingRepo makes a repository at dir with one commit, and returns its path and that commit. Its project file declares
// the pool of its gate on the controller, which owns the pool: the gate's grant is the controller's, and the gate runs on
// the host that the epic names. The repository has a bare origin, since a release reads it. The fake claude writes its
// files into the worktrees, so the repository excludes them.
func (f *routingFixture) routingRepo(t *testing.T, dir string) (string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make repository: %v", err)
	}
	fixtureGit(t, f.env.environ, dir, "init", "-q", "-b", "main")
	fixtureGit(t, f.env.environ, dir, "config", "user.name", "Test")
	fixtureGit(t, f.env.environ, dir, "config", "user.email", "test@example.invalid")
	fixtureGit(t, f.env.environ, dir, "config", "commit.gpgsign", "false")
	writeRoutingFile(t, filepath.Join(dir, ".git", "info", "exclude"), "fakeclaude.*\n")
	writeRoutingFile(t, filepath.Join(dir, ".orrery", "project.toml"), fmt.Sprintf(
		"[pools.%s]\nhost = %q\ncap = 1\nmembers = [\"m1\"]\n"+
			"wake = [%q, \"-c\", \"exit 0\"]\nwake_limit = 60\n"+
			"status = [%q, \"-c\", \"exit 0\"]\nstatus_limit = 60\n"+
			"admit = [%q, \"-c\", \"exit 0\"]\nadmit_limit = 60\n",
		gates.DefaultPool, routingController, f.env.shell, f.env.shell, f.env.shell,
	))
	writeRoutingFile(t, filepath.Join(dir, "README"), "base\n")
	fixtureGit(t, f.env.environ, dir, "add", "-A")
	fixtureGit(t, f.env.environ, dir, "commit", "-q", "-m", "base")
	origin := dir + ".origin.git"
	fixtureGit(t, f.env.environ, filepath.Dir(dir), "clone", "-q", "--bare", dir, origin)
	fixtureGit(t, f.env.environ, dir, "remote", "add", "origin", origin)
	return dir, fixtureGit(t, f.env.environ, dir, "rev-parse", "HEAD")
}

// routingWorkflowFile is the path the routing workflow is read from, and routingWorkflowText is its text. The workflow
// runs the epic's base checks, plans and builds and integrates its task, reviews it, concludes, and releases. It has no
// correction loop, whose round the fake claude cannot end with a plan that plans no task.
const (
	routingWorkflowName = "routing"
	routingWorkflowFile = ".orrery/workflows/" + routingWorkflowName + ".yaml"
	routingWorkflowText = "name: " + routingWorkflowName + "\nnodes:\n" +
		"  - id: red\n    kind: evidence\n    at: base\n" +
		"  - id: cost\n    kind: cost\n    at: base\n" +
		"  - id: plan\n    kind: plan\n    body:\n      - id: build\n        kind: build\n" +
		"      - id: integrate\n        kind: integrate\n" +
		"  - id: review\n    kind: review\n" +
		"  - id: conclude\n    kind: conclude\n" +
		"  - id: release\n    kind: release\n"
)

// routingWorkflow returns the workflow an epic pins, as an epic stores it: its canonical text, its sha256 and its nodes
// in preorder.
func routingWorkflow(t *testing.T) store.EpicWorkflow {
	t.Helper()
	pinned, err := workflow.Load(routingWorkflowName, func(path string) ([]byte, bool, error) {
		if path != routingWorkflowFile {
			return nil, false, nil
		}
		return []byte(routingWorkflowText), true, nil
	})
	if err != nil {
		t.Fatalf("load workflow %s: %v", routingWorkflowName, err)
	}
	return store.EpicWorkflow{
		Name: pinned.Name, Text: pinned.Text, SHA256: pinned.SHA256, Nodes: routingNodeRows(pinned.Workflow.Nodes, ""),
	}
}

// routingNodeRows returns the stored rows of nodes under parent, each followed by its body, as an epic stores them.
func routingNodeRows(nodes []workflow.Node, parent string) []store.EpicWorkflowNode {
	rows := make([]store.EpicWorkflowNode, 0, len(nodes))
	for _, node := range nodes {
		kind := node.Kind
		if node.Loop != nil {
			kind = "loop"
		}
		rows = append(rows, store.EpicWorkflowNode{ID: node.ID, Parent: parent, Kind: kind})
		rows = append(rows, routingNodeRows(node.Body, node.ID)...)
	}
	return rows
}

// seedEpic stores epic id on host, over repo at base, with one planned task at the implement stage. Its gate is a command
// gate that runs on host, and its review an agent gate, which the task and the epic each review through. The epic's
// workflow is routingWorkflow, and its plan node runs while the task's turn does, so the task's build and integrate nodes
// fan out from it. The full epic also has a requirement, whose evidence is judged, and the release step it ships with.
// The epic on the controller is seeded without them: the test answers the planners of host b only, and a requirement
// would wake a planner on the controller, which nothing answers.
func (f *routingFixture) seedEpic(t *testing.T, epic, host, repo, base string, full bool) {
	t.Helper()
	ctx := t.Context()
	created := time.Unix(plannerWiringStamp, 0)
	var requirements []store.ChangeRequirement
	var releaseSteps []store.EpicReleaseStep
	var reqIDs []string
	if full {
		requirements = []store.ChangeRequirement{{
			ID: "R1", Text: "the build runs", Evidence: "routing test", Kind: "test", Item: routingItem(),
		}}
		releaseSteps = []store.EpicReleaseStep{{Step: routingReleaseStep, Target: "main", Undo: "none"}}
		reqIDs = []string{"R1"}
	}
	if err := f.store.CreateEpic(ctx, store.ChangeRow{
		ID: epic, Repository: repo, Base: base, Host: host,
		Title: "Route the epic", Approved: "approved text", Intent: "run the build on " + host,
		Care: "severe", Approach: "one implementer", ReleaseThen: routingReleaseThen, Checks: "just check",
		Phase: "accepted", Created: created, Changed: created,
		ReviewGates:  []string{"review"},
		Workflow:     routingWorkflow(t),
		ReleaseSteps: releaseSteps,
		Gates: []store.EpicGate{
			{Name: "check", Argv: []string{f.env.shell, "-c", "exit 0", routingStepTrigger}, Limit: 60,
				Needs: []store.EpicGateNeed{{Pool: gates.DefaultPool, Count: 1}}},
			{Name: "review", Agent: routingReviewer, Limit: 60, Must: []string{routingConclusion}},
		},
		Reviewers: []reviewers.Reviewer{{
			Name: "review", Enabled: true, Stage: []string{reviewers.StageTask, reviewers.StageEpic},
			Agent: routingReviewer, Limit: 60, Must: []string{routingConclusion}, Verify: true,
		}},
		Requirements: requirements,
		Exclusions:   []string{"Do not change the store schema"},
		Decisions:    []store.EpicDecision{{Text: "Use one implementer per task"}},
	}); err != nil {
		t.Fatalf("create epic %s: %v", epic, err)
	}
	// The plan node runs while its turn does, so the turn's task fans out to the plan's build and integrate nodes. The
	// red and cost checks end passed before the plan starts, and the plan is left running once its turn completes, so
	// the flow ends it after those nodes.
	runs := []store.NodeRun{
		{Path: "red", ID: store.NodeRunID(epic, "red", 0, "start"), Node: "red", Kind: "evidence", Started: created},
		{Path: "cost", ID: store.NodeRunID(epic, "cost", 0, "start"), Node: "cost", Kind: "cost", Started: created},
		{Path: "plan", ID: store.NodeRunID(epic, "plan", 0, "start"), Node: "plan", Kind: "plan", Started: created},
	}
	if err := f.store.StartNodes(ctx, epic, runs, nil, created); err != nil {
		t.Fatalf("start the node runs of %s: %v", epic, err)
	}
	if err := f.store.EndNodes(ctx, epic, []store.NodeEnd{
		{Path: "red", Outcome: "passed"}, {Path: "cost", Outcome: "passed"},
	}, created); err != nil {
		t.Fatalf("end the red and cost node runs of %s: %v", epic, err)
	}
	if _, err := f.store.ClaimTurn(ctx, epic, created); err != nil {
		t.Fatalf("claim turn of %s: %v", epic, err)
	}
	if err := f.store.CompleteTurn(ctx, epic, 1, routingPlan(reqIDs, epic == routingLocalEpic), created); err != nil {
		t.Fatalf("complete turn of %s: %v", epic, err)
	}
	stored, err := f.store.Epic(ctx, epic)
	if err != nil {
		t.Fatalf("read epic %s: %v", epic, err)
	}
	if len(stored.Tasks) != 1 {
		t.Fatalf("epic %s has %d tasks, want 1", epic, len(stored.Tasks))
	}
	task := stored.Tasks[0]
	if err := f.store.SetTaskBuild(ctx, epic, task.Seq, task.Build, store.TaskBuild{
		Stage: build.StageImplement, Base: base, Attempt: 1,
	}); err != nil {
		t.Fatalf("set task build of %s: %v", epic, err)
	}
}

// routingItem is the evidence item of the epic's requirement and of its task. It is supplied: the README of the commit,
// which the judge checks against the conclusion, so no capture runs.
func routingItem() evidence.Item {
	return evidence.Item{
		Kind: evidence.KindSupplied, Supplied: []string{"README"}, Limit: 60,
		Conclusion: routingConclusion, Judge: routingJudge,
	}
}

// routingPlan is the planner's return for the epic's one task. Its deliverable names no keyword, since the gate carries the
// step's trigger. Its requirements are reqs, and its evidence is judged. When complete is set, the plan's outcome is
// complete, so the plan ends once its task builds, with no further planner turn.
func routingPlan(reqs []string, complete bool) store.PlannerTurnResult {
	outcome := "the build runs"
	if complete {
		outcome = "complete"
	}
	return store.PlannerTurnResult{
		Tasks: []store.EpicTaskInput{{
			Title:  "Route the build",
			Writer: routingImplementer, WriterReason: "One bounded change.",
			Deliverable:  "the build runs",
			Files:        []string{"wiring.go"},
			Requirements: reqs,
			Gate:         "check",
			Evidence:     routingItem(),
		}},
		Outline: "One task",
		Outcome: outcome,
	}
}

// answerPlanner completes the running turn of the epic on host b with a plan that plans no task, as the planner's own
// return would. The turn ends at the time it started, so the test reads no clock. A turn that ended between the read and
// the completion was answered already, so its ErrTurnNotRunning is not an error: failing the launch over it would leave
// a started session that the engine reads as never launched.
func (f *routingFixture) answerPlanner(ctx context.Context) error {
	epic, err := f.store.Epic(ctx, routingEpic)
	if err != nil {
		return err
	}
	for _, turn := range epic.Turns {
		if turn.State != "running" {
			continue
		}
		plan := store.PlannerTurnResult{Outline: "nothing more to plan", Outcome: "complete"}
		err = f.store.CompleteTurn(ctx, routingEpic, turn.Seq, plan, turn.Started)
		if errors.Is(err, store.ErrTurnNotRunning) {
			return nil
		}
		return err
	}
	return nil
}

// awaitRelease waits until the epic on host b is released. A flow loop that ends first, and a release that has not come
// by the fixture's guard (see waittest.Guard), fail the test with the epic's state, so a flow that stops names what it
// stopped on.
func (f *routingFixture) awaitRelease(t *testing.T) {
	t.Helper()
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	select {
	case <-f.ended:
		f.agentB.routing.checkReuse(t)
	case <-f.host.flowDone:
		t.Fatalf("the flow loop ended before epic %s was released\n%s", routingEpic, f.flowState(t))
	case <-guard:
		t.Fatalf(
			"epic %s was not released with the test binary's timeout %s away\n%s",
			routingEpic,
			waittest.GuardReserve,
			f.flowState(t),
		)
	}
}

// flowState returns what the flow reads of the epic on host b, one fact a line: its phase, pause, park, open questions,
// pending triggers and actions and standing wait; each turn; each node run and node check; each step a decision reads;
// each step and evidence run under way, with each step's agent, task, end and doing; and the sessions launched on b.
func (f *routingFixture) flowState(t *testing.T) string {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	flow, err := f.store.EpicFlow(ctx, routingEpic)
	if err != nil {
		return fmt.Sprintf("the flow of %s could not be read: %v", routingEpic, err)
	}
	var b strings.Builder
	epic := flow.Epic
	fmt.Fprintf(&b, "phase %s, paused %t, parked %q, open questions %d, pending triggers %d, pending actions %d, "+
		"waiting %t", epic.Phase, epic.Paused, epic.Parked, epic.OpenQuestions, flow.Pending, flow.Actions, flow.Waiting)
	for _, turn := range epic.Turns {
		fmt.Fprintf(&b, "\nturn %d: %s, step %q, outcome %q", turn.Seq, turn.State, turn.Step, turn.Outcome)
	}
	for _, run := range flow.Runs {
		fmt.Fprintf(&b, "\nnode %s (%s): %s %s", run.Path, run.Kind, run.State, run.Outcome)
	}
	for _, check := range flow.Checks {
		fmt.Fprintf(&b, "\ncheck %s of %s: %s", check.ID, check.Path, check.State)
	}
	for _, step := range flow.Steps {
		fmt.Fprintf(&b, "\nstep %s: %s", step.ID, routingStepState(step))
	}
	for _, id := range flow.Underway.Steps {
		step, stepErr := f.store.Step(ctx, id)
		if stepErr != nil {
			fmt.Fprintf(&b, "\nunder way step %s: unread: %v", id, stepErr)
			continue
		}
		fmt.Fprintf(&b, "\nunder way step %s: %s", id, routingStepState(step))
	}
	fmt.Fprintf(&b, "\nunder way evidence %v, unserved evidence %v", flow.Underway.Evidence, flow.Underway.Unserved)
	for _, e := range f.log.snapshot() {
		if e.kind == "launch" && e.host == routingHostB {
			fmt.Fprintf(&b, "\nlaunched on b: %s as %s", e.session, e.agent)
		}
	}
	return b.String()
}

// routingStepState returns a step's agent, task, end and doing.
func routingStepState(step store.StepRow) string {
	return fmt.Sprintf("agent %s, task %q, end %q, doing %q", step.Agent, step.Task, step.End, step.Doing)
}

// routingRows returns the host and kind of every session row of the store, by id, as the store holds them now.
func (f *routingFixture) routingRows(t *testing.T) map[string][2]string {
	t.Helper()
	db, err := sql.Open("sqlite3", f.storePath)
	if err != nil {
		t.Fatalf("open store to read rows: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close store read: %v", err)
		}
	}()
	rows, err := db.Query(`SELECT id, host, kind FROM sessions`)
	if err != nil {
		t.Fatalf("read session rows: %v", err)
	}
	defer rows.Close()
	out := map[string][2]string{}
	for rows.Next() {
		var id, host, kind string
		if err := rows.Scan(&id, &host, &kind); err != nil {
			t.Fatalf("scan session row: %v", err)
		}
		out[id] = [2]string{host, kind}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate session rows: %v", err)
	}
	return out
}

// routingCalls returns the calls rec recorded whose op is op, in order.
func routingCalls(calls []hostexectest.Call, op string) []hostexectest.Call {
	var out []hostexectest.Call
	for _, call := range calls {
		if call.Op == op {
			out = append(out, call)
		}
	}
	return out
}

// routingGitCall reports whether calls holds a git call in dir whose arguments begin with args.
func routingGitCall(calls []hostexectest.Call, dir string, args ...string) bool {
	return slices.ContainsFunc(calls, func(call hostexectest.Call) bool {
		return call.Op == "Git" && call.Path == dir && len(call.Args) >= len(args) &&
			slices.Equal(call.Args[:len(args)], args)
	})
}

// routingUnder reports whether path is dir or lies under it.
func routingUnder(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// routingFileCalls reports whether calls holds a call that reads a file or a directory under dir.
func routingFileCalls(calls []hostexectest.Call, dir string) bool {
	fileOps := []string{"ReadFile", "ReadRooted", "Stat", "Lstat", "ReadDir"}
	return slices.ContainsFunc(calls, func(call hostexectest.Call) bool {
		return slices.Contains(fileOps, call.Op) && routingUnder(call.Path, dir)
	})
}

// routingSite is a line of the NewLocal grep that the test allows: the file the line is in, a snippet of its text, and the
// controller-only work the line serves.
type routingSite struct {
	file, snippet, work string
}

// routingLocalSites returns the lines of the NewLocal grep that the test allows. A line is matched by its text, so an
// edit that moves it keeps its entry.
func routingLocalSites() []routingSite {
	return []routingSite{
		{
			file:    "cmd/orreryd/main.go",
			snippet: "hostexec.NewLocal(), base, stateDir,",
			work:    "the controller's probe of the Gradle environment its own children build under",
		},
		{
			file:    "internal/enginehost/contractstates.go",
			snippet: "fetchOriginHead(ctx, hostexec.NewLocal(), repository)",
			work:    "the contract stage's fetch of origin, which runs on the controller",
		},
		{
			file:    "cmd/orreryd/fleet_activation.go",
			snippet: "opts.wrapHost(controller, hostexec.NewLocal())",
			work:    "the controller's own Local, wrapped by the options, which resolves only the controller's name for administrative operations and the interpreter's pass; other names resolve through the supplied hosts",
		},
	}
}

// routingNewLocalLines returns each line of the non-test Go source under internal/enginehost, internal/build,
// internal/roles and cmd/orreryd that calls hostexec.NewLocal(), as its file, slash-separated from the repository root,
// and its text, in path order. It reads the tree itself rather than asking git, so it runs where the source has no
// repository, such as a nix build's sandbox.
func routingNewLocalLines(t *testing.T) (file []string, text []string) {
	t.Helper()
	root := filepath.Join("..", "..")
	for _, dir := range []string{"internal/enginehost", "internal/build", "internal/roles", "cmd/orreryd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(body), "\n") {
				if strings.Contains(line, "hostexec.NewLocal()") {
					file = append(file, filepath.ToSlash(rel))
					text = append(text, line)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s for NewLocal: %v", dir, err)
		}
	}
	return file, text
}

// TestRemoteRouting runs the controller and agents a and b in this process, and checks that work whose host is a
// hosts.toml host runs on that host's agent, and that work on the controller runs on its own Local. The epic stored on b
// runs its git, file, worktree, gate and evidence work, and its implementer, reviewer, judge and release sessions, through
// b. A no-epic step that arrives as host b runs on b. The epic stored on the controller runs its work on the controller's
// Local. Each NewLocal call the routed packages make is one the test names.
func TestRemoteRouting(t *testing.T) {
	f := newRoutingFixture(t, nil)
	t.Run("epic on b runs its work through b", func(t *testing.T) {
		f.awaitRelease(t)
		// The work of the epic reaches b through the host that startSessions maps b's name to, which is b's remote host.
		if _, ok := f.routed[routingHostB].(*fleethost.Exec); !ok {
			t.Errorf("startSessions maps host b to %T, want its remote host's *fleethost.Exec", f.routed[routingHostB])
		}
		bCalls := f.recorders[routingHostB].Calls()
		if !routingGitCall(bCalls, f.repo, "rev-parse") {
			t.Errorf("host b recorded no git call in %s", f.repo)
		}
		if !routingGitCall(bCalls, f.repo, "worktree", "add") {
			t.Errorf("host b recorded no worktree add in %s", f.repo)
		}
		// The epic's worktrees are made under the state directory, where b reads its files for the steps and gates.
		if !routingFileCalls(bCalls, f.stateDir) {
			t.Errorf("host b recorded no file access under the epic's worktrees in %s", f.stateDir)
		}
		if len(routingCalls(bCalls, "Launch")) == 0 {
			t.Errorf("host b recorded no gate launch")
		}
		agents := f.log.launchedAgents(routingHostB)
		for _, want := range []string{routingImplementer, routingReviewer, routingJudge, routingReleaseRole} {
			if !slices.Contains(agents, want) {
				t.Errorf("host b launched no %s session: launched %v", want, agents)
			}
		}
		// Each session that b launched for the epic stores b as its host, and the four roles run as steps.
		rows := f.routingRows(t)
		steps := map[string]bool{}
		for _, e := range f.log.snapshot() {
			if e.kind != "launch" || e.host != routingHostB {
				continue
			}
			if e.agent == routingImplementer &&
				(e.effort != "medium" || !strings.Contains(e.agents, `"model":"chatgpt/astra"`) || !strings.Contains(e.agents, `"effort":"medium"`)) {
				t.Errorf(
					"host b launched %s with effort %q and agents %s, want chatgpt/astra at medium effort",
					e.session,
					e.effort,
					e.agents,
				)
			}
			row, ok := rows[e.session]
			if !ok {
				continue
			}
			if row[0] != routingHostB {
				t.Errorf("session %s launched on b stores host %q, want %q", e.session, row[0], routingHostB)
			}
			if row[1] == "step" {
				steps[e.agent] = true
			}
		}
		for _, want := range []string{routingImplementer, routingReviewer, routingJudge, routingReleaseRole} {
			if !steps[want] {
				t.Errorf("no step row of the %s session stores host b", want)
			}
		}
		// The evidence runs of the epic passed under judges that b launched, so its evidence work ran through b.
		runs, err := f.store.EvidenceRuns(t.Context(), routingEpic)
		if err != nil {
			t.Fatalf("read the evidence runs of %s: %v", routingEpic, err)
		}
		passed := 0
		for _, run := range runs {
			if !run.Passed {
				continue
			}
			if !slices.ContainsFunc(f.log.snapshot(), func(e routingEvent) bool {
				return e.kind == "launch" && e.host == routingHostB && e.session == run.JudgeStep
			}) {
				t.Errorf("evidence run %s passed under judge %s, which b did not launch", run.ID, run.JudgeStep)
				continue
			}
			passed++
		}
		if passed == 0 {
			t.Errorf("no evidence run of the epic passed under a judge that b launched: %d runs", len(runs))
		}
		// The epic on the controller is not seeded until its own subtest, so the controller's Local has no work of its own
		// here but the warden's steps, which run on the controller whatever host they judge: any other call it recorded is
		// work of the epic on b. The judges on b carry the evidence blobs their prompts name, which only the controller
		// keeps, so the controller reads each and b is written each.
		carried := routingCarriedReads(f.recorders[routingController].Calls(), f.stateDir)
		if len(carried) == 0 {
			t.Errorf("the controller read no evidence blob for the judges on b")
		}
		for _, blob := range carried {
			if !slices.ContainsFunc(f.recorders[routingHostB].Calls(), func(call hostexectest.Call) bool {
				return call.Op == "WriteFile" && call.Path == blob
			}) {
				t.Errorf("the judges on b were not carried the evidence blob %s", blob)
			}
		}
		if calls := f.controllerWork(t); len(calls) != 0 {
			t.Errorf("the controller's Local recorded %d calls for the epic on b: %v", len(calls), calls)
		}
	})
	t.Run("no-epic step from b runs on b", func(t *testing.T) {
		ctx := t.Context()
		beforeB := len(f.recorders[routingHostB].Calls())
		id, err := f.host.steps.Start(ctx, enginehost.StepStart{
			ID: routingStepID, Agent: routingImplementer, Prompt: "READDONE the step with no epic",
			Workspace: f.repo, Revision: f.base, ReadOnly: true, Host: routingHostB,
			Schema: routingStatusSchema,
		})
		if err != nil {
			t.Fatalf("start the no-epic step on b: %v", err)
		}
		bCalls := f.recorders[routingHostB].Calls()[beforeB:]
		if !routingGitCall(bCalls, f.repo, "rev-parse") {
			t.Errorf("the no-epic step resolved no revision on b: %v", bCalls)
		}
		launched := f.log.await(ctx, func(events []routingEvent) bool {
			return slices.ContainsFunc(events, func(e routingEvent) bool {
				return e.kind == "launch" && e.host == routingHostB && e.session == id
			})
		})
		if !launched {
			t.Errorf("the no-epic step %s was not launched on b", id)
		}
		// Stop ends the step and returns once its loop has, so the step's calls, its worktree's removal included, are all
		// recorded when it returns.
		if err = f.host.steps.Stop(ctx, id); err != nil {
			t.Fatalf("stop the no-epic step %s: %v", id, err)
		}
		if calls := f.controllerWork(t); len(calls) != 0 {
			t.Errorf("the controller's Local recorded %d calls for the no-epic step on b: %v", len(calls), calls)
		}
		if got := f.routingRows(t)[id]; got[0] != routingHostB {
			t.Errorf("the no-epic step row %s stores host %q, want %q", id, got[0], routingHostB)
		}
	})
	t.Run("epic on the controller runs its work on the controller's Local", func(t *testing.T) {
		ctx := t.Context()
		f.seedEpic(t, routingLocalEpic, routingController, f.localRepo, f.localBase, false)
		added := f.log.await(ctx, func(events []routingEvent) bool {
			return slices.ContainsFunc(events, func(e routingEvent) bool {
				return e.kind == "git" && e.host == routingController && e.dir == f.localRepo &&
					slices.Contains(e.args, "add")
			})
		})
		if !added {
			t.Fatalf("the epic on the controller added no worktree in %s", f.localRepo)
		}
		if !routingGitCall(f.recorders[routingController].Calls(), f.localRepo, "worktree", "add") {
			t.Errorf("the controller's Local recorded no worktree add in %s", f.localRepo)
		}
		if calls := f.recorders[routingHostB].Calls(); routingTouches(calls, f.localRepo) {
			t.Errorf("host b recorded calls for the epic on the controller: %v", calls)
		}
		row, err := f.store.Epic(ctx, routingLocalEpic)
		if err != nil {
			t.Fatalf("read epic %s: %v", routingLocalEpic, err)
		}
		if row.Host != routingController {
			t.Errorf("epic %s stores host %q, want %q", routingLocalEpic, row.Host, routingController)
		}
	})
}

// TestRoutingLocalSites checks that the NewLocal grep prints only the lines routingLocalSites names. It reads only the
// source tree and starts no fixture, so it runs on its own.
func TestRoutingLocalSites(t *testing.T) {
	files, texts := routingNewLocalLines(t)
	sites := routingLocalSites()
	printed := make([]bool, len(sites))
	for i, file := range files {
		matched := false
		for j, site := range sites {
			if file == site.file && strings.Contains(texts[i], site.snippet) {
				matched, printed[j] = true, true
			}
		}
		if !matched {
			t.Errorf("the NewLocal grep prints %s: %s, which the test does not name",
				file, strings.TrimSpace(texts[i]))
		}
	}
	for j, site := range sites {
		if !printed[j] {
			t.Errorf("the test names %s: %s (%s), which the grep no longer prints",
				site.file, site.snippet, site.work)
		}
	}
}

// routingTouches reports whether any call in calls has a path under dir.
func routingTouches(calls []hostexectest.Call, dir string) bool {
	return slices.ContainsFunc(calls, func(call hostexectest.Call) bool { return routingUnder(call.Path, dir) })
}

// TestRemoteRoutingStopsWhileStepsEnd checks that orreryd's shutdown returns when it comes as the epic on b is released,
// while the steps that b ran are still ending. A step's end removes its worktree on b, and b reaches orreryd only through
// the relay, so the relay must still serve b's Take until the steps are done. The fixture's cleanup stops orreryd under
// the fixture's guard.
func TestRemoteRoutingStopsWhileStepsEnd(t *testing.T) {
	f := newRoutingFixture(t, nil)
	f.awaitRelease(t)
}

// TestRemoteRoutingFixtureIsolation holds b back through a's round trip. A seeded heartbeat
// makes b look reachable even without a Take. Starting the flow then can leave host work
// waiting in the inbox until the release guard, which shares the package deadline with
// shutdown. Run these full controllers sequentially through cleanup so their agents and
// Git and holder processes don't compete with each other or the package's parallel tests.
func TestRemoteRoutingFixtureIsolation(t *testing.T) {
	var answered []string
	f := newRoutingFixture(t, func(f *routingFixture, keeper *fleetctl.Keeper, name string) {
		row, err := f.store.Epic(t.Context(), routingEpic)
		if err != nil {
			t.Fatal(err)
		}
		if !row.Paused {
			t.Fatalf("epic runnable before %s readiness checked", name)
		}
		if ready, _ := keeper.Ready(routingHostB); ready != (name == routingHostB) {
			t.Fatalf("b ready=%t after %s probe", ready, name)
		}
		items, err := f.store.InboxItemsOfKind(t.Context(), name, fleetv1.WorkKind_WORK_KIND_HOLDER_ALIVE)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 || items[0].Taken.IsZero() || items[0].Settled.IsZero() {
			t.Fatalf("host %s did not take and settle its readiness probe", name)
		}
		answered = append(answered, name)
		t.Logf("host %s readiness probe taken and settled while epic paused", name)
	})
	if !slices.Equal(answered, []string{routingHostA, routingHostB}) {
		t.Fatalf("readiness order %v, want a then b", answered)
	}
	f.awaitRelease(t)
}
