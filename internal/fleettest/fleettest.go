// Package fleettest starts a fleet of host agents, a controller and a bare origin git repository, for the tests of
// several packages that run work across machines. No agent opens a listener: each agent runs the fleetagent Take and
// Report loops and reaches the controller's Keeper through a relay that admits it as its own host. It is imported only
// by tests.
package fleettest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleetagent"
	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	// controllerName is the controller's node name, which every agent admits.
	controllerName = "controller"
	// fleetSecret is the fleet secret that every agent and relay of the fleet shares.
	fleetSecret = "fleet-secret"
	// fleetLogin is the login that every node of the fleet is signed in as.
	fleetLogin = "owner@fleet.test"
	// fleetBuild is the build that every agent runs. It is the target of the update that marks an agent ready, which an
	// agent answers without an install since the target is its own build.
	fleetBuild = "fleettest-build"
	// fleetEpochUnix is the unix second the fleet's clocks start at.
	fleetEpochUnix = 1700000000
)

// fleetEpoch is the time the fleet's clocks start at. The clocks only move when a test moves them, so no wait of a test
// runs on the wall clock.
func fleetEpoch() time.Time {
	return time.Unix(fleetEpochUnix, 0)
}

// Fleet is a controller and the agents that a test runs its work over.
type Fleet struct {
	// Controller is the controller's node name, "controller".
	Controller string
	// Hosts resolves "controller" to this machine's hostexec.Local, and each agent's name to the Exec of its fleethost
	// Host.
	Hosts hostexec.Map
	// Holders maps each agent's name to its fleethost Host, which holds the agent's roots and heartbeat.
	Holders map[string]*fleethost.Host
	// Keeper is the controller's record of its hosts, which every agent reports to and takes its work from. RestartController
	// replaces it with a Keeper over the same store.
	Keeper *fleetctl.Keeper
	// inbox is the fleethost.Keeper of each agent's Holders, which answers as Keeper does and counts each call to a host.
	inbox *inboxCounter
	// ctl is the controller the relays serve: its current Keeper, and the Take streams it serves.
	ctl *controller
	// store is the controller's store, which outlives RestartController, and names holds the agents' names, which each Keeper
	// is configured with.
	store *store.Store
	names []string
	// Roots holds the root of each agent, by the agent's name. An agent's git and file ops act under its own root.
	Roots map[string]string
	// StateDirs holds the state directory of each agent, by the agent's name. An agent's holders keep their sessions under
	// StateDir/holders, and the directory outlives the agent's stop, so a restarted agent finds them there.
	StateDirs map[string]string
	// Origin is a bare git repository whose main holds one commit at the start. PushCommit adds commits to it.
	Origin string
	// clock is the clock of the Keeper and of the fleethost Holders. Only WaitReach moves it.
	clock *fakeClock
	// handler serves the Fleet service and the link route that each relay admits calls to.
	handler http.Handler
	// acks records each heartbeat and Result that the Keeper stores, so a test can wait for one.
	acks *acks
	// agents holds each started agent, by the agent's name.
	agents map[string]*agentRig
	// refusers holds the listener that stands in for each agent's host, by the agent's name. It outlives the agent's stops.
	refusers map[string]*refuser
	// opts configures each agent.
	opts Options
}

// refuser is the listener that stands in for the host of an agent. It binds a loopback port, which is the host's advertised
// agent address, and it serves no connection: each one it accepts is counted and closed at once, without a read or a write.
// So a dial that reaches the host is counted, and nothing a dial sends is ever answered.
type refuser struct {
	ln net.Listener
	// addr is the address that ln binds, as host:port. It is the host's advertised agent address.
	addr string
	// mu guards accepted.
	mu sync.Mutex
	// accepted counts the connections that ln has accepted.
	accepted int
	// served receives the error that the accept loop ends with, once ln closes.
	served chan error
}

// agentRig is one started agent: the relay that admits it, the cancel and the end of its Take and Report loops, the
// clock of its loops, and whether it has been stopped.
type agentRig struct {
	relay       *hostrelay.Relay
	relayCancel context.CancelFunc
	relayServed chan error
	cancel      context.CancelFunc
	takeDone    chan error
	reportDone  chan error
	clock       *fakeClock
	stopped     atomic.Bool
	stop        sync.Once
	// linkMu guards dials and links.
	linkMu sync.Mutex
	// dials counts the holder links the agent has been asked to dial, and links holds those it dialed that CutLinks has
	// not cut.
	dials int
	links []net.Conn
}

// Options configure the agents of a fleet. Each agent's holders run its sessions with Shell, Claude and Environ, as
// holderhost.LocalConfig takes them, and each agent's node.Agent wakes panes with WakePane, as node.AgentConfig
// takes it. The zero Options is the fleet Start makes, whose agents run no session and wake no pane.
type Options struct {
	// Shell is the shell that each agent's sessions run their claude through, as holderhost.LocalConfig.Shell has it.
	Shell string
	// Claude is the claude binary that each agent's sessions run, as holderhost.LocalConfig.Claude has it.
	Claude string
	// Environ is the environment that each agent's sessions inherit, as holderhost.LocalConfig.Environ has it.
	Environ []string
	// WakePane types text into pane of the tmux server column server when the pane is idle, and reports whether it did.
	// Nil wakes no pane.
	WakePane func(ctx context.Context, server, pane, text string) (bool, error)
	// Panes serves each agent's Panes beyond the List that every agent answers, so a test can give a pane call its own
	// handler. Nil serves the List alone.
	Panes orreryv1connect.PanesHandler
	// AfterSettle is each agent's fleetagent.Config.AfterSettle: it is called with each host-work Work once its Result is sent and
	// its records are removed, before the Work's run ends. Nil calls nothing.
	AfterSettle func(work *fleetv1.Work)
}

// Start starts one agent per name in agents, each with its own relay on 127.0.0.1:0, and returns the Fleet of them,
// with a bare Origin that holds one commit on main. Each agent is stopped when tb ends. Start returns once each agent
// has sent its first heartbeat and its Take is open, so each agent is reachable and can take work.
func Start(tb testing.TB, agents ...string) *Fleet {
	tb.Helper()
	return StartWith(tb, Options{}, agents...)
}

// StartWith is Start with each agent configured by opts.
func StartWith(tb testing.TB, opts Options, agents ...string) *Fleet {
	tb.Helper()
	base := tb.TempDir()
	clock := newFakeClock(fleetEpoch())
	st, err := store.Open(tb.Context(), filepath.Join(base, "orrery.db"), storetest.NoSync())
	if err != nil {
		tb.Fatalf("open the controller's store: %v", err)
	}
	tb.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			tb.Errorf("close the controller's store: %v", closeErr)
		}
	})
	acks := newAcks()
	fleet := &Fleet{
		Controller: controllerName,
		Hosts:      hostexec.Map{controllerName: hostexec.NewLocal()},
		Holders:    make(map[string]*fleethost.Host, len(agents)),
		store:      st,
		names:      agents,
		Roots:      make(map[string]string, len(agents)),
		StateDirs:  make(map[string]string, len(agents)),
		Origin:     filepath.Join(base, "origin.git"),
		clock:      clock,
		acks:       acks,
		agents:     make(map[string]*agentRig, len(agents)),
		refusers:   make(map[string]*refuser, len(agents)),
		opts:       opts,
	}
	fleet.Keeper = fleet.newKeeper()
	fleet.inbox = &inboxCounter{Keeper: fleet.Keeper, calls: make(map[string]int)}
	fleet.ctl = &controller{keeper: fleet.Keeper, takes: newTakeSet()}
	fleet.handler = newHandler(fleet.ctl, acks)
	runGit(tb, base, "init", "-q", "--bare", "--initial-branch=main", "origin.git")
	fleet.PushCommit(tb, "initial commit")
	for _, name := range agents {
		fleet.startAgent(tb, name)
	}
	for _, name := range agents {
		fleet.beat(tb, name)
		fleet.markReady(tb, name)
	}
	return fleet
}

