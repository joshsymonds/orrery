package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tmuxtest"
)

// TestMain puts a built orrery first on PATH when a run selects a test that needs it: TestNodeAgentServe and the node
// restart tests, since each session the agent launches runs under orrery holder, and TestNodeLocalVerbsDesk, since the
// desk runs orrery as a process. TestVersionCLI links that same binary into a temporary install (see holdertest.Main).
func TestMain(m *testing.M) {
	os.Exit(
		holdertest.Main(
			m,
			"TestNodeAgentServe",
			"TestNodeAgentServeCodexSocket",
			"TestNodeRestart",
			"TestNodeLocalVerbsDesk",
			"TestVersionCLI",
		),
	)
}

const (
	// nodeAgentSecret is the fleet secret that the secret file of each agent holds, and that its relay admits.
	nodeAgentSecret = "fleet-secret-for-node-agent-tests"
	// nodeAgentController is the controller's node name, which the agent's --controller names.
	nodeAgentController = "controller-node"
	// nodeAgentHost is the name of the agent's host in hosts.toml, which the controller's relay admits as its peer.
	nodeAgentHost = "b"
	// nodeAgentBuild is the build that each agent runs.
	nodeAgentBuild = "3333333333333333333333333333333333333333"
	// nodeAgentRelay is the --relay value of the flag tests, which dial nothing.
	nodeAgentRelay = "127.0.0.1:7777"
	// nodeAgentSession is the session that the tests launch.
	nodeAgentSession = "agent-launch"
)

// nodeAgentFakeClaude stands in for claude. It writes two stdout lines, and then reads its stdin until the stdin ends.
const nodeAgentFakeClaude = `#!/bin/sh
printf '%s\n' '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"fake","n":2}'
while IFS= read -r _; do :; done
`

// nodeAgentNeverClock is the clock of the controller's host. Its timers never fire, so no holder op ends on a bound: each op
// ends with the agent's answer, which the test waits on.
type nodeAgentNeverClock struct{}

// After returns a timer that never fires.
func (nodeAgentNeverClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// nodeAgentKeeper is the controller's keeper of the agent tests: the real fleetctl Keeper, whose Report hands each report
// to reports once the Keeper has stored it. Its embedded Keeper also serves the links that the host dials for its attaches.
// takes, when set, serves each Take of the host, so that a test can end the open Take from the controller's side.
type nodeAgentKeeper struct {
	*fleetctl.Keeper
	reports chan *fleetv1.ReportRequest
	takes   *takeTracker
}

// Report stores the report of host with the Keeper, and then hands the report to reports.
func (k *nodeAgentKeeper) Report(
	ctx context.Context, host string, req *fleetv1.ReportRequest,
) (*fleetv1.ReportResponse, error) {
	resp, err := k.Keeper.Report(ctx, host, req)
	if err != nil {
		return nil, fmt.Errorf("agent test: report from %s: %w", host, err)
	}
	k.reports <- req
	return resp, nil
}

// Take holds the Take stream of host open on the Keeper. When takes is set, it serves the stream through takes.
func (k *nodeAgentKeeper) Take(ctx context.Context, host string, send func(*fleetv1.TakeResponse) error) error {
	if k.takes == nil {
		return k.Keeper.Take(ctx, host, send)
	}
	return k.takes.take(ctx, host, send, k.Keeper.Take)
}

// nodeAgentFleet is the controller of the agent tests: a fleetctl Keeper behind a relay that admits agent b, so the
// host's calls and reports reach the Keeper through the relay, as they do in production. relayAddr is the relay's
// address, which the agent's --relay names.
type nodeAgentFleet struct {
	keeper    *nodeAgentKeeper
	relayAddr string
}

// nodeAgentLog is the log of an agent test: an io.Writer that writes each line it is given to the test's log, so the
// lines of a node or of the controller show under the test. Its cleanup closes it, and a write after that is dropped,
// so no line reaches t.Log once the test has completed.
type nodeAgentLog struct {
	t      *testing.T
	mu     sync.Mutex
	closed bool
}

// newNodeAgentLog returns a nodeAgentLog over t. Its cleanup runs after the cleanups that t registers later, since
// cleanups run last-registered first, so a node or relay that logs until its own cleanup logs to the test's log.
func newNodeAgentLog(t *testing.T) *nodeAgentLog {
	t.Helper()
	l := &nodeAgentLog{t: t}
	t.Cleanup(l.close)
	return l
}

// Write logs p, without its final newline, to the test's log. Once the log is closed, Write drops p and still reports
// success.
func (l *nodeAgentLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		l.t.Log(strings.TrimSuffix(string(p), "\n"))
	}
	return len(p), nil
}

