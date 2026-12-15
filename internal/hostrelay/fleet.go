package hostrelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"

	"github.com/joshsymonds/orrery/internal/fleettransport"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	fixedMethod = "ORRERY"
	fixedPath   = "/private/fleet/owner"
	fixedReady  = "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: orrery-owner\r\n\r\n"
)

var errFixed = errors.New("hostrelay: unavailable private service")

type socketKey struct{}

// FixedPeer combines deployment expectations with a fresh private read.
// The socket and protocol proofs are established here, never by the caller.
type FixedPeer struct {
	Binding fleetinstall.FixedBinding
	Current func(context.Context) (fleetinstall.FixedBinding, error)
}

func (pin FixedPeer) snapshot() FixedPeer {
	pin.Binding.Worker = pin.Binding.Worker.Snapshot()
	pin.Binding.Controller = pin.Binding.Controller.Snapshot()
	return pin
}

func (pin FixedPeer) valid(ctx context.Context) bool {
	if pin.Current == nil || !pin.Binding.Valid() {
		return false
	}
	current, err := pin.Current(ctx)
	return err == nil && pin.Binding.Matches(current) && ctx.Err() == nil
}

func (pin FixedPeer) local(ctx context.Context, conn net.Conn, who node.WhoIs, login, principal string) bool {
	lookup, cancel := context.WithTimeout(ctx, whoIsTimeout)
	defer cancel()
	resp, err := who.WhoIs(lookup, conn.LocalAddr().String())
	return err == nil && resp != nil && resp.Node != nil && !resp.Node.IsTagged() &&
		string(resp.Node.StableID) == principal && resp.UserProfile != nil &&
		resp.UserProfile.LoginName == login && pin.valid(ctx)
}

// Each side supplies a fresh challenge. The transcript commits to both
// socket endpoints in worker-first order, the purpose and the deployment.
// Domain separation prevents reflecting a challenge response as its answer.
func (pin FixedPeer) authenticate(conn net.Conn, reader io.Reader, secret, purpose string, server bool) bool {
	worker, controller := conn.LocalAddr().String(), conn.RemoteAddr().String()
	if server {
		worker, controller = controller, worker
	}
	transcript, err := json.Marshal(
		[]any{"orrery/fixed/1", fleettransport.ProtocolVersion, protocol.FleetProtocolVersion,
			purpose, worker, controller, pin.Binding},
	)
	if err != nil {
		return false
	}
	return authenticateSocket(conn, reader, secret, transcript, server)
}

func authenticateSocket(conn net.Conn, reader io.Reader, secret string, transcript []byte, server bool) bool {
	var clientNonce, serverNonce [sha256.Size]byte
	proof := func(role string) []byte {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(transcript)
		mac.Write(clientNonce[:])
		mac.Write(serverNonce[:])
		mac.Write([]byte(role))
		return mac.Sum(nil)
	}
	send := func(buf []byte) bool { n, e := conn.Write(buf); return e == nil && n == len(buf) }
	receive := func(buf []byte) bool { _, e := io.ReadFull(reader, buf); return e == nil }
	verify := func(role string) bool {
		var got [sha256.Size]byte
		return receive(got[:]) && hmac.Equal(got[:], proof(role))
	}
	if server {
		rand.Read(serverNonce[:])
		return receive(clientNonce[:]) && send(serverNonce[:]) && send(proof("journal")) && verify("owner") &&
			send(proof("accepted"))
	}
	rand.Read(clientNonce[:])
	return send(clientNonce[:]) && receive(serverNonce[:]) && verify("journal") && send(proof("owner")) &&
		verify("accepted")
}

type fixedHandlerFunc func(http.ResponseWriter, *http.Request, *peerConn)

func registrationStop(ctx context.Context) func(func()) func() bool {
	return func(f func()) func() bool {
		if ctx.Err() != nil {
			f()
			return func() bool { return false }
		}
		return context.AfterFunc(ctx, f)
	}
}