// newKeeper returns a Keeper over the fleet's store, which the fleet's agents, hosts and clock configure, as Start does.
func (f *Fleet) newKeeper() *fleetctl.Keeper {
	return fleetctl.New(fleetctl.Config{
		Store: f.store, Hosts: f.names, Now: f.clock.Now, After: f.clock.After,
		Undelivered: func(host string, work *fleetv1.Work, result *fleetv1.Result) {
			f.acks.recordUndelivery(host, work, result)
		},
	})
}

// controller is the controller the fleet's relays serve. Its keeper is the Keeper that serves each call, which RestartController
// replaces, and takes holds the Take streams it serves.
type controller struct {
	mu     sync.Mutex
	keeper *fleetctl.Keeper
	takes  *takeSet
}

// current returns the Keeper that serves each call now.
func (c *controller) current() *fleetctl.Keeper {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keeper
}

// replace makes keeper the Keeper that serves each call.
func (c *controller) replace(keeper *fleetctl.Keeper) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keeper = keeper
}

// takeSet holds the Take stream that the controller serves for each host, so a test can end the streams of a host, and hand
// a Work to the stream of a host again.
type takeSet struct {
	mu      sync.Mutex
	next    int
	streams map[int]takeStream
}

// takeStream is one Take stream the controller serves: the host it serves, the cancel that ends it, and the send that hands a
// response to it.
type takeStream struct {
	host   string
	cancel context.CancelFunc
	send   func(*fleetv1.TakeResponse) error
}

// newTakeSet returns a takeSet that holds no stream.
func newTakeSet() *takeSet {
	return &takeSet{streams: make(map[int]takeStream)}
}

// add records the stream of host that cancel ends and send hands responses to, and returns its id.
func (s *takeSet) add(host string, cancel context.CancelFunc, send func(*fleetv1.TakeResponse) error) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.streams[s.next] = takeStream{host: host, cancel: cancel, send: send}
	return s.next
}

// sendTo hands resp to the newest stream of host, and fails when host has no stream open.
func (s *takeSet) sendTo(host string, resp *fleetv1.TakeResponse) error {
	s.mu.Lock()
	newest, found := 0, takeStream{}
	for id, stream := range s.streams {
		if stream.host == host && id > newest {
			newest, found = id, stream
		}
	}
	s.mu.Unlock()
	if newest == 0 {
		return fmt.Errorf("fleettest: host %s has no Take stream open", host)
	}
	return found.send(resp)
}

// remove forgets the stream id, once it has ended.
func (s *takeSet) remove(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.streams, id)
}

// cancelHost ends each stream that serves host, or every stream when host is empty.
func (s *takeSet) cancelHost(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stream := range s.streams {
		if host == "" || stream.host == host {
			stream.cancel()
		}
	}
}

// newHandler returns the handler that each relay admits calls to: the Fleet service over ctl, and the link route of the
// controller's Keeper.
func newHandler(ctl *controller, acks *acks) http.Handler {
	mux := http.NewServeMux()
	fleetPath, fleetHandler := fleetv1connect.NewFleetHandler(&fleetService{ctl: ctl, acks: acks})
	mux.Handle(fleetPath, fleetHandler)
	mux.Handle(protocol.LinkPath, linkRoute{ctl: ctl})
	return mux
}

// linkRoute is the link route of the controller, which serves each link through the controller's current Keeper.
type linkRoute struct {
	ctl *controller
}

// ServeHTTP serves the link of the request through the current Keeper's link handler.
func (l linkRoute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.ctl.current().LinkHandler().ServeHTTP(w, r)
}

// inboxCounter is the fleethost.Keeper of the fleet's Holders. It answers each call as Keeper does, and counts the calls that
// queue work in a host's inbox. Each such call is one round trip through the host's relay, since a host takes its work over
// its relay and no controller call reaches it any other way.
type inboxCounter struct {
	fleethost.Keeper
	mu    sync.Mutex
	calls map[string]int
}

// CallHost queues work in host's inbox, and counts the round trip.
func (k *inboxCounter) CallHost(ctx context.Context, host string, work *fleetv1.Work) (*fleetv1.Result, error) {
	k.count(host)
	res, err := k.Keeper.CallHost(ctx, host, work)
	if err != nil {
		return nil, fmt.Errorf("fleettest: call host %s: %w", host, err)
	}
	return res, nil
}

// Link queues work in host's inbox for a link, and counts the round trip.
func (k *inboxCounter) Link(ctx context.Context, host string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	k.count(host)
	conn, res, err := k.Keeper.Link(ctx, host, work)
	if err != nil {
		return conn, nil, fmt.Errorf("fleettest: link to host %s: %w", host, err)
	}
	return conn, res, nil
}

// Follow queues a follow Work in host's inbox, and counts the round trip.
func (k *inboxCounter) Follow(ctx context.Context, host string, work *fleetv1.Work) (string, error) {
	k.count(host)
	id, err := k.Keeper.Follow(ctx, host, work)
	if err != nil {
		return "", fmt.Errorf("fleettest: follow on host %s: %w", host, err)
	}
	return id, nil
}

// Cursor stores a follow's cursor in host's inbox, and counts the round trip.
func (k *inboxCounter) Cursor(ctx context.Context, host, follow string, consumed, replayFrom int64) error {
	k.count(host)
	if err := k.Keeper.Cursor(ctx, host, follow, consumed, replayFrom); err != nil {
		return fmt.Errorf("fleettest: cursor on host %s: %w", host, err)
	}
	return nil
}

// StoreFollowWork stores a host-work Work of the follow named follow in host's inbox, without waiting for its Result, as
// fleethost.StoringKeeper does, and counts the round trip.
func (k *inboxCounter) StoreFollowWork(ctx context.Context, host, follow string, work *fleetv1.Work) error {
	keeper, ok := k.Keeper.(fleethost.StoringKeeper)
	if !ok {
		return fmt.Errorf("fleettest: the keeper of host %s stores no work without its Result", host)
	}
	k.count(host)
	if err := keeper.StoreFollowWork(ctx, host, follow, work); err != nil {
		return fmt.Errorf("fleettest: store work on host %s: %w", host, err)
	}
	return nil
}

// AwaitStops waits for the stops of session that host's inbox holds unsettled, as fleethost.StoringKeeper does. It counts no round
// trip, since the wait reads the controller's store and no host is called.
func (k *inboxCounter) AwaitStops(ctx context.Context, host, session string) error {
	keeper, ok := k.Keeper.(fleethost.StoringKeeper)
	if !ok {
		return fmt.Errorf("fleettest: the keeper of host %s stores no work without its Result", host)
	}
	if err := keeper.AwaitStops(ctx, host, session); err != nil {
		return fmt.Errorf("fleettest: await the stops on host %s: %w", host, err)
	}
	return nil
}

// Written returns the write ids that the controller holds as applied for the follow named follow, as fleethost.WrittenKeeper gives
// them. It counts no round trip, since no host is called.
func (k *inboxCounter) Written(ctx context.Context, host, follow string) ([]string, error) {
	keeper, ok := k.Keeper.(fleethost.WrittenKeeper)
	if !ok {
		return nil, fmt.Errorf("fleettest: the keeper of host %s keeps no written writes", host)
	}
	written, err := keeper.Written(ctx, host, follow)
	if err != nil {
		return nil, fmt.Errorf("fleettest: written writes of follow %s on host %s: %w", follow, host, err)
	}
	return written, nil
}

