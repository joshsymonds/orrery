package hostrelay

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	controlPath    = clientPath + "/control"
	controlUpgrade = "orrery-client"
	controlReady   = "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: " + controlUpgrade + "\r\n\r\n"
)

type clientHub struct {
	exchange *ClientExchange
	mu       sync.Mutex
	links    map[string]*clientLink
	pins     map[string]clientIdentity
	sequence uint64
	latest   map[string]uint64
}

type clientLink struct {
	session    ClientSession
	check      func(context.Context) bool
	conn       net.Conn
	cancel     context.CancelFunc
	done       <-chan struct{}
	calls      chan clientPacket
	replies    chan clientPacket
	admissions sync.Map
	events     *ClientEvents
	notify     chan struct{}
}

type clientPacket struct {
	ID      string
	Command *ClientCommand
	Reply   *ClientReply
	Ready   *ClientSession
}

// OpenClientExchange installs only observation operations. Call before Serve.
func (r *Relay) OpenClientExchange(ready func(ClientSession)) (*ClientExchange, error) {
	if r.clients != nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	hub := &clientHub{
		links:  make(map[string]*clientLink),
		pins:   make(map[string]clientIdentity),
		latest: make(map[string]uint64),
	}
	exchange, err := NewClientExchange(ClientExchangeEdges{CurrentSession: hub.session, Call: hub.call, Ready: ready})
	if err != nil {
		return nil, fmt.Errorf("open client exchange: %w", err)
	}
	hub.exchange = exchange
	exchange.association = hub.association
	r.clients = hub
	return exchange, nil
}

// Session selects a live generation for recovery from durable selectors.
func (exchange *ClientExchange) Session(host string) (ClientSession, bool) {
	if !exchange.Complete() {
		return ClientSession{}, false
	}
	return exchange.edges.CurrentSession(host)
}

// Association resolves only an assertion consumed on a still-open Acquire.
func (exchange *ClientExchange) Association(ctx context.Context, assertion ClientAssertion) (ClientAssociation, error) {
	if exchange == nil || exchange.association == nil || ctx.Err() != nil {
		return ClientAssociation{}, fleet.ErrStaleRuling
	}
	return exchange.association(assertion)
}

func (hub *clientHub) link(host string) *clientLink {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	link := hub.links[host]
	if link != nil {
		select {
		case <-link.done:
			return nil
		default:
		}
	}
	return link
}

func (hub *clientHub) session(host string) (ClientSession, bool) {
	if link := hub.link(host); link != nil {
		return link.session, true
	}
	return ClientSession{}, false
}

type liveAdmission struct {
	assertion ClientAssertion
	done      <-chan struct{}
}

func (hub *clientHub) association(assertion ClientAssertion) (ClientAssociation, error) {
	if link := hub.link(assertion.Peer.Host); link != nil {
		value, _ := link.admissions.Load(assertion.ID)
		if admission, ok := value.(liveAdmission); ok && admission.assertion == assertion {
			select {
			case <-admission.done:
				return ClientAssociation{}, fleet.ErrStaleRuling
			default:
			}
			return ClientAssociation{Session: link.session, Assertion: assertion}, nil
		}
	}
	return ClientAssociation{}, fleet.ErrStaleRuling
}

func (hub *clientHub) consume(ctx context.Context, assertion ClientAssertion, generation string) bool {
	link := hub.link(assertion.Peer.Host)
	if link == nil || link.session.Generation != generation {
		return false
	}
	cmd := ClientCommand{Session: link.session, Operation: ClientAssociate, Assertion: assertion}
	reply, err := link.send(ctx, cmd)
	if err != nil || !cmd.accepts(reply) || !hub.exchange.current(link.session) {
		return false
	}
	link.admissions.Store(assertion.ID, liveAdmission{assertion, ctx.Done()})
	context.AfterFunc(ctx, func() { link.admissions.Delete(assertion.ID) })
	return true
}

