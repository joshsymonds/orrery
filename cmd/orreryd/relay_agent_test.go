package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Synthetic names and addresses only. routingController is the controller's own host name, which --host names, and
// routingNode is the controller's node on the tailnet, which each agent admits. Agent b holds no listener: it
// dials the relay from its own loopback address, so the fake WhoIs names it by its address.
const (
	routingController   = "synthetic-controller-host"
	routingNode         = "synthetic-controller"
	routingHostB        = "b"
	routingAddrB        = "127.0.0.3"
	routingControllerIP = "127.0.0.1"
)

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
	peer := &tailcfg.Node{Addresses: []netip.Prefix{netip.PrefixFrom(ip, ip.BitLen())}}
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
// result to each process it runs, so the fixture's state directories and config are read from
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

// fakeClaudeRelease is the file the fake claude waits for in its directory before it answers the turn that waits.
const fakeClaudeRelease = "fakeclaude.release"

// relayAgentConfig is what a relayAgent runs with: its host's name, the controller's relay address, the IP its connections
// to the relay dial from (empty for the default), the fleet secret, its holders, its state directory, its roots, the
// config and Claude directories it admits, the clock its Take and Report wait on, and the environment its host calls run in.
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
	cfg    relayAgentConfig
	cancel context.CancelFunc
	done   chan struct{}
	errs   chan error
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
		Fleet:    relayFleetClient(a.cfg.relay, a.cfg.secret, a.cfg.bind),
		Panes:    idlePanes{},
		Roots:    roots,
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
	for range 2 {
		if err := <-a.errs; err != nil {
			t.Errorf("agent %s: %v", a.cfg.name, err)
		}
	}
	a.cancel, a.done, a.errs = nil, nil, nil
}

// relayFleetClient returns the client of the controller's Fleet service that an agent makes its calls through. Each call
// goes to the relay at addr with the fleet secret in protocol.HeaderSecret, over a connection that dials from bind when bind
// is set, so the relay admits the call as the host bind is listed as. Each call uses a connection of its own, so a relay
// that restarts is dialed afresh.
func relayFleetClient(addr, secret, bind string) fleetv1connect.FleetClient {
	transport := &http.Transport{DialContext: relayDialer(bind).DialContext, DisableKeepAlives: true}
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

// routingNow is the clock of the controller's Keeper in these tests. It does not move, so no host goes silent in them.
func routingNow() time.Time {
	return time.Unix(1_800_000_000, 0)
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