// swap makes keeper the Keeper that answers each call, as RestartController does.
func (k *inboxCounter) swap(keeper fleethost.Keeper) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.Keeper = keeper
}

// count adds one round trip to host's count.
func (k *inboxCounter) count(host string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.calls[host]++
}

// fleetService is the Fleet service of the test controller. Take and Report answer from the controller's current Keeper, as the
// controller's Fleet service does, and each Report the Keeper stores is recorded in acks. ReportSeen and WatchDesk are not served.
type fleetService struct {
	fleetv1connect.UnimplementedFleetHandler
	ctl  *controller
	acks *acks
}

// Take streams the work the Keeper queues for the caller's host until the caller goes, or until the stream is ended (see
// Fleet.DropTake). Each Work is counted as it is handed to the stream.
func (s *fleetService) Take(
	ctx context.Context, req *connect.Request[fleetv1.TakeRequest], stream *connect.ServerStream[fleetv1.TakeResponse],
) error {
	host := req.Header().Get(protocol.HeaderHost)
	// The stream is sent on by the Keeper and, for a test that hands a Work again (see Fleet.Redeliver), by the test's goroutine,
	// so each send holds sendMu.
	var sendMu sync.Mutex
	send := func(resp *fleetv1.TakeResponse) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		s.acks.recordDelivery(host, resp.GetWork())
		return stream.Send(resp)
	}
	takeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	id := s.ctl.takes.add(host, cancel, send)
	defer s.ctl.takes.remove(id)
	if err := s.ctl.current().Take(takeCtx, host, send); err != nil {
		return fmt.Errorf("fleettest: take for %s: %w", host, err)
	}
	return nil
}

// Report stores one report of the caller's host with the Keeper, and records it once stored. A Result that the test holds
// is refused instead, and is not stored (see Fleet.HoldResults).
func (s *fleetService) Report(
	ctx context.Context, req *connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	host := req.Header().Get(protocol.HeaderHost)
	if s.acks.refuseResult(host, req.Msg) {
		return nil, fmt.Errorf("fleettest: the controller refuses the results of %s", host)
	}
	resp, err := s.ctl.current().Report(ctx, host, req.Msg)
	if err != nil {
		return nil, fmt.Errorf("fleettest: report from %s: %w", host, err)
	}
	s.acks.record(host, req.Msg)
	return connect.NewResponse(resp), nil
}

// startAgent starts the agent named name for the first time. It makes the agent's root and state directory, registers
// the agent's Holders and Hosts in f, and serves the agent (see serve).
func (f *Fleet) startAgent(tb testing.TB, name string) {
	tb.Helper()
	f.Roots[name] = tb.TempDir()
	f.StateDirs[name] = shortDir(tb)
	f.Holders[name] = fleethost.New(fleethost.Config{Name: name, Keeper: f.inbox, Clock: f.clock})
	f.Hosts[name] = f.Holders[name].Exec()
	f.refusers[name] = newRefuser(tb)
	f.serve(tb, name)
	// The stop is registered once, here. Cleanups run last in first out, so it runs after each cleanup the test registers
	// later, such as a stop of a session on the agent, and it stops whichever rig RestartAgent served last.
	tb.Cleanup(func() { f.StopAgent(tb, name) })
}

// newRefuser starts the listener that stands in for a host. It binds a loopback port, which the listener holds until tb
// ends, and it accepts each connection that a dial makes, counts it, and closes it without serving it.
func newRefuser(tb testing.TB) *refuser {
	tb.Helper()
	ln, err := (&net.ListenConfig{}).Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("listen for a host's advertised address: %v", err)
	}
	ref := &refuser{ln: ln, addr: ln.Addr().String(), served: make(chan error, 1)}
	go func() { ref.served <- ref.refuse() }()
	tb.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			tb.Errorf("close the listener at %s: %v", ref.addr, closeErr)
		}
		if serveErr := <-ref.served; serveErr != nil {
			tb.Errorf("refuse connections at %s: %v", ref.addr, serveErr)
		}
	})
	return ref
}

// refuse accepts each connection until the listener closes. It counts each one and closes it at once, without a read or
// a write. It returns the errors that closing a connection raised, and an accept error other than the listener's close.
func (r *refuser) refuse() error {
	var errs []error
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				errs = append(errs, fmt.Errorf("accept at %s: %w", r.addr, err))
			}
			return errors.Join(errs...)
		}
		r.mu.Lock()
		r.accepted++
		r.mu.Unlock()
		if closeErr := conn.Close(); closeErr != nil {
			errs = append(errs, fmt.Errorf("close a connection at %s: %w", r.addr, closeErr))
		}
	}
}

// count returns how many connections the listener has accepted.
func (r *refuser) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accepted
}

// serve serves the agent named name over the root and state directory it has: its relay, its node.Agent, which serves
// no connection, and the Take and Report loops that carry its work. The relay admits the agent at the host's advertised
// address, which is the address of the refuser that startAgent made for name. The relay and the loops run until
// StopAgent. They do not end with tb's context, which ends before the cleanups run, so a cleanup can still reach the
// agent. serve makes the rig of the agent the one that f holds for name.
func (f *Fleet) serve(tb testing.TB, name string) {
	tb.Helper()
	ctx := context.WithoutCancel(tb.Context())
	relay, err := hostrelay.Listen(ctx, hostrelay.Config{
		Address: "127.0.0.1:0",
		Hosts:   []hosts.Host{{Name: name, Address: f.refusers[name].addr}},
		WhoIs:   fleetWhoIs{name: name},
		Handler: f.handler,
		Secret:  fleetSecret,
	})
	if err != nil {
		tb.Fatalf("listen the relay of agent %s: %v", name, err)
	}
	relayCtx, relayCancel := context.WithCancel(ctx)
	relayServed := make(chan error, 1)
	go func() { relayServed <- relay.Serve(relayCtx) }()

	relayAddr := relay.Addr().String()
	root, stateDir := f.Roots[name], f.StateDirs[name]
	agent, err := node.NewAgent(node.AgentConfig{
		Holders: holderhost.NewLocal(holderhost.LocalConfig{
			Shell:    f.opts.Shell,
			Claude:   f.opts.Claude,
			Environ:  f.opts.Environ,
			StateDir: stateDir,
		}),
		StateDir: stateDir,
		Roots:    []string{root},
		Local:    hostexec.NewLocal(),
		WakePane: f.opts.WakePane,
	})
	if err != nil {
		tb.Fatalf("new agent %s: %v", name, err)
	}
	transport := &http.Transport{DialContext: (&net.Dialer{}).DialContext}
	tb.Cleanup(transport.CloseIdleConnections)
	client := fleetv1connect.NewFleetClient(
		&http.Client{Transport: secretTransport{base: transport}}, "http://"+relayAddr,
	)
	loopCtx, cancel := context.WithCancel(ctx)
	rig := &agentRig{
		relay:       relay,
		relayCancel: relayCancel,
		relayServed: relayServed,
		cancel:      cancel,
		takeDone:    make(chan error, 1),
		reportDone:  make(chan error, 1),
		clock:       newFakeClock(fleetEpoch()),
	}
	cfg := fleetagent.Config{
		Host:      name,
		Fleet:     client,
		Panes:     fakePanes{panes: f.opts.Panes},
		Folders:   func() ([]string, []string) { return node.FoldersUnder([]string{root}), []string{root} },
		Build:     fleetBuild,
		StateDir:  stateDir,
		RunUnit:   runUnitUnsupported,
		UnitState: unitStateUnsupported,
		Clock:     rig.clock,
		HostWork:  countedHostWork{HostWork: agent, host: name, acks: f.acks},
		LinkDial:  func(ctx context.Context, id string) (net.Conn, error) { return rig.openLink(ctx, relayAddr, id) },

		AfterSettle: f.opts.AfterSettle,
	}
	go func() { rig.takeDone <- fleetagent.Take(loopCtx, cfg) }()
	go func() { rig.reportDone <- fleetagent.Report(loopCtx, cfg) }()

	f.agents[name] = rig
}