func (hub *clientHub) call(ctx context.Context, cmd ClientCommand) (ClientReply, error) {
	link := hub.link(cmd.Session.Host)
	if link == nil || link.session != cmd.Session || cmd.Operation == ClientAssociate {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	if cmd.Assertion.ID != "" {
		if _, err := hub.association(cmd.Assertion); err != nil {
			return ClientReply{}, fleet.ErrStaleRuling
		}
	}
	if cmd.Operation != ClientRedeem {
		return link.send(ctx, cmd)
	}
	// Inspect independently before asking the node to consume this exact
	// event. A lost reply leaves inspection available to reconciliation.
	inspect := cmd
	inspect.Operation = ClientInspect
	seen, err := link.send(ctx, inspect)
	if err != nil || !inspect.accepts(seen) || !seen.Record.terminal() {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	cmd.EventID = seen.Record.EventID
	reply, err := link.send(ctx, cmd)
	if err != nil || !cmd.accepts(reply) || seen.Record.State != reply.Record.State ||
		seen.Record.ExitCode != reply.Record.ExitCode ||
		link.events.Redeem(reply, cmd.Attempt, seen.Record.Child) != nil {
		return ClientReply{}, fleet.ErrStaleRuling
	}
	return reply, nil
}

// One outstanding call. Cancellation after dispatch cuts the link so a
// late response can never answer a subsequent request.
func (link *clientLink) send(ctx context.Context, cmd ClientCommand) (ClientReply, error) {
	packet := clientPacket{ID: rand.Text(), Command: &cmd}
	select {
	case <-ctx.Done():
		return ClientReply{}, fleet.ErrRulingsUnavailable
	case <-link.done:
		return ClientReply{}, fleet.ErrRulingsUnavailable
	case link.calls <- packet:
	}
	select {
	case <-ctx.Done():
		link.cancel()
	case <-link.done:
	case response := <-link.replies:
		if response.ID == packet.ID && response.Reply != nil && response.Reply.Session == cmd.Session &&
			response.Reply.Operation == cmd.Operation {
			return *response.Reply, nil
		}
	}
	return ClientReply{}, fleet.ErrStaleRuling
}

func (r *Relay) clientControl(next http.Handler) http.Handler {
	// Without an exchange, fixedHandler already rejects the private method
	// on every path except the owner endpoint.
	if r.clients == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != controlPath {
			next.ServeHTTP(w, req)
			return
		}
		peer, ok := req.Context().Value(socketKey{}).(*peerConn)
		if !ok || req.Method != fixedMethod || req.Body != http.NoBody || req.URL.RawQuery != "" ||
			req.Header.Get("Upgrade") != controlUpgrade || req.Header.Values(protocol.HeaderSession) != nil ||
			req.Header.Values(protocol.HeaderHost) != nil || req.Header.Values(protocol.HeaderSecret) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		r.acceptClient(w, req, peer)
	})
}

type clientIdentity struct{ Login, Node, Controller string }

func clientDevice(ctx context.Context, who node.WhoIs, address, login, reach string) string {
	lookup, cancel := context.WithTimeout(ctx, whoIsTimeout)
	defer cancel()
	info, err := who.WhoIs(lookup, address)
	if err != nil || info == nil || info.Node == nil || info.Node.IsTagged() || info.UserProfile == nil ||
		login == "" || info.UserProfile.LoginName != login || reach != "" && !matches(info.Node, reach) {
		return ""
	}
	return string(info.Node.StableID)
}

func (id clientIdentity) valid() bool {
	return id.Controller != "" && id.Node != "" && id.Controller != id.Node
}

func (id clientIdentity) authenticate(
	conn net.Conn,
	reader io.Reader,
	live ClientSession,
	secret string,
	server bool,
) bool {
	local, remote := conn.LocalAddr().String(), conn.RemoteAddr().String()
	if server {
		local, remote = remote, local
	}
	transcript, err := json.Marshal([]any{controlPath, protocol.FleetProtocolVersion, local, remote, id, live})
	return err == nil && secret != "" && id.valid() && id.Node == live.Incarnation && live.Version == ClientProtocol &&
		authenticateSocket(conn, reader, secret, transcript, server)
}