// close drops every write after it.
func (l *nodeAgentLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
}

// logger returns an slog logger over the log, in the form that serveNode builds for its own lines.
func (l *nodeAgentLog) logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(l, nil))
}

// startNodeAgentController starts the controller of the agent tests: a store, a Keeper over it, and a relay that admits
// agent b and serves the Keeper's Fleet service. The Keeper and the relay log to the test. The relay runs until the test
// ends.
func startNodeAgentController(t *testing.T) *nodeAgentFleet {
	t.Helper()
	// The log's cleanup is registered first, so it runs after the store's and the relay's.
	logger := newNodeAgentLog(t).logger()
	path := filepath.Join(t.TempDir(), "orrery.db")
	storetest.Seed(t, path)
	st, err := store.Open(t.Context(), path, storetest.NoSync())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	keeper := &nodeAgentKeeper{
		Keeper: fleetctl.New(fleetctl.Config{
			Store:  st,
			Now:    func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
			Logger: logger,
			// The Keeper's timers never fire, so no call ends on a bound: each call ends with the host's answer.
			After: func(time.Duration) <-chan time.Time { return make(chan time.Time) },
		}),
		reports: make(chan *fleetv1.ReportRequest, 64),
	}
	whois := &relayWhoIs{
		relay: nodeAnswer(&tailcfg.Node{ComputedName: "orreryd-box"}),
		peer:  nodeAnswer(&tailcfg.Node{Name: "b.tail1234.ts.net.", ComputedName: "b"}),
	}
	handler := enginehost.NewHandler(enginehost.ServeConfig{Fleet: &enginehost.Fleet{Keeper: keeper}})
	// The relay outlives t.Context, which is cancelled before the cleanups run, so that a cleanup can still call the host
	// through it. The cleanup below ends it.
	relayCtx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	relay, err := hostrelay.Listen(relayCtx, hostrelay.Config{
		Address: "127.0.0.1:0",
		Hosts:   []hosts.Host{{Name: nodeAgentHost, Address: "b.tail1234.ts.net:7443"}},
		WhoIs:   whois,
		Handler: handler,
		Secret:  nodeAgentSecret,
		Logger:  logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	relayAddr := relay.Addr().String()
	served := make(chan error, 1)
	go func() { served <- relay.Serve(relayCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return &nodeAgentFleet{keeper: keeper, relayAddr: relayAddr}
}

// awaitTake returns once the agent has answered a call, which shows that its Take is open and the controller can call the host
// through it. The call checks a folder, which the agent answers at once, and awaitTake reads the reports up to its Result. It
// fails the test when served closes first, which is when the agent has returned.
func (c *nodeAgentFleet) awaitTake(t *testing.T, served <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-served:
			cancel()
		case <-ctx.Done():
		}
	}()
	result, err := c.keeper.Call(ctx, nodeAgentHost, &fleetv1.Work{Kind: &fleetv1.Work_CheckFolder{
		CheckFolder: &fleetv1.CheckFolder{Dir: "/"},
	}})
	if err != nil {
		t.Fatalf("call the agent: %v", err)
	}
	c.awaitReport(t, served, func(req *fleetv1.ReportRequest) bool { return req.GetResult().GetId() == result.GetId() })
}

// awaitReport returns the first report that the keeper stores and that match accepts, and skips the others. It fails the
// test when served closes first, which is when the agent has returned.
func (c *nodeAgentFleet) awaitReport(
	t *testing.T, served <-chan struct{}, match func(*fleetv1.ReportRequest) bool,
) *fleetv1.ReportRequest {
	t.Helper()
	for {
		select {
		case req := <-c.keeper.reports:
			if match(req) {
				return req
			}
		case <-served:
			t.Fatal("orrery node returned while the test waited for its report")
		}
	}
}

// nodeAgentRun is an orrery node that a test started as agent b of ctl. host is the controller's view of the node, clock
// times its reports, and served closes once orrery node has returned. stop ends the node and returns the error that
// orrery node returned with, and a second stop returns nil.
type nodeAgentRun struct {
	host   *fleethost.Host
	clock  *nodeReportClock
	ctl    *nodeAgentFleet
	served <-chan struct{}
	stop   func() error
}

// fireHeartbeat fires the node's next heartbeat timer, and waits until the controller stores the heartbeat it sends. The
// heartbeat carries the host's full pane listing, its load and memory, and its folders under its roots.
func (r nodeAgentRun) fireHeartbeat(t *testing.T) {
	t.Helper()
	var next nodeTimer
	select {
	case next = <-r.clock.timers:
	case <-r.served:
		t.Fatal("orrery node returned before its first heartbeat timer")
	}
	next.fire <- time.Time{}
	r.ctl.awaitReport(t, r.served, func(req *fleetv1.ReportRequest) bool { return req.GetHeartbeat() != nil })
}

// awaitNodeHeard fires the node's next heartbeat, and waits until the controller has stored it and holds the node's Take
// open. A host call made before that finds a host the controller has never heard, and so is not answered. The Take is
// waited on through the Keeper's Ready signal, which closes at each change in whether the host is ready to take work.
func (r nodeAgentRun) awaitNodeHeard(t *testing.T) {
	t.Helper()
	r.fireHeartbeat(t)
	for {
		ready, changed := r.ctl.keeper.Ready(nodeAgentHost)
		if ready {
			return
		}
		select {
		case <-changed:
		case <-r.served:
			t.Fatal("orrery node returned before the controller held its Take open")
		}
	}
}

// startNodeAgent runs orrery node as agent b of a controller of its own, with one --root for each of roots, and returns
// once the controller can call it. Its state directory is a directory of the test's own, and its holders run the fake
// claude. The node runs until the test ends.
func startNodeAgent(t *testing.T, server tmuxctl.Server, roots ...string) nodeAgentRun {
	t.Helper()
	claude := filepath.Join(t.TempDir(), "claude")
	exectest.WriteFile(t, claude, []byte(nodeAgentFakeClaude), 0o700)
	return startNodeAgentOn(t, startNodeAgentController(t), server, t.TempDir(), claude, roots...)
}

// startNodeAgentOn runs orrery node as agent b of ctl, over stateDir, with claude as the claude its holders run, server as
// the tmux server of its panes, and one --root for each of roots. Its flags name ctl's relay and a secret file that holds
// nodeAgentSecret. It returns once the controller has the node's Take open, and the node runs until the test ends, unless
// the test stops it first.
func startNodeAgentOn(
	t *testing.T, ctl *nodeAgentFleet, server tmuxctl.Server, stateDir, claude string, roots ...string,
) nodeAgentRun {
	t.Helper()
	args := make([]string, 0, 8+2*len(roots))
	args = append(args,
		"--controller", nodeAgentController, "--relay", ctl.relayAddr,
		"--secret-file", nodeAgentSecretFile(t, nodeAgentSecret))
	for _, root := range roots {
		args = append(args, "--root", root)
	}
	cfg, err := parseNode(args)
	if err != nil {
		t.Fatalf("parseNode: %v", err)
	}
	cfg.server = server
	cfg.daemonSocket = filepath.Join(shortStateDir(t), "orreryd.sock")
	cfg.serveSessions = true
	clock := &nodeReportClock{timers: make(chan nodeTimer, 4), waits: make(chan time.Duration, 8)}
	cfg.seams = nodeSeams{stateDir: stateDir, claude: claude, clock: clock, build: nodeAgentBuild}
	getenv := envFrom(map[string]string{"HOME": t.TempDir(), "SHELL": nodeAgentLookPath(t, "sh")})
	// The node's log is registered before the node's cleanup, so it runs after the node has stopped.
	logs := newNodeAgentLog(t)
	// The node outlives t.Context, which is cancelled before the cleanups run, so that a cleanup can still stop it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	var serveErr error
	served := make(chan struct{})
	go func() {
		defer close(served)
		serveErr = serveNode(ctx, cfg, logs, getenv)
	}()
	stopped := false
	run := nodeAgentRun{
		host:   fleethost.New(fleethost.Config{Name: nodeAgentHost, Keeper: ctl.keeper, Clock: nodeAgentNeverClock{}}),
		clock:  clock,
		ctl:    ctl,
		served: served,
		stop: func() error {
			if stopped {
				return nil
			}
			stopped = true
			cancel()
			<-served
			return serveErr
		},
	}
	t.Cleanup(func() {
		if err := run.stop(); err != nil {
			t.Errorf("orrery node: %v", err)
		}
	})
	ctl.awaitTake(t, served)
	return run
}

// nodeAgentLookPath returns the path of the program name, which the test fails without.
func nodeAgentLookPath(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("find %s: %v", name, err)
	}
	return path
}

// nodeAgentSecretFile writes secret to a new file that only its owner can read, and returns the file's path.
func nodeAgentSecretFile(t *testing.T, secret string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fleet-secret")
	exectest.WriteFile(t, path, []byte(secret+"\n"), 0o600)
	return path
}

// nodeAgentWithout returns args with the flag name and its value taken out.
func nodeAgentWithout(args []string, name string) []string {
	i := slices.Index(args, name)
	return slices.Concat(args[:i], args[i+2:])
}

// nodeAgentWith returns args with the value of the flag name replaced by value.
func nodeAgentWith(args []string, name, value string) []string {
	out := slices.Clone(args)
	out[slices.Index(out, name)+1] = value
	return out
}

// nodeAgentTmux starts a detached session on a private tmux server, which the test stops at its end, and returns the
// server and the id of the session's one pane. tmux prints its list-panes separator only under a UTF-8 locale, so the
// test sets one, as serve's tests do.
func nodeAgentTmux(t *testing.T) (tmuxctl.Server, string) {
	t.Helper()
	t.Setenv("LC_ALL", "C.UTF-8")
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random server name: %v", err)
	}
	server := tmuxctl.Server{Name: fmt.Sprintf("orrery-node-agent-%d-%x", os.Getpid(), suffix)}
	t.Cleanup(func() {
		if err := tmuxtest.Stop(t, server); err != nil {
			t.Errorf("stop tmux: %v", err)
		}
	})
	client, err := tmuxctl.New(server)
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	if _, err = client.Run(t.Context(), "-f", "/dev/null", "new-session", "-d", "-s", "node-agent",
		"-c", t.TempDir(), "sleep 300"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	out, err := client.Run(t.Context(), "list-panes", "-t", "node-agent", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	return server, strings.TrimSpace(out)
}

// nodeTestTmux starts a tmux server of the test's own, named for the test, and returns it. The server holds no panes: it
// stays up with exit-empty off, so a node the test starts finds no pane to list and scan. A node lists its panes on the
// server it is given, so this keeps it off the machine's default server, whose live panes and transcripts it would
// otherwise scan. The test stops the server at its end, as nodeAgentTmux does.
func nodeTestTmux(t *testing.T) tmuxctl.Server {
	t.Helper()
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random server name: %v", err)
	}
	server := tmuxctl.Server{Name: fmt.Sprintf("orrery-%s-%d-%x", t.Name(), os.Getpid(), suffix)}
	t.Cleanup(func() {
		if err := tmuxtest.Stop(t, server); err != nil {
			t.Errorf("stop tmux: %v", err)
		}
	})
	client, err := tmuxctl.New(server)
	if err != nil {
		t.Fatalf("tmuxctl.New: %v", err)
	}
	if _, err = client.Run(t.Context(), "-f", "/dev/null", "start-server", ";",
		"set-option", "-s", "exit-empty", "off"); err != nil {
		t.Fatalf("start tmux: %v", err)
	}
	return server
}

// TestNodeAgentServeCodexSocket verifies that the host's --socket takes precedence over inherited ORRERY_SOCKET.
func TestNodeAgentServeCodexSocket(t *testing.T) {
	const fake = `#!/bin/sh
exec python3 -I -c '
import json, os, sys

def report(method, value):
    print(json.dumps({"method": method, "params": {"value": value}}), flush=True)

for arg in sys.argv[1:]:
    if arg.startswith("mcp_servers.orrery.args="):
        report("test/mcpArgs", arg)
        break
report("test/socket", os.environ.get("ORRERY_SOCKET"))
sys.stdin.readline()
' "$@"
`
	root := shortStateDir(t)
	bin := t.TempDir()
	exectest.WriteFile(t, filepath.Join(bin, "codex"), []byte(fake), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("SHELL", nodeAgentLookPath(t, "sh"))
	t.Setenv("ORRERY_SOCKET", "/run/stale.sock")
	cfg := nodeConfig{daemonSocket: filepath.Join(root, "node.sock")}
	agent, _, err := newNodeAgent(t.Context(), cfg, root, newNodeAgentLog(t).logger(), os.Getenv, localSockets{})
	if err != nil {
		t.Fatal(err)
	}
	work := &fleetv1.Work{Id: "app", Kind: &fleetv1.Work_Launch{Launch: &fleetv1.Launch{
		Session: nodeAgentSession,
		Native:  &fleetv1.LaunchSpec{Harness: roles.HarnessCodex, Dir: t.TempDir(), Step: true},
	}}}
	if got := agent.Answer(t.Context(), work); !got.GetOk() {
		t.Fatalf("launch failed: %v", got)
	}
	dir := filepath.Join(root, "holders", nodeAgentSession)
	t.Cleanup(func() {
		if clearErr := holder.Clear(context.Background(), dir); clearErr != nil {
			t.Error(clearErr)
		}
	})
	process, _, err := holder.Reattach(t.Context(), dir, 0, holder.WireVersion)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Detach()
	// Let the fake exit after reattach so a missing notification yields EOF.
	if _, err = process.Stdin().Write([]byte("{\"method\":\"test/done\"}\n")); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(process.Stdout())
	observed := func(method string) string {
		t.Helper()
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil {
			t.Fatalf("read %s: %v", method, readErr)
		}
		var note struct {
			Method string `json:"method"`
			Params struct {
				Value string `json:"value"`
			} `json:"params"`
		}
		if decodeErr := json.Unmarshal(line, &note); decodeErr != nil || note.Method != method {
			t.Fatalf("expected %s notification, got %q: %v", method, line, decodeErr)
		}
		return note.Params.Value
	}
	want := `mcp_servers.orrery.args=["--socket","` + cfg.daemonSocket + `","mcp","--step"]`
	if got := observed("test/mcpArgs"); got != want {
		t.Fatalf("MCP args = %q; want %q", got, want)
	}
	if got := observed("test/socket"); got != cfg.daemonSocket {
		t.Fatalf("ORRERY_SOCKET for CLI tools = %q; want %q", got, cfg.daemonSocket)
	}
}

// TestNodeAgentServeLaunchesAndAttaches has the controller launch a session on the agent, lists it among the sessions,
// and then attaches to its holder with the host's Reattach. No session is listed before the launch.
func TestNodeAgentServeLaunchesAndAttaches(t *testing.T) {
	agent := startNodeAgent(t, nodeTestTmux(t))
	before, err := agent.host.Sessions(t.Context())
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("sessions = %v, want none before a launch", before)
	}
	sess, err := agent.host.Launch(t.Context(), holderhost.Spec{Session: nodeAgentSession, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Cleanup(func() {
		if err := agent.host.Kill(context.WithoutCancel(t.Context()), nodeAgentSession); err != nil {
			t.Errorf("kill %s: %v", nodeAgentSession, err)
		}
	})
	if err = sess.Detach(); err != nil {
		t.Fatalf("detach the launched session: %v", err)
	}
	sessions, err := agent.host.Sessions(t.Context())
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if !slices.Contains(sessions, nodeAgentSession) {
		t.Fatalf("sessions = %v, want %s among them", sessions, nodeAgentSession)
	}
	process, _, err := agent.host.Reattach(t.Context(), nodeAgentSession, 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if err = process.Detach(); err != nil {
		t.Fatalf("detach the attached session: %v", err)
	}
}

// TestNodeAgentServeListsAndWatchesPanes lists the panes of the agent's tmux server through the controller. The host's
// heartbeat carries its full pane listing, which the controller stores, and that listing names the same pane.
func TestNodeAgentServeListsAndWatchesPanes(t *testing.T) {
	server, pane := nodeAgentTmux(t)
	agent := startNodeAgent(t, server)
	agent.fireHeartbeat(t)
	listed, err := agent.host.ListPanes(t.Context())
	if err != nil {
		t.Fatalf("list panes: %v", err)
	}
	if !slices.ContainsFunc(listed, func(p *orreryv1.Pane) bool { return p.GetId() == pane }) {
		t.Fatalf("listed panes %v, want pane %s among them", listed, pane)
	}
}

// TestNodeAgentServeReportsLoadAndFolders checks the load and the folders under each of two roots that the host's
// heartbeat reports, as the controller stores them.
func TestNodeAgentServeReportsLoadAndFolders(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	wantFirst := filepath.Join(first, "alpha")
	wantSecond := filepath.Join(second, "beta")
	for _, dir := range []string{wantFirst, wantSecond} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("make folder: %v", err)
		}
	}
	agent := startNodeAgent(t, nodeTestTmux(t), first, second)
	agent.fireHeartbeat(t)
	// The load comes from the host's newest health, which the same tick sends after its heartbeat.
	agent.ctl.awaitReport(t, agent.served, func(req *fleetv1.ReportRequest) bool { return req.GetHealth() != nil })
	load, err := agent.host.Load(t.Context())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if load.MemoryPercent <= 0 || load.MemoryPercent > 100 {
		t.Errorf("memory percent = %v, want within (0, 100]", load.MemoryPercent)
	}
	heartbeat, _, err := agent.ctl.keeper.Heartbeat(t.Context(), nodeAgentHost)
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	for _, want := range []string{wantFirst, wantSecond} {
		if !slices.Contains(heartbeat.GetFolders(), want) {
			t.Errorf("folders = %v, want %s among them", heartbeat.GetFolders(), want)
		}
	}
}

// TestNodeAgentServeWakesAPane asks the agent to wake a pane of its tmux server through the controller. The pane runs
// sleep, not an idle claude, so the agent answers that it typed nothing, and with no failure.
func TestNodeAgentServeWakesAPane(t *testing.T) {
	server, pane := nodeAgentTmux(t)
	agent := startNodeAgent(t, server)
	agent.awaitNodeHeard(t)
	woke, err := agent.host.WakePane(t.Context(), server.Column(), pane, "wake up")
	if err != nil {
		t.Fatalf("wake pane: %v", err)
	}
	if woke {
		t.Fatalf("woke pane %s, want nothing typed into a pane that runs no idle claude", pane)
	}
}

// TestNodeAgentServeNeedsItsFlagsAndSecretFile runs orrery node through run with each start that the verb refuses. A
// missing --controller or --relay is a usage error that names the flag. A --secret-file that is unset or that
// node.ReadSecret refuses fails with an error that names the flag or the file. None of them starts an agent.
func TestNodeAgentServeNeedsItsFlagsAndSecretFile(t *testing.T) {
	secret := nodeAgentSecretFile(t, nodeAgentSecret)
	loose := filepath.Join(t.TempDir(), "loose-secret")
	exectest.WriteFile(t, loose, []byte(nodeAgentSecret+"\n"), 0o644)
	missing := filepath.Join(t.TempDir(), "absent-secret")
	full := []string{
		"--controller", nodeAgentController, "--relay", nodeAgentRelay,
		"--secret-file", secret,
	}
	cases := []struct {
		name string
		args []string
		code int
		want string
	}{
		{name: "no controller", args: nodeAgentWithout(full, "--controller"), code: exitUsage, want: "--controller"},
		{name: "no relay", args: nodeAgentWithout(full, "--relay"), code: exitUsage, want: "--relay"},
		{name: "no secret file", args: nodeAgentWithout(full, "--secret-file"), code: exitUsage, want: "--secret-file"},
		{
			name: "secret file missing",
			args: nodeAgentWith(full, "--secret-file", missing),
			code: exitFailure, want: missing,
		},
		{
			name: "secret file readable by others",
			args: nodeAgentWith(full, "--secret-file", loose),
			code: exitFailure, want: loose,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(append([]string{"node"}, tc.args...), nil, &stdout, &stderr, envFrom(nil))
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; stderr %q", code, tc.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Errorf("stderr = %q, want it to name %q", stderr.String(), tc.want)
			}
		})
	}
}