// openLink dials the holder link of the Work whose id is id through the relay at relayAddr, as dialLink does, and keeps
// the connection for CutLinks. It counts each dial, which LinkDials reports.
func (r *agentRig) openLink(ctx context.Context, relayAddr, id string) (net.Conn, error) {
	r.linkMu.Lock()
	r.dials++
	r.linkMu.Unlock()
	conn, err := dialLink(ctx, relayAddr, id)
	if err != nil {
		return nil, err
	}
	r.linkMu.Lock()
	defer r.linkMu.Unlock()
	r.links = append(r.links, conn)
	return conn, nil
}

// countedHostWork is the HostWork of an agent that counts each Work the agent carries out for host. The counts are kept by
// the fleet, so they run across the agent's restarts.
type countedHostWork struct {
	fleetagent.HostWork
	host string
	acks *acks
}

// Answer counts work as carried out, then runs it.
func (c countedHostWork) Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result {
	c.acks.recordCarryOut(c.host, work)
	return c.HostWork.Answer(ctx, work)
}

// Link counts work as carried out, then runs it.
func (c countedHostWork) Link(
	ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error),
) *fleetv1.Result {
	c.acks.recordCarryOut(c.host, work)
	return c.HostWork.Link(ctx, work, dial)
}

// Follow counts work as carried out, then runs it.
func (c countedHostWork) Follow(
	ctx context.Context, work *fleetv1.Work,
	push func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
) *fleetv1.Result {
	c.acks.recordCarryOut(c.host, work)
	return c.HostWork.Follow(ctx, work, push)
}

// SettleWrite tells the agent that the Result of a write has been reported, as node.Agent's SettleWrite does, so the holder of the
// write's follow forgets the write's id. An agent that keeps no write ids is told nothing.
func (c countedHostWork) SettleWrite(follow, write string) {
	if settler, ok := c.HostWork.(interface{ SettleWrite(follow, write string) }); ok {
		settler.SettleWrite(follow, write)
	}
}

// StopAgent stops the agent named name. It ends the agent's Take and Report loops, and then closes its relay, so the
// relay accepts no connection, and returns once both are done. A stopped agent stays stopped until RestartAgent, so a
// second call does nothing.
func (f *Fleet) StopAgent(tb testing.TB, name string) {
	tb.Helper()
	rig := f.rig(tb, name)
	rig.stop.Do(func() {
		rig.cancel()
		if err := <-rig.takeDone; err != nil {
			tb.Errorf("agent %s: take: %v", name, err)
		}
		if err := <-rig.reportDone; err != nil {
			tb.Errorf("agent %s: report: %v", name, err)
		}
		rig.stopped.Store(true)
		rig.relayCancel()
		if err := <-rig.relayServed; err != nil {
			tb.Errorf("agent %s: relay: %v", name, err)
		}
	})
}

// RestartAgent starts the stopped agent named name again, over the root and state directory it kept, as a restarted
// host runs its agent again. It returns once the agent has sent its first heartbeat and its Take is open, so the agent
// is reachable and can take work. It fails the test for an agent that runs.
func (f *Fleet) RestartAgent(tb testing.TB, name string) {
	tb.Helper()
	if !f.rig(tb, name).stopped.Load() {
		tb.Fatalf("RestartAgent(%q): the agent runs, and only a stopped agent restarts", name)
	}
	f.serve(tb, name)
	f.beat(tb, name)
	f.markReady(tb, name)
}

// DropTake ends each Take stream that the controller serves for the agent named name, as a connection that drops does, and
// returns once the agent has opened its Take again. The agent opens it again once its reconnect wait ends on its clock, which
// awaitReconnect fires, so no wait of the test runs on a clock of its own. It fails the test for a name the fleet does not have.
func (f *Fleet) DropTake(tb testing.TB, name string) {
	tb.Helper()
	rig := f.rig(tb, name)
	f.ctl.takes.cancelHost(name)
	f.awaitDropped(name)
	f.awaitReconnect(rig, name)
}

// RestartController runs the controller again over the store it kept: each Take stream is ended, a new Keeper is made over the same
// store, and each running agent opens its Take on the new Keeper. The fleet's Keeper and Holders reach the new Keeper, so each
// follow the store holds is the one the new Keeper serves. It returns once each running agent's Take is open on it.
func (f *Fleet) RestartController(tb testing.TB) {
	tb.Helper()
	f.ctl.takes.cancelHost("")
	keeper := f.newKeeper()
	f.ctl.replace(keeper)
	f.inbox.swap(keeper)
	f.Keeper = keeper
	for _, name := range f.names {
		if rig, ok := f.agents[name]; ok && !rig.stopped.Load() {
			f.awaitDropped(name)
			f.awaitReconnect(rig, name)
		}
	}
}

// awaitDropped waits until the controller reads the Take of the host named name as not open, so that the stream that was ended
// is no longer taken for open.
func (f *Fleet) awaitDropped(name string) {
	keeper := f.ctl.current()
	for {
		ready, changed := keeper.Ready(name)
		if !ready {
			return
		}
		<-changed
	}
}

// awaitReconnect waits until the Take of the host named name is open on the controller's current Keeper. Each time the agent's
// clock has a timer set, it fires the timers, so the agent's reconnect wait ends, and the agent opens its Take again.
func (f *Fleet) awaitReconnect(rig *agentRig, name string) {
	keeper := f.ctl.current()
	for {
		if ready, _ := keeper.Ready(name); ready {
			return
		}
		rig.clock.awaitTimer()
		rig.clock.fire()
		ready, changed := keeper.Ready(name)
		if ready {
			return
		}
		select {
		case <-changed:
		case <-rig.clock.armed:
		}
	}
}

// LinkDials returns how many holder links the agent named name has been asked to dial. The agent dials one for each
// attach, gate_attach and gone Work it is given.
func (f *Fleet) LinkDials(tb testing.TB, name string) int {
	tb.Helper()
	rig := f.rig(tb, name)
	rig.linkMu.Lock()
	defer rig.linkMu.Unlock()
	return rig.dials
}

// CutLinks closes each holder link that the agent named name dialed since the last cut, so each link through them
// drops. A connection that the far end has already closed is not an error.
func (f *Fleet) CutLinks(tb testing.TB, name string) {
	tb.Helper()
	rig := f.rig(tb, name)
	rig.linkMu.Lock()
	links := rig.links
	rig.links = nil
	rig.linkMu.Unlock()
	for _, conn := range links {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			tb.Errorf("cut a holder link of agent %s: %v", name, err)
		}
	}
}