func (r *Relay) acceptClient(w http.ResponseWriter, req *http.Request, binding *peerConn) {
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	id := clientIdentity{
		r.login,
		string(binding.stable),
		clientDevice(ctx, r.whoIs, binding.LocalAddr().String(), r.login, ""),
	}
	check := r.clientCheck(binding, id)
	if !id.valid() || !check(ctx) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	hub := r.clients
	hub.mu.Lock()
	hub.sequence++
	order := hub.sequence
	hub.mu.Unlock()
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		r.logger.WarnContext(ctx, "hijack observation connection", "err", err)
		return
	}
	defer closeFixed(conn)
	stop := context.AfterFunc(ctx, func() { closeFixed(conn) })
	defer stop()
	live := ClientSession{ClientProtocol, rand.Text(), binding.host, id.Node}
	events, err := NewClientEvents(live)
	if err != nil {
		return
	}
	if _, err = io.WriteString(conn, controlReady); err != nil || !writeClient(conn, live) ||
		!id.authenticate(conn, rw.Reader, live, r.secret, true) || !check(ctx) {
		return
	}
	link := &clientLink{
		session: live,
		check:   check,
		conn:    conn,
		cancel:  cancel,
		done:    ctx.Done(),
		calls:   make(chan clientPacket),
		replies: make(chan clientPacket),
		events:  events,
		notify:  make(chan struct{}, 1),
	}
	var readySession ClientSession
	if !readClient(rw.Reader, &readySession) || readySession != live || !check(ctx) || !hub.publish(link, id, order) {
		return
	}
	defer hub.remove(link)
	go link.notifications(ctx, hub.exchange)
	link.run(ctx, rw.Reader)
}

// A slower handshake cannot displace a newer authenticated connection.
// Preserve device pins and ordering even when the newest socket closes.
func (hub *clientHub) publish(link *clientLink, id clientIdentity, order uint64) bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	host := link.session.Host
	if pin, ok := hub.pins[host]; ok && pin != id || order <= hub.latest[host] {
		return false
	}
	if old := hub.links[host]; old != nil {
		old.cancel()
	}
	hub.links[host], hub.pins[host], hub.latest[host] = link, id, order
	return true
}

func (hub *clientHub) remove(link *clientLink) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.links[link.session.Host] == link {
		delete(hub.links, link.session.Host)
	}
}

func (link *clientLink) notifications(ctx context.Context, exchange *ClientExchange) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-link.notify:
			if exchange.Connected(link.session) != nil {
				return
			}
		}
	}
}

func (link *clientLink) run(ctx context.Context, reader *bufio.Reader) {
	incoming := clientPackets(ctx, reader, link.cancel)
	link.notify <- struct{}{}
	var pending string
	send := link.calls
	for {
		select {
		case <-ctx.Done():
			return
		case packet := <-send:
			if !link.check(ctx) || !writeClient(link.conn, packet) {
				return
			}
			pending = packet.ID
			send = nil
		case packet := <-incoming:
			if !link.check(ctx) || packet.Ready != nil && *packet.Ready != link.session {
				return
			}
			if packet.Ready != nil {
				signalClient(link.notify)
				continue
			}
			if pending == "" || packet.ID != pending || !link.deliver(ctx, packet) {
				return
			}
			pending = ""
			send = link.calls
		}
	}
}

func writeClient(conn net.Conn, value any) bool {
	data, err := json.Marshal(value)
	if err != nil || len(data) >= fleettransport.MaxFrameBytes {
		return false
	}
	n, err := conn.Write(append(data, '\n'))
	return err == nil && n == len(data)+1
}

func readClient(reader *bufio.Reader, value any) bool {
	var data []byte
	for {
		part, more, err := reader.ReadLine()
		if err != nil || len(data)+len(part) >= fleettransport.MaxFrameBytes {
			return false
		}
		data = append(data, part...)
		if !more {
			return json.Unmarshal(data, value) == nil
		}
	}
}