// ServeExchanges registers one configured worker for the service lifetime.
func (r *Relay) ServeExchanges(pin FixedPeer) fleetinstall.ServeExchanges {
	pin = pin.snapshot()
	return func(ctx context.Context, id fleetinstall.ServiceIdentity, serve func(context.Context, fleettransport.EvidenceStream) error) error {
		if id != pin.Binding.Owner || !pin.valid(ctx) || serve == nil {
			return errFixed
		}
		handle := r.ownerHandler(pin, serve, registrationStop(ctx))
		if _, loaded := r.fixed.LoadOrStore(pin.Binding.Worker.Name, handle); loaded {
			return errFixed
		}
		defer r.fixed.Delete(pin.Binding.Worker.Name)
		<-ctx.Done()
		return nil
	}
}

func (r *Relay) ownerHandler(
	pin FixedPeer,
	serve func(context.Context, fleettransport.EvidenceStream) error,
	onStop func(func()) func() bool,
) fixedHandlerFunc {
	return fixedHandlerFunc(func(w http.ResponseWriter, req *http.Request, peer *peerConn) {
		check := func(c context.Context) bool {
			current, err := r.admit(c, peer.Conn)
			return err == nil && current.host == pin.Binding.Worker.Name &&
				string(current.stable) == pin.Binding.Owner.Principal &&
				peer.stable == current.stable &&
				pin.local(c, peer.Conn, r.whoIs, r.login, pin.Binding.Journal.Principal)
		}
		lifetime, cancel := context.WithCancel(req.Context())
		defer cancel()
		stop := onStop(cancel)
		defer stop()
		if !check(lifetime) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			r.logger.WarnContext(lifetime, "hostrelay: hijack private connection", "err", err)
			return
		}
		interrupt := context.AfterFunc(lifetime, func() { closeFixed(conn) })
		defer interrupt()
		if _, err = io.WriteString(
			conn,
			fixedReady,
		); err != nil || !pin.authenticate(conn, rw.Reader, r.secret, req.URL.RawQuery, true) ||
			!check(lifetime) {
			closeFixed(conn)
			return
		}
		if req.URL.RawQuery == servicePurpose {
			r.acceptWorker(lifetime, cancel, pin, conn, rw.Reader, check)
			return
		}
		stream := newFixedStream(lifetime, conn, rw.Reader, pin.Binding.Worker, check)
		stream.server = true
		end := stream.onStop(cancel)
		defer end()
		defer stream.abort()
		if req.URL.RawQuery == "link" {
			<-stream.done
			return
		}
		if err = serve(lifetime, stream); err != nil {
			r.logger.WarnContext(lifetime, "hostrelay: owner read", "err", err)
		} else if stream.replied.Load() {
			// Leave the socket live through the client's final Peer check.
			<-stream.done
		}
	})
}

func fixedPurpose(query string) bool {
	return query == "" || query == "link" || query == servicePurpose || query == installPurpose ||
		strings.HasPrefix(query, spotPurpose)
}

func (r *Relay) fixedHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != fixedMethod && req.URL.Path != fixedPath {
			next.ServeHTTP(w, req)
			return
		}
		peer, ok := req.Context().Value(socketKey{}).(*peerConn)
		if !ok || req.Method != fixedMethod || req.URL.Path != fixedPath || req.Body != http.NoBody ||
			req.Header.Get("Upgrade") != "orrery-owner" ||
			!fixedPurpose(req.URL.RawQuery) ||
			req.Header.Values(protocol.HeaderSession) != nil ||
			req.Header.Values(protocol.HeaderHost) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handlers := &r.fixed
		if req.URL.RawQuery == installPurpose {
			handlers = &r.install
		}
		var value any
		if strings.HasPrefix(req.URL.RawQuery, spotPurpose) {
			value, _ = r.install.LoadAndDelete(spotTicket{peer.host, req.URL.RawQuery})
		} else {
			value, _ = handlers.Load(peer.host)
		}
		handle, ok := value.(fixedHandlerFunc)
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handle(w, req, peer)
	})
}

// OpenController uses only the configured relay address and existing secret.
// A live control connection supplies Peer without dialing on owner samples.
func OpenController(cfg ForwardConfig, who node.WhoIs, pin FixedPeer) fleetinstall.OpenController {
	return openController(cfg, who, pin, nil)
}