// WaitReach waits until the Keeper reads want for the agent named name. Only a stopped agent's reach changes by
// waiting: the fleet's clock moves past the moment the agent's last heartbeat expires, and each running agent sends its
// next heartbeat then, so it stays reachable. WaitReach fails the test for a want that a running agent does not read,
// and for a stopped agent that is asked to become reachable.
func (f *Fleet) WaitReach(tb testing.TB, name string, want bool) {
	tb.Helper()
	rig := f.rig(tb, name)
	reach, changed := f.Keeper.Reach(name)
	if reach == want {
		return
	}
	if !rig.stopped.Load() {
		tb.Fatalf("WaitReach(%q, %t): the agent runs and reads %t; WaitReach passes time only on a stopped agent",
			name, want, reach)
	}
	if want {
		tb.Fatalf("WaitReach(%q, true): the agent is stopped, so it cannot become reachable", name)
	}
	// A host heard exactly OfflineAfter ago is still reachable, so the clock moves one nanosecond past that moment.
	f.clock.advanceTo(f.Keeper.Heard(name).Add(fleetctl.OfflineAfter + time.Nanosecond))
	for other, running := range f.agents {
		if !running.stopped.Load() {
			f.beat(tb, other)
		}
	}
	<-changed
}

// AwaitUndelivered waits until the Keeper has passed a send to its Undelivered: a send that landed with a failed Result when no
// caller waited for it. It returns the host the send was queued for, and the send and its Result.
func (f *Fleet) AwaitUndelivered() (host string, work *fleetv1.Work, result *fleetv1.Result) {
	u := f.acks.awaitUndelivery()
	return u.host, u.work, u.result
}

// RoundTrips returns how many calls have queued work in the inbox of the host named name: each host's Holders reach the host
// through its inbox, one round trip for each call, so the count is the host's round trips so far.
func (f *Fleet) RoundTrips(tb testing.TB, name string) int {
	tb.Helper()
	f.rig(tb, name)
	f.inbox.mu.Lock()
	defer f.inbox.mu.Unlock()
	return f.inbox.calls[name]
}

// AdvertisedAddress returns the agent address that the host named name advertises: a loopback address with the port that
// the host's listener binds, which the relay admits the host's agent at. A dial to it reaches the listener, which counts
// the dial and closes it unserved (see InboundConns). It fails the test for a name the fleet does not have.
func (f *Fleet) AdvertisedAddress(tb testing.TB, name string) string {
	tb.Helper()
	return f.refuserOf(tb, name).addr
}

// InboundConns returns how many connections the host named name's listener has accepted. Each one was closed unserved, so
// the count is how many dials reached the host at its advertised address. It fails the test for a name the fleet does not
// have.
func (f *Fleet) InboundConns(tb testing.TB, name string) int {
	tb.Helper()
	return f.refuserOf(tb, name).count()
}

// refuserOf returns the listener that stands in for the host named name, and fails the test when the fleet has no such host.
func (f *Fleet) refuserOf(tb testing.TB, name string) *refuser {
	tb.Helper()
	r, ok := f.refusers[name]
	if !ok {
		tb.Fatalf("the fleet has no host %q", name)
	}
	return r
}

// HoldResults makes the controller refuse each Result that the host named name reports, until ReleaseResults. A refused
// Result is not stored, and its Report fails, so the host keeps the Result's records and reports it again on a later Take
// stream. It fails the test for a name the fleet does not have.
func (f *Fleet) HoldResults(tb testing.TB, name string) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.setHold(name, true)
}

// ReleaseResults ends HoldResults for the host named name, so the controller stores each Result it reports again. It fails
// the test for a name the fleet does not have.
func (f *Fleet) ReleaseResults(tb testing.TB, name string) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.setHold(name, false)
}

// AwaitRefused waits until the controller has refused at least n Results of the host named name. It fails the test for a
// name the fleet does not have.
func (f *Fleet) AwaitRefused(tb testing.TB, name string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitRefused(name, n)
}

// AwaitRefusedKind waits until the controller has refused at least n Results of Works of kind, as node.KindName names it, of the
// host named name. A Result of another kind, such as a cursor's, is not counted. It fails the test for a name the fleet does not
// have.
func (f *Fleet) AwaitRefusedKind(tb testing.TB, name, kind string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitRefusedKind(name, kind, n)
}

// Deliveries returns how many Works of kind, as node.KindName names it, the controller has handed to the Take streams of the
// host named name. It fails the test for a name the fleet does not have.
func (f *Fleet) Deliveries(tb testing.TB, name, kind string) int {
	tb.Helper()
	f.refuserOf(tb, name)
	return f.acks.deliveriesOf(name, kind)
}

// AwaitDeliveries waits until the controller has handed at least n Works of kind, as node.KindName names it, to the Take streams of
// the host named name. It fails the test for a name the fleet does not have.
func (f *Fleet) AwaitDeliveries(tb testing.TB, name, kind string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitDelivered(hostKind{host: name, kind: kind}, n)
}

// FollowDeliveries returns how many follow Works of the session id the controller has handed to the Take streams of the host
// named name, so each follow the session has had on the host is counted once. It fails the test for a name the fleet does not
// have.
func (f *Fleet) FollowDeliveries(tb testing.TB, name, session string) int {
	tb.Helper()
	f.refuserOf(tb, name)
	return f.acks.followsOf(name, session)
}

// AwaitEndDeliveries waits until the controller has handed at least n end Works of the session id to the Take streams of the
// host named name, so the end watch of that session is on the stream n times. It fails the test for a name the fleet does not
// have.
func (f *Fleet) AwaitEndDeliveries(tb testing.TB, name, session string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitEnds(name, session, n)
}

// AwaitFollowDeliveries waits until the controller has handed at least n follow Works of the session id to the Take streams of
// the host named name, so the follow of that session is on the stream n times. It fails the test for a name the fleet does not
// have.
func (f *Fleet) AwaitFollowDeliveries(tb testing.TB, name, session string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitFollows(name, session, n)
}

// AwaitCursorsAnswered waits until the host named name has answered each cursor the controller holds for it. The host answers a
// cursor once its node has handled it, so each ack the cursor carries has been sent on the connection to its holder by then. It
// fails the test for a name the fleet does not have.
func (f *Fleet) AwaitCursorsAnswered(tb testing.TB, name string) {
	tb.Helper()
	f.refuserOf(tb, name)
	for {
		changed := f.acks.changes()
		items, err := f.store.UnsettledWork(tb.Context(), name)
		if err != nil {
			tb.Fatalf("list the unsettled work of %s: %v", name, err)
		}
		if !hasCursor(items) {
			return
		}
		<-changed
	}
}

// hasCursor reports whether items holds a cursor Work.
func hasCursor(items []store.InboxItem) bool {
	for _, item := range items {
		if item.Kind == fleetv1.WorkKind_WORK_KIND_CURSOR {
			return true
		}
	}
	return false
}

// Queued returns the items of kind in the inbox of the host named name, settled or not, in id order. It reads the controller's
// store, so it runs whether or not the host is up. It fails the test for a name the fleet does not have.
func (f *Fleet) Queued(tb testing.TB, name string, kind fleetv1.WorkKind) []store.InboxItem {
	tb.Helper()
	f.refuserOf(tb, name)
	items, err := f.store.InboxItemsOfKind(context.Background(), name, kind)
	if err != nil {
		tb.Fatalf("read the inbox of host %s: %v", name, err)
	}
	return items
}

// AwaitResult waits until the controller has stored the Result of the Work whose id is id, as the host named name reported it. It
// fails the test for a name the fleet does not have.
func (f *Fleet) AwaitResult(tb testing.TB, name, id string) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitResult(id)
}

// CarryOuts returns how many Works of kind, as node.KindName names it, the host named name has carried out, across its
// restarts. A Work the host answers from its records is not carried out. It fails the test for a name the fleet does not
// have.
func (f *Fleet) CarryOuts(tb testing.TB, name, kind string) int {
	tb.Helper()
	f.refuserOf(tb, name)
	return f.acks.carryOutsOf(name, kind)
}