func clientPackets(ctx context.Context, reader *bufio.Reader, cancel context.CancelFunc) <-chan clientPacket {
	packets := make(chan clientPacket)
	go func() {
		defer cancel()
		for {
			var packet clientPacket
			if !readClient(reader, &packet) {
				return
			}
			select {
			case packets <- packet:
			case <-ctx.Done():
				return
			}
		}
	}()
	return packets
}

// ClientOrigin belongs to one forwarder. The node service owns durable
// transitions, including atomic single-use redemption across restarts.
type ClientOrigin struct {
	local         *ClientObserver
	who           node.WhoIs
	address, host string
	dispatch      func(context.Context, ClientCommand) (ClientRecord, error)
	mu            sync.Mutex
	pin           clientIdentity
	active        *originSession
}

type originSession struct {
	local    *ClientObserver
	session  ClientSession
	observer *ClientObserver
	peers    sync.Map
	notify   chan struct{}
}

type originPeer struct {
	conn     net.Conn
	peer     fleet.ClientProcess
	done     <-chan struct{}
	reading  ClientReading
	reserved ClientAttempt
}

// ObserveClients connects the local observer over the existing outbound
// relay. Reconnect only the observation channel, never an Acquire or child.
func ObserveClients(cfg *ForwardConfig, host string, who node.WhoIs) (func(context.Context), error) {
	if cfg == nil || cfg.Observer == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	observer := cfg.Observer
	channel, err := OpenClientOrigin(
		cfg,
		host,
		who,
		func(ctx context.Context, cmd ClientCommand) (ClientRecord, error) {
			reply, dispatchErr := observer.Dispatch(ctx, cmd)
			return reply.Record, dispatchErr
		},
	)
	if err != nil {
		return nil, err
	}
	cfg.Origin.local = observer
	after := cfg.After
	if after == nil {
		after = time.After
	}
	return func(ctx context.Context) {
		wait := firstRedial
		for ctx.Err() == nil {
			conn, sessionErr := channel.Dial(ctx)
			if sessionErr == nil {
				sessionErr = channel.Serve(ctx, conn, observer)
			}
			if sessionErr != nil && ctx.Err() == nil && cfg.Logger != nil {
				cfg.Logger.WarnContext(ctx, "client observation disconnected", "error", sessionErr)
			}
			select {
			case <-ctx.Done():
				return
			case <-after(wait):
				wait = min(maxRedial, wait*redialGrowth)
			}
		}
	}, nil
}

// OpenClientOrigin installs the origin on cfg and returns the outbound
// channel for the node service's reconnect loop. Serve owns its connection.
func OpenClientOrigin(cfg *ForwardConfig, host string, who node.WhoIs,
	dispatch func(context.Context, ClientCommand) (ClientRecord, error)) (*ClientNodeChannel, error) {
	if cfg == nil || cfg.Origin != nil || cfg.Secret == "" || cfg.Address == "" || host == "" || who == nil ||
		dispatch == nil {
		return nil, fleet.ErrRulingsUnavailable
	}
	origin := &ClientOrigin{host: host, address: cfg.Address, who: who, dispatch: dispatch}
	dial, secret, address := cfg.Dial, cfg.Secret, cfg.Address
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	channel, err := NewClientNodeChannel(func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx, "tcp", address)
		if err != nil {
			return nil, fmt.Errorf("dial client control: %w", err)
		}
		return conn, nil
	}, func(ctx context.Context, conn net.Conn, observer *ClientObserver) error {
		return origin.serve(ctx, conn, observer, secret)
	})
	if err != nil {
		return nil, fmt.Errorf("open client origin: %w", err)
	}
	cfg.Origin = origin
	return channel, nil
}

func (origin *ClientOrigin) identity(ctx context.Context, conn net.Conn) clientIdentity {
	local := conn.LocalAddr().String()
	login, err := ownLogin(ctx, origin.who, local)
	if err != nil {
		return clientIdentity{}
	}
	return clientIdentity{login, clientDevice(ctx, origin.who, local, login, ""),
		clientDevice(ctx, origin.who, conn.RemoteAddr().String(), login, origin.address)}
}