func openController(
	cfg ForwardConfig,
	who node.WhoIs,
	pin FixedPeer,
	service *WorkerService,
) fleetinstall.OpenController {
	pin = pin.snapshot()
	return func(ctx context.Context, id fleetinstall.ServiceIdentity) (fleetinstall.ControllerLink, error) {
		if id != pin.Binding.Journal || !pin.valid(ctx) || who == nil || cfg.Secret == "" {
			return nil, errFixed
		}
		open := pin.opener(cfg, who, service)
		purpose := "?link"
		if service != nil {
			purpose = "?" + servicePurpose
		}
		control, err := open(ctx, purpose)
		if err != nil {
			return nil, err
		}
		return &fixedLink[fleettransport.EvidenceStream]{control, control.exchangeWith(open)}, nil
	}
}

type openFixed func(context.Context, string) (*fixedStream, error)

func (pin FixedPeer) opener(cfg ForwardConfig, who node.WhoIs, service *WorkerService) openFixed {
	dial := cfg.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	return func(liveCtx context.Context, suffix string) (*fixedStream, error) {
		conn, err := dial(liveCtx, "tcp", cfg.Address)
		if err != nil {
			return nil, fmt.Errorf("hostrelay: connect private service: %w", err)
		}
		stop := context.AfterFunc(liveCtx, func() { closeFixed(conn) })
		defer stop()
		login, err := ownLogin(liveCtx, who, conn.LocalAddr().String())
		check := pin.controllerCheck(conn, who, cfg.Address, login)
		if err != nil || !check(liveCtx) {
			closeFixed(conn)
			return nil, errFixed
		}
		req, err := http.NewRequestWithContext(liveCtx, fixedMethod, "http://"+cfg.Address+fixedPath+suffix, nil)
		if err != nil {
			closeFixed(conn)
			return nil, errFixed
		}
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "orrery-owner")

		reader := bufio.NewReader(conn)
		if req.Write(conn) != nil || !ready(reader) ||
			!pin.authenticate(conn, reader, cfg.Secret, req.URL.RawQuery, false) ||
			!check(liveCtx) {
			closeFixed(conn)
			return nil, errFixed
		}
		if service != nil && suffix != "" {
			control := fixedLifetime(liveCtx, conn, pin.Binding.Controller, check)
			go service.serve(liveCtx, control, reader)
			return control, nil
		}
		return newFixedStream(liveCtx, conn, reader, pin.Binding.Controller, check), nil
	}
}

func (pin FixedPeer) controllerCheck(
	conn net.Conn,
	who node.WhoIs,
	address, login string,
) func(context.Context) bool {
	return func(live context.Context) bool {
		local, lookupErr := ownLogin(live, who, conn.LocalAddr().String())
		if lookupErr != nil || local != login {
			return false
		}
		lookup, cancel := context.WithTimeout(live, whoIsTimeout)
		defer cancel()
		resp, lookupErr := who.WhoIs(lookup, conn.RemoteAddr().String())
		return lookupErr == nil && resp != nil && resp.Node != nil && !resp.Node.IsTagged() &&
			resp.UserProfile != nil &&
			resp.UserProfile.LoginName == login &&
			string(resp.Node.StableID) == pin.Binding.Journal.Principal &&
			matches(resp.Node, address) &&
			pin.local(live, conn, who, login, pin.Binding.Owner.Principal)
	}
}

func ready(reader io.Reader) bool {
	buf := make([]byte, len(fixedReady))
	_, err := io.ReadFull(reader, buf)
	return err == nil && string(buf) == fixedReady
}

// The link adapts the concrete stream opener to the installation's stream interface.
type fixedLink[T fleettransport.EvidenceStream] struct {
	control  *fixedStream
	exchange func(context.Context) (T, error)
}

func (l *fixedLink[T]) Peer() (fleet.Authority, bool) { return l.control.Peer() }

func (l *fixedLink[T]) Exchange(ctx context.Context) (T, error) { return l.exchange(ctx) }