// LastDelivered returns the last Work of kind, as node.KindName names it, that the controller handed to the host named name on a
// Take stream, or nil when it handed none. It fails the test for a name the fleet does not have.
func (f *Fleet) LastDelivered(tb testing.TB, name, kind string) *fleetv1.Work {
	tb.Helper()
	f.refuserOf(tb, name)
	return f.acks.lastDeliveredOf(name, kind)
}

// Redeliver hands work to the host named name on the Take stream that the controller has open for it, so the host receives a Work
// it has received before, as a Take does that listed the Work before the Work's Result was stored. It fails the test when the host
// has no Take open, and for a name the fleet does not have.
func (f *Fleet) Redeliver(tb testing.TB, name string, work *fleetv1.Work) {
	tb.Helper()
	f.refuserOf(tb, name)
	if err := f.ctl.takes.sendTo(name, &fleetv1.TakeResponse{Work: work}); err != nil {
		tb.Fatalf("redeliver work %s to %s: %v", work.GetId(), name, err)
	}
}

// AwaitResults waits until the host named name has had at least n Results stored for the Work id. It fails the test for a name the
// fleet does not have.
func (f *Fleet) AwaitResults(tb testing.TB, name, id string, n int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitResultsOf(name, id, n)
}

// ResultsOf returns how many Results the controller has stored for the Work id of the host named name. It counts without waiting,
// so a test that needs the count after a Work the host handles later reads it once that Work is answered. It fails the test for a
// name the fleet does not have.
func (f *Fleet) ResultsOf(tb testing.TB, name, id string) int {
	tb.Helper()
	f.refuserOf(tb, name)
	return f.acks.resultsCountOf(name, id)
}

// AwaitHandledAgain waits until the host named name has handled the Work id, of kind, again after it had results Results stored for
// it and carried out carried Works of kind: the host either answers the Work with a Result stored, or carries it out, and the wait
// ends at whichever comes first. A test checks the carry-outs after it, so a host that carries the Work out again fails the test
// at once. It fails the test for a name the fleet does not have.
func (f *Fleet) AwaitHandledAgain(tb testing.TB, name, id, kind string, results, carried int) {
	tb.Helper()
	f.refuserOf(tb, name)
	f.acks.awaitHandledAgain(name, id, kind, results, carried)
}

// AdvanceClock moves the fleet's clock on by d, and fires each Keeper timer it passes. No agent sends a heartbeat meanwhile,
// so each host reads as it was last heard, d later: a host last heard OfflineAfter or more ago reads unreachable.
func (f *Fleet) AdvanceClock(d time.Duration) {
	f.clock.advanceTo(f.clock.Now().Add(d))
}

// beat has the running agent named name send its next heartbeat. It waits until the agent's report loop is waiting on
// its heartbeat timer, fires that timer, and waits until the Keeper has stored the heartbeat.
func (f *Fleet) beat(tb testing.TB, name string) {
	tb.Helper()
	rig := f.rig(tb, name)
	before := f.acks.beatsOf(name)
	rig.clock.awaitTimer()
	rig.clock.fire()
	f.acks.awaitBeats(name, before+1)
}

// markReady queues an update for the agent named name whose target is the build the agent runs, so the agent answers it
// without an install. The Keeper sends a stored item once the agent's Take is open, so the answer shows that the Take
// is open and that the agent's reports reach the Keeper.
func (f *Fleet) markReady(tb testing.TB, name string) {
	tb.Helper()
	id, queued, err := f.Keeper.QueueUpdate(tb.Context(), name, fleetBuild, nil, nil)
	if err != nil {
		tb.Fatalf("queue the update that marks agent %s ready: %v", name, err)
	}
	if !queued {
		tb.Fatalf("the update that marks agent %s ready was not queued", name)
	}
	f.acks.awaitResult(id)
}

// PushCommit commits an empty commit with message onto Origin's main, through a scratch clone of Origin, and returns
// the id of the commit.
func (f *Fleet) PushCommit(tb testing.TB, message string) string {
	tb.Helper()
	root := tb.TempDir()
	runGit(tb, root, "clone", "-q", f.Origin, "scratch")
	scratch := filepath.Join(root, "scratch")
	runGit(tb, scratch, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", message)
	runGit(tb, scratch, "push", "-q", "origin", "HEAD:refs/heads/main")
	return runGit(tb, scratch, "rev-parse", "HEAD")
}

// rig returns the started agent named name, and fails the test when the fleet has no such agent.
func (f *Fleet) rig(tb testing.TB, name string) *agentRig {
	tb.Helper()
	rig, ok := f.agents[name]
	if !ok {
		tb.Fatalf("the fleet has no agent %q", name)
	}
	return rig
}

// shortDir returns a state directory that is removed when tb ends. It is made by makeShortDir, not by tb.TempDir, since
// a holder's socket path must fit the socket address limit, which a TempDir path can exceed.
func shortDir(tb testing.TB) string {
	tb.Helper()
	dir, err := makeShortDir()
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if rmErr := os.RemoveAll(dir); rmErr != nil {
			tb.Errorf("remove %s: %v", dir, rmErr)
		}
	})
	return dir
}

// makeShortDir makes a directory under the system's temporary directory, and returns its path. The caller removes it.
func makeShortDir() (string, error) {
	dir, err := os.MkdirTemp("", "fleet")
	if err != nil {
		return "", fmt.Errorf("make a state directory: %w", err)
	}
	return dir, nil
}

// runGit runs git with args in dir, with the fleet's commit identity, and returns its stdout with the surrounding space
// trimmed. It fails the test when git fails.
func runGit(tb testing.TB, dir string, args ...string) string {
	tb.Helper()
	env := []string{
		"GIT_AUTHOR_NAME=fleettest",
		"GIT_AUTHOR_EMAIL=fleettest@fleet.test",
		"GIT_COMMITTER_NAME=fleettest",
		"GIT_COMMITTER_EMAIL=fleettest@fleet.test",
	}
	out, err := hostexec.NewLocal().Git(tb.Context(), hostexec.GitCall{Dir: dir, Args: args, Env: env})
	if err != nil {
		tb.Fatalf("git %s in %s: %v", strings.Join(args, " "), dir, err)
	}
	return strings.TrimSpace(string(out))
}

// fleetWhoIs names every address as the agent named name, signed in as fleetLogin. Each relay admits one agent, so its
// WhoIs names both the relay's own address and each peer as that agent.
type fleetWhoIs struct {
	name string
}

// WhoIs names the node that addr belongs to: the agent, signed in as fleetLogin, on loopback. The fleet runs on loopback, and
// a host's advertised address is a loopback port, so a relay matches the agent by that address (see hostrelay.matches).
func (w fleetWhoIs) WhoIs(_ context.Context, _ string) (*apitype.WhoIsResponse, error) {
	loopback := netip.MustParsePrefix("127.0.0.1/32")
	return &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{ComputedName: w.name, Addresses: []netip.Prefix{loopback}},
		UserProfile: &tailcfg.UserProfile{LoginName: fleetLogin},
	}, nil
}

// secretTransport sends each request with the fleet secret, as the controller's forwarder does for an agent's calls.
type secretTransport struct {
	base http.RoundTripper
}

// RoundTrip sends a copy of req with the fleet secret set as protocol.HeaderSecret.
func (t secretTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(protocol.HeaderSecret, fleetSecret)
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("fleettest: round trip: %w", err)
	}
	return resp, nil
}