// TestNodeV2OpsHostDirs gives the agent the config directory and Claude's directory its file ops may name. The config
// directory is $XDG_CONFIG_HOME/orrery when XDG_CONFIG_HOME is set, and $HOME/.config/orrery otherwise. Claude's directory
// is $HOME/.claude, and it is empty without a HOME. With neither HOME nor XDG_CONFIG_HOME there is no config directory,
// which is an error.
func TestNodeV2OpsHostDirs(t *testing.T) {
	const home = "/home/tester"
	cases := []struct {
		name    string
		env     map[string]string
		config  string
		claude  string
		wantErr bool
	}{
		{
			name:   "xdg config home",
			env:    map[string]string{"HOME": home, "XDG_CONFIG_HOME": "/cfg"},
			config: "/cfg/orrery", claude: home + "/.claude",
		},
		{
			name:   "home only",
			env:    map[string]string{"HOME": home},
			config: home + "/.config/orrery", claude: home + "/.claude",
		},
		{
			name:   "no home",
			env:    map[string]string{"XDG_CONFIG_HOME": "/cfg"},
			config: "/cfg/orrery",
		},
		{name: "neither", env: map[string]string{}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config, claude, err := nodeHostDirs(envFrom(tc.env))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("nodeHostDirs = %q, %q, nil; want an error", config, claude)
				}
				return
			}
			if err != nil {
				t.Fatalf("nodeHostDirs: %v", err)
			}
			if config != tc.config || claude != tc.claude {
				t.Fatalf("nodeHostDirs = %q, %q; want %q, %q", config, claude, tc.config, tc.claude)
			}
		})
	}
}