func (s *fixedStream) exchangeWith(open openFixed) func(context.Context) (fleettransport.EvidenceStream, error) {
	return func(ctx context.Context) (fleettransport.EvidenceStream, error) {
		live, cancel := context.WithCancel(ctx)
		stop := s.onStop(cancel)
		if s.context().Err() != nil || s.closed.Load() || !s.check(live) {
			stop()
			if live.Err() == nil {
				s.abort()
			}
			cancel()
			return nil, errFixed
		}
		stream, err := open(live, "")
		if err != nil {
			stop()
			cancel()
			return nil, err
		}
		stream.onStop(func() { stop(); cancel() })
		return stream, nil
	}
}

type fixedStream struct {
	onStop  func(func()) func() bool
	context func() context.Context
	done    <-chan struct{}
	abort   func()
	peer    fleet.Authority
	check   func(context.Context) bool
	conn    net.Conn
	server  bool
	replied atomic.Bool
	closed  atomic.Bool
	sent    atomic.Bool
	receive chan []byte
	once    sync.Once
	frame   bytes.Reader
}

func closeFixed(conn net.Conn) {
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		slog.Default().Warn("hostrelay: close private connection", "err", err)
	}
}

// The evidence codec emits one newline-terminated JSON value per direction.
// Keep reading after it to observe a disconnect even while the owner is busy.
func newFixedStream(parent context.Context, conn net.Conn, reader *bufio.Reader, peer fleet.Authority,
	check func(context.Context) bool) *fixedStream {
	stream := fixedLifetime(parent, conn, peer, check)
	go stream.readFrame(reader)
	return stream
}

func fixedLifetime(
	parent context.Context,
	conn net.Conn,
	peer fleet.Authority,
	check func(context.Context) bool,
) *fixedStream {
	ctx, cancel := context.WithCancel(parent)
	context.AfterFunc(ctx, func() { closeFixed(conn) })
	stream := &fixedStream{
		onStop:  func(f func()) func() bool { return context.AfterFunc(ctx, f) },
		context: func() context.Context { return ctx },
		done:    ctx.Done(),
		abort:   cancel,
		peer:    peer,
		check:   check,
		conn:    conn,
		receive: make(chan []byte, 1),
	}
	return stream
}

func (s *fixedStream) readFrame(reader *bufio.Reader) {
	defer s.abort()
	line, err := bufio.NewReader(io.LimitReader(reader, fleettransport.MaxFrameBytes)).ReadBytes('\n')
	if err != nil {
		return
	}
	s.receive <- line
	// EOF, read failure and additional frames all end this exchange.
	if _, err = reader.ReadByte(); err == nil {
		s.closed.Store(true)
	}
}

func (s *fixedStream) Peer() (fleet.Authority, bool) {
	ctx := s.context()
	if s.closed.Load() || ctx.Err() != nil || !s.check(ctx) {
		s.abort()
		return fleet.Authority{}, false
	}
	return s.peer.Snapshot(), true
}

func (s *fixedStream) Read(buf []byte) (int, error) {
	s.once.Do(func() {
		select {
		case line := <-s.receive:
			s.frame.Reset(line)
		case <-s.done:
		}
	})
	if _, ok := s.Peer(); !ok {
		return 0, errFixed
	}
	n, err := s.frame.Read(buf)
	if errors.Is(err, io.EOF) {
		return n, io.EOF
	}
	if err != nil {
		return n, fmt.Errorf("hostrelay: read frame: %w", err)
	}
	return n, nil
}

func (s *fixedStream) Write(buf []byte) (int, error) {
	if s.sent.Swap(true) || len(buf) == 0 || len(buf) > fleettransport.MaxFrameBytes ||
		bytes.IndexByte(buf, '\n') != len(buf)-1 {
		return 0, errFixed
	}
	if _, ok := s.Peer(); !ok {
		return 0, errFixed
	}
	n, err := s.conn.Write(buf)
	if err != nil {
		s.abort()
		return n, fmt.Errorf("hostrelay: write private frame: %w", err)
	}
	s.replied.Store(true)
	return n, nil
}

func (s *fixedStream) Close() error {
	s.closed.Store(true)
	if !s.server || !s.replied.Load() {
		s.abort()
	}
	return nil
}