// dialLink dials the holder link of the Work whose id is id through the relay at relayAddr. It sends the upgrade of
// protocol.LinkPath with the id, and returns the raw connection once the controller answers 101 Switching Protocols.
// Any other answer fails the dial, and so does a ctx that ends before the answer.
func dialLink(ctx context.Context, relayAddr, id string) (net.Conn, error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", relayAddr)
	if err != nil {
		return nil, fmt.Errorf("fleettest: dial the relay: %w", err)
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodGet, "http://"+relayAddr+protocol.LinkPath+url.PathEscape(id), nil,
	)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("fleettest: holder link request: %w", err), conn.Close())
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", protocol.LinkUpgrade)
	req.Header.Set(protocol.HeaderSecret, fleetSecret)
	// closed receives the error of the close that ctx's end starts, so the close is never dropped.
	closed := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { closed <- conn.Close() })
	reader := bufio.NewReader(conn)
	err = req.Write(conn)
	var resp *http.Response
	if err == nil {
		resp, err = http.ReadResponse(reader, req)
	}
	if !stop() {
		return nil, errors.Join(fmt.Errorf("fleettest: holder link %s: %w", id, ctx.Err()), <-closed)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("fleettest: holder link %s: %w", id, err), conn.Close())
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return nil, errors.Join(
			fmt.Errorf("fleettest: holder link %s answered %s, not 101 Switching Protocols", id, resp.Status),
			resp.Body.Close(), conn.Close(),
		)
	}
	if closeErr := resp.Body.Close(); closeErr != nil {
		return nil, errors.Join(
			fmt.Errorf("fleettest: holder link %s: close the answer: %w", id, closeErr), conn.Close(),
		)
	}
	// The controller speaks the holder wire only once the host has answered, so the reader holds no bytes of the link.
	if buffered := reader.Buffered(); buffered > 0 {
		return nil, errors.Join(
			fmt.Errorf("fleettest: holder link %s carried %d bytes before the host answered", id, buffered),
			conn.Close(),
		)
	}
	return conn, nil
}

// runUnitUnsupported is the RunUnit of each agent. The fleet's agents run no install, so it fails any run.
func runUnitUnsupported(context.Context, string, []string) error {
	return errors.New("fleettest: the fleet's agents run no units")
}

// unitStateUnsupported is the UnitState of each agent. The fleet's agents run no install, so it fails any read.
func unitStateUnsupported(context.Context, string) (string, error) {
	return "", errors.New("fleettest: the fleet's agents run no units")
}

// fakePanes is the HostPanes of each agent. Its Handler serves the panes of the fleet's Options, or lists no panes when
// they give none, and its Watch sends the empty listing and then waits for ctx to end.
type fakePanes struct {
	panes orreryv1connect.PanesHandler
}

// emptyPanes answers Panes.List with no panes. The other Panes calls are not served.
type emptyPanes struct {
	orreryv1connect.UnimplementedPanesHandler
}

// List answers with no panes.
func (emptyPanes) List(
	context.Context, *connect.Request[orreryv1.PanesListRequest],
) (*connect.Response[orreryv1.PanesListResponse], error) {
	return connect.NewResponse(&orreryv1.PanesListResponse{}), nil
}

// Handler serves the panes of the fleet's Options, or Panes.List with no panes when it gives none. The agent reads each
// heartbeat's listing through this handler, so a handler the Options give still answers List with no panes.
func (p fakePanes) Handler() http.Handler {
	var svc orreryv1connect.PanesHandler = emptyPanes{}
	if p.panes != nil {
		svc = listedPanes{PanesHandler: p.panes}
	}
	path, handler := orreryv1connect.NewPanesHandler(svc)
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	return mux
}

// listedPanes is the Panes of an agent whose Options give a handler. Its List answers with no panes, as emptyPanes does, and
// each other call goes to the handler.
type listedPanes struct {
	orreryv1connect.PanesHandler
}

// List answers with no panes.
func (listedPanes) List(ctx context.Context, req *connect.Request[orreryv1.PanesListRequest]) (
	*connect.Response[orreryv1.PanesListResponse], error,
) {
	return emptyPanes{}.List(ctx, req)
}

// Watch sends the empty listing, then waits until ctx ends.
func (fakePanes) Watch(ctx context.Context, send func(node.PaneEvent) error) error {
	if err := send(node.PaneEvent{Full: true}); err != nil {
		return err
	}
	<-ctx.Done()
	return fmt.Errorf("fleettest: pane watch: %w", ctx.Err())
}

// DeclinePane declines nothing, since the fleet's agents list no panes.
func (fakePanes) DeclinePane(context.Context, string, string) error {
	return errors.New("fleettest: the fleet's agents list no panes")
}

// acks records the heartbeats and Results that the Keeper stores, the sends it passes to Undelivered, the Results it refuses,
// and the Works it hands to each host's Take and each host carries out, so a test waits for one it expects. changed closes,
// and is replaced, at each record.
type acks struct {
	mu          sync.Mutex
	changed     chan struct{}
	beats       map[string]int
	results     map[string]bool
	undelivered []undelivery
	// holds marks each host whose Results are refused (see Fleet.HoldResults), and refused counts the Results refused, by host.
	holds   map[string]bool
	refused map[string]int
	// refusedKinds counts the Results refused by host and by the kind of the Work each answers, and handed names the kind of each
	// Work handed to a host's Take, by host and id.
	refusedKinds map[hostKind]int
	handed       map[hostWork]string
	// delivered counts the Works handed to each host's Take, and carried counts the Works each host carries out, by host and
	// kind. ends counts the end Works handed to each host's Take, and follows the follow Works, by host and session.
	delivered map[hostKind]int
	carried   map[hostKind]int
	ends      map[hostSession]int
	follows   map[hostSession]int
	// last holds the last Work handed to each host's Take, by host and kind, and resultsOf counts the Results stored, by host and id.
	last      map[hostKind]*fleetv1.Work
	resultsOf map[hostWork]int
}

// hostKind names the Works of one kind that one host has: the host's name, and the kind's name as node.KindName gives it.
type hostKind struct {
	host, kind string
}

// hostWork names one Work of one host by the id the Work carries.
type hostWork struct {
	host, id string
}

// hostSession names one session's Works on one host, such as its end or its follow: the host's name, and the session's id.
type hostSession struct {
	host, session string
}

// undelivery is one call of the Keeper's Undelivered: the host, and the send and the failed Result that landed late.
type undelivery struct {
	host   string
	work   *fleetv1.Work
	result *fleetv1.Result
}

// newAcks returns an acks that has recorded nothing.
func newAcks() *acks {
	return &acks{
		changed:      make(chan struct{}),
		beats:        make(map[string]int),
		results:      make(map[string]bool),
		holds:        make(map[string]bool),
		refused:      make(map[string]int),
		refusedKinds: make(map[hostKind]int),
		handed:       make(map[hostWork]string),
		delivered:    make(map[hostKind]int),
		carried:      make(map[hostKind]int),
		ends:         make(map[hostSession]int),
		follows:      make(map[hostSession]int),
		last:         make(map[hostKind]*fleetv1.Work),
		resultsOf:    make(map[hostWork]int),
	}
}

// record notes one report of host that the Keeper stored, and wakes each waiter.
func (a *acks) record(host string, req *fleetv1.ReportRequest) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch body := req.GetBody().(type) {
	case *fleetv1.ReportRequest_Heartbeat:
		a.beats[host]++
	case *fleetv1.ReportRequest_Result:
		a.results[body.Result.GetId()] = true
		a.resultsOf[hostWork{host: host, id: body.Result.GetId()}]++
	}
	a.wake()
}