func (origin *ClientOrigin) verify(ctx context.Context, conn net.Conn) bool {
	id := origin.identity(ctx, conn)
	if !id.valid() || ctx.Err() != nil {
		return false
	}
	origin.mu.Lock()
	defer origin.mu.Unlock()
	if !origin.pin.valid() {
		origin.pin = id
	}
	return origin.pin == id
}

func (origin *ClientOrigin) serve(
	parent context.Context,
	conn net.Conn,
	observer *ClientObserver,
	secret string,
) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer closeFixed(conn)
	stop := context.AfterFunc(ctx, func() { closeFixed(conn) })
	defer stop()
	if observer == nil || observer.Edges.Peer == nil || !origin.verify(ctx, conn) {
		return errFixed
	}
	reader := bufio.NewReader(conn)
	live := &originSession{local: origin.local, observer: observer, notify: make(chan struct{}, 1)}
	if !origin.negotiate(ctx, conn, reader, live, secret) {
		return errFixed
	}
	origin.mu.Lock()
	if origin.active != nil {
		origin.mu.Unlock()
		return errFixed
	}
	if origin.local != nil && origin.local.Activate(ctx, live.session) != nil {
		origin.mu.Unlock()
		return errFixed
	}
	origin.active = live
	origin.mu.Unlock()
	defer func() { origin.mu.Lock(); origin.active = nil; origin.mu.Unlock() }()
	if !writeClient(conn, live.session) {
		return errFixed
	}
	incoming := clientPackets(ctx, reader, cancel)
	return origin.process(ctx, conn, live, incoming)
}