// refuseResult reports whether the controller refuses req, a report of host: it does when req is a Result and the host's
// Results are held. A refused Result is counted.
func (a *acks) refuseResult(host string, req *fleetv1.ReportRequest) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, isResult := req.GetBody().(*fleetv1.ReportRequest_Result); !isResult || !a.holds[host] {
		return false
	}
	a.refused[host]++
	kind := a.handed[hostWork{host: host, id: req.GetResult().GetId()}]
	a.refusedKinds[hostKind{host: host, kind: kind}]++
	a.wake()
	return true
}

// setHold sets whether the Results of host are refused, and wakes each waiter.
func (a *acks) setHold(host string, held bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.holds[host] = held
	a.wake()
}

// awaitRefused waits until the controller has refused at least n Results of host.
func (a *acks) awaitRefused(host string, n int) {
	a.await(func() bool { return a.refused[host] >= n })
}

// awaitRefusedKind waits until the controller has refused at least n Results of Works of kind on host.
func (a *acks) awaitRefusedKind(host, kind string, n int) {
	a.await(func() bool { return a.refusedKinds[hostKind{host: host, kind: kind}] >= n })
}

// recordDelivery counts work as handed to the Take stream of host, and wakes each waiter. A TakeResponse with no Work counts
// nothing.
func (a *acks) recordDelivery(host string, work *fleetv1.Work) {
	if work == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.delivered[hostKind{host: host, kind: node.KindName(work)}]++
	a.last[hostKind{host: host, kind: node.KindName(work)}] = work
	a.handed[hostWork{host: host, id: work.GetId()}] = node.KindName(work)
	if end := work.GetEnd(); end != nil {
		a.ends[hostSession{host: host, session: end.GetSession()}]++
	}
	if follow := work.GetFollow(); follow != nil {
		a.follows[hostSession{host: host, session: follow.GetSession()}]++
	}
	a.wake()
}

// awaitDelivered waits until the controller has handed at least n Works of hk to a Take stream.
func (a *acks) awaitDelivered(hk hostKind, n int) {
	a.await(func() bool { return a.delivered[hk] >= n })
}

// deliveriesOf returns how many Works of kind the controller has handed to the Take streams of host.
func (a *acks) deliveriesOf(host, kind string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.delivered[hostKind{host: host, kind: kind}]
}

// awaitEnds waits until the controller has handed at least n end Works of session to the Take streams of host.
func (a *acks) awaitEnds(host, session string, n int) {
	a.await(func() bool { return a.ends[hostSession{host: host, session: session}] >= n })
}

// followsOf returns how many follow Works of session the controller has handed to the Take streams of host.
func (a *acks) followsOf(host, session string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.follows[hostSession{host: host, session: session}]
}

// awaitFollows waits until the controller has handed at least n follow Works of session to the Take streams of host.
func (a *acks) awaitFollows(host, session string, n int) {
	a.await(func() bool { return a.follows[hostSession{host: host, session: session}] >= n })
}

// recordCarryOut counts work as carried out by host, and wakes each waiter.
func (a *acks) recordCarryOut(host string, work *fleetv1.Work) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.carried[hostKind{host: host, kind: node.KindName(work)}]++
	a.wake()
}

// carryOutsOf returns how many Works of kind host has carried out.
func (a *acks) carryOutsOf(host, kind string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.carried[hostKind{host: host, kind: kind}]
}

// lastDeliveredOf returns the last Work of kind that host was handed on a Take stream, or nil when it was handed none.
func (a *acks) lastDeliveredOf(host, kind string) *fleetv1.Work {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last[hostKind{host: host, kind: kind}]
}

// awaitResultsOf waits until host has had at least n Results stored for the Work id.
func (a *acks) awaitResultsOf(host, id string, n int) {
	a.await(func() bool { return a.resultsOf[hostWork{host: host, id: id}] >= n })
}

// recordUndelivery notes one send of host that the Keeper passed to Undelivered, and wakes each waiter.
func (a *acks) recordUndelivery(host string, work *fleetv1.Work, result *fleetv1.Result) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.undelivered = append(a.undelivered, undelivery{host: host, work: work, result: result})
	a.wake()
}

// changes returns the channel that the next record, delivery or undelivery closes.
func (a *acks) changes() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.changed
}

// wake wakes each waiter. The caller holds mu.
func (a *acks) wake() {
	close(a.changed)
	a.changed = make(chan struct{})
}

// awaitUndelivery waits until the Keeper has passed a send to Undelivered, and returns the first one it passed.
func (a *acks) awaitUndelivery() undelivery {
	a.await(func() bool { return len(a.undelivered) > 0 })
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.undelivered[0]
}

// beatsOf returns how many heartbeats of host the Keeper has stored.
func (a *acks) beatsOf(host string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.beats[host]
}

// awaitBeats waits until the Keeper has stored n heartbeats of host.
func (a *acks) awaitBeats(host string, n int) {
	a.await(func() bool { return a.beats[host] >= n })
}

// resultsCountOf returns how many Results have been stored for the Work id of host.
func (a *acks) resultsCountOf(host, id string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.resultsOf[hostWork{host: host, id: id}]
}

// awaitHandledAgain waits until host has stored more than results Results for the Work id, or has carried out more than carried
// Works of kind.
func (a *acks) awaitHandledAgain(host, id, kind string, results, carried int) {
	a.await(func() bool {
		return a.resultsOf[hostWork{host: host, id: id}] > results ||
			a.carried[hostKind{host: host, kind: kind}] > carried
	})
}

// awaitResult waits until the Keeper has stored the Result of the Work whose id is id.
func (a *acks) awaitResult(id string) {
	a.await(func() bool { return a.results[id] })
}

// await returns once done reports true, which it checks under the lock each time a record wakes it.
func (a *acks) await(done func() bool) {
	for {
		a.mu.Lock()
		if done() {
			a.mu.Unlock()
			return
		}
		changed := a.changed
		a.mu.Unlock()
		<-changed
	}
}

// fakeClock is a holder.Clock whose time moves only when a test moves it. A timer is set by After and fires once:
// either when advanceTo passes its deadline, or when fire is called, which fires each timer that is set.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeTimer
	// armed receives a signal, without blocking, at each After, so awaitTimer looks again.
	armed chan struct{}
}

// fakeTimer is a timer that is set and not yet fired: the time it fires at, and the channel it fires on.
type fakeTimer struct {
	at    time.Time
	fired chan time.Time
}

// newFakeClock returns a fakeClock at now with no timers set.
func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now, armed: make(chan struct{}, 1)}
}

// Now returns the clock's time.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After sets a timer that fires d after the clock's time, and returns the channel it fires on.
func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	fired := make(chan time.Time, 1)
	c.mu.Lock()
	c.timers = append(c.timers, fakeTimer{at: c.now.Add(d), fired: fired})
	c.mu.Unlock()
	select {
	case c.armed <- struct{}{}:
	default:
	}
	return fired
}

// advanceTo moves the clock to at, when at is later, and fires each timer whose deadline has passed.
func (c *fakeClock) advanceTo(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if at.After(c.now) {
		c.now = at
	}
	kept := c.timers[:0]
	for _, timer := range c.timers {
		if timer.at.After(c.now) {
			kept = append(kept, timer)
			continue
		}
		timer.fired <- c.now
	}
	c.timers = kept
}

// fire fires each timer that is set, whatever its deadline.
func (c *fakeClock) fire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, timer := range c.timers {
		timer.fired <- c.now
	}
	c.timers = nil
}

// awaitTimer waits until at least one timer is set.
func (c *fakeClock) awaitTimer() {
	for {
		c.mu.Lock()
		set := len(c.timers) > 0
		c.mu.Unlock()
		if set {
			return
		}
		<-c.armed
	}
}