func (origin *ClientOrigin) negotiate(
	ctx context.Context,
	conn net.Conn,
	reader *bufio.Reader,
	live *originSession,
	secret string,
) bool {
	req, err := http.NewRequestWithContext(ctx, fixedMethod, "http://"+origin.address+controlPath, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", controlUpgrade)

	buf := make([]byte, len(controlReady))
	if req.Write(conn) != nil {
		return false
	}
	if _, err = io.ReadFull(reader, buf); err != nil || string(buf) != controlReady {
		return false
	}

	if !readClient(reader, &live.session) || live.session.Host != origin.host || live.session.Generation == "" ||
		!origin.pin.authenticate(conn, reader, live.session, secret, false) || !origin.verify(ctx, conn) {
		return false
	}
	return true
}

func (origin *ClientOrigin) process(
	ctx context.Context,
	conn net.Conn,
	live *originSession,
	incoming <-chan clientPacket,
) error {
	for {
		select {
		case <-ctx.Done():
			return errFixed
		case <-live.notify:
			if !origin.verify(ctx, conn) || !writeClient(conn, clientPacket{Ready: &live.session}) {
				return errFixed
			}
		case packet := <-incoming:
			if packet.ID == "" || packet.Command == nil || !origin.verify(ctx, conn) {
				return errFixed
			}
			reply := live.execute(ctx, *packet.Command, origin.dispatch)
			if !origin.verify(ctx, conn) || !writeClient(conn, clientPacket{ID: packet.ID, Reply: reply}) {
				return errFixed
			}
		}
	}
}

// Notify schedules inspection after durable evidence changes. Reconnection
// itself schedules inspection if no controller is currently listening.
func (origin *ClientOrigin) Notify() {
	origin.mu.Lock()
	defer origin.mu.Unlock()
	if live := origin.active; live != nil {
		signalClient(live.notify)
	}
}

// Keep only the live local socket and kernel identity until the controller
// has verified the streamed body and consumed the assertion.
func (origin *ClientOrigin) remember(req *http.Request, nonce string, conn net.Conn, peer fleet.ClientProcess) bool {
	ctx := req.Context()
	origin.mu.Lock()
	live := origin.active
	origin.mu.Unlock()
	if live == nil {
		return false
	}
	peer.Host, peer.Incarnation = live.session.Host, live.session.Incarnation
	binding := &originPeer{conn: conn, peer: peer, done: ctx.Done()}
	if _, exists := live.peers.LoadOrStore(nonce, binding); exists {
		return false
	}
	context.AfterFunc(ctx, func() { live.peers.Delete(nonce) })
	return true
}

func (live *originSession) sample(ctx context.Context, cmd ClientCommand) (*originPeer, bool) {
	value, _ := live.peers.Load(cmd.Assertion.Connection)
	binding, ok := value.(*originPeer)
	if !ok || binding.peer != cmd.Assertion.Peer {
		return nil, false
	}
	select {
	case <-binding.done:
		return nil, false
	default:
	}
	peer, dir, config, err := live.observer.Edges.Peer(ctx, binding.conn)
	if live.local != nil {
		peer.Host, peer.Incarnation = live.session.Host, live.session.Incarnation
	}
	reading := ClientReading{
		Association: ClientAssociation{live.session, cmd.Assertion},
		Directory:   dir,
		Config:      config,
	}
	if err != nil || peer != binding.peer || !reading.Matches(reading.Association) {
		return nil, false
	}
	if cmd.Operation == ClientAssociate {
		if binding.reading != (ClientReading{}) {
			return nil, false
		}
		binding.reading = reading
	}
	if binding.reading != reading {
		return nil, false
	}
	return binding, true
}

func (live *originSession) execute(ctx context.Context, cmd ClientCommand,
	dispatch func(context.Context, ClientCommand) (ClientRecord, error)) *ClientReply {
	if cmd.Session != live.session || !cmd.Valid() {
		return nil
	}
	reply := &ClientReply{Session: live.session, Operation: cmd.Operation}
	var binding *originPeer
	if cmd.Assertion.ID != "" {
		var ok bool
		binding, ok = live.sample(ctx, cmd)
		if !ok {
			return nil
		}
		if cmd.Operation == ClientAssociate || cmd.Operation == ClientCurrent {
			return live.answerReading(ctx, cmd, binding, reply)
		}
		if !binding.authorizes(cmd) {
			return nil
		}
	}
	record, err := dispatch(ctx, cmd)
	reply.Record = record
	if err != nil || !cmd.accepts(*reply) {
		return nil
	}
	if cmd.Operation == ClientRegister {
		binding.reserved = cmd.Attempt
	}
	return reply
}

// answerReading answers an associate or current command from the sampled peer. When the local observer is attached it
// must still report the same reading, and otherwise the command gets no reply.
func (live *originSession) answerReading(
	ctx context.Context, cmd ClientCommand, binding *originPeer, reply *ClientReply,
) *ClientReply {
	if live.local != nil {
		current, err := live.local.Dispatch(ctx, cmd)
		if err != nil || current.Reading != binding.reading {
			return nil
		}
	}
	reply.Reading = binding.reading
	return reply
}

func (binding *originPeer) authorizes(cmd ClientCommand) bool {
	if binding.reading.Directory != cmd.Attempt.Lease.Directory {
		return false
	}
	switch cmd.Operation {
	case ClientRegister:
		return binding.reserved.Use.DecisionID == ""
	case ClientConfirm:
		return binding.reserved.Matches(cmd.Attempt)
	case ClientReclaim, ClientReoffer:
		return true
	default:
		return false
	}
}

func (r *Relay) clientCheck(binding *peerConn, id clientIdentity) func(context.Context) bool {
	return func(live context.Context) bool {
		current, err := r.admit(live, binding.Conn)
		return err == nil && current.host == binding.host && current.stable == binding.stable &&
			clientDevice(live, r.whoIs, binding.LocalAddr().String(), r.login, "") == id.Controller && live.Err() == nil
	}
}

func (link *clientLink) deliver(ctx context.Context, packet clientPacket) bool {
	select {
	case link.replies <- packet:
		return true
	case <-ctx.Done():
		return false
	}
}

func signalClient(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
