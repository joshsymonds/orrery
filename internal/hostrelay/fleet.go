package hostrelay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"

	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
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

// ProcessProof must come from a protected observer of the live socket.
// Socket is the actual local TCP connection observed, never a claimed address.
type ProcessProof struct {
	Socket  net.Conn
	Service fleetinstall.ServiceIdentity
	Stable  tailcfg.StableNodeID
	Peer    fleet.Authority
}

// FixedPeer pins the remote deployment independently of Verify.
type FixedPeer struct {
	Peer   fleet.Authority
	Stable tailcfg.StableNodeID
	Verify func(context.Context, net.Conn) (ProcessProof, error)
}

func (pin FixedPeer) valid(id fleetinstall.ServiceIdentity, controller bool) bool {
	return pin.Verify != nil && pin.Stable != "" && fleetinventory.Pinned(pin.Peer) &&
		pin.Peer.Controller == controller && pin.Peer.Worker != controller && pin.Peer.LaunchedClass == "" &&
		id.Principal != "" && id.Process != "" && id.Revision != ""
}

func (pin FixedPeer) verified(ctx context.Context, conn net.Conn, id fleetinstall.ServiceIdentity) bool {
	proof, err := pin.Verify(ctx, conn)
	return err == nil && proof.Socket == conn && proof.Service == id && proof.Stable == pin.Stable &&
		fleetinventory.SameBinding(proof.Peer, pin.Peer) && ctx.Err() == nil
}

type fixedHandlerFunc func(http.ResponseWriter, *http.Request, *peerConn)

// ServeExchanges registers one configured worker for the service lifetime.
func (r *Relay) ServeExchanges(pin FixedPeer) fleetinstall.ServeExchanges {
	pin.Peer = pin.Peer.Snapshot()
	return func(ctx context.Context, id fleetinstall.ServiceIdentity, serve func(context.Context, fleettransport.EvidenceStream) error) error {
		if !pin.valid(id, false) || serve == nil {
			return errFixed
		}
		handle := r.ownerHandler(pin, id, serve, func(f func()) func() bool {
			if ctx.Err() != nil {
				f()
				return func() bool { return false }
			}
			return context.AfterFunc(ctx, f)
		})
		if _, loaded := r.fixed.LoadOrStore(pin.Peer.Name, handle); loaded {
			return errFixed
		}
		defer r.fixed.Delete(pin.Peer.Name)
		<-ctx.Done()
		return nil
	}
}

func (r *Relay) ownerHandler(
	pin FixedPeer,
	id fleetinstall.ServiceIdentity,
	serve func(context.Context, fleettransport.EvidenceStream) error,
	onStop func(func()) func() bool,
) fixedHandlerFunc {
	return fixedHandlerFunc(func(w http.ResponseWriter, req *http.Request, peer *peerConn) {
		check := func(c context.Context) bool {
			current, err := r.admit(c, peer.Conn)
			return err == nil && current.host == pin.Peer.Name && current.stable == pin.Stable &&
				peer.stable == pin.Stable &&
				pin.verified(c, peer.Conn, id)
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
		stream := newFixedStream(lifetime, conn, rw.Reader, pin.Peer, check)
		stream.server = true
		end := stream.onStop(cancel)
		defer end()
		defer stream.abort()
		if _, err = io.WriteString(conn, fixedReady); err != nil {
			return
		}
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

func (r *Relay) fixedHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != fixedMethod && req.URL.Path != fixedPath {
			next.ServeHTTP(w, req)
			return
		}
		peer, ok := req.Context().Value(socketKey{}).(*peerConn)
		if !ok || req.Method != fixedMethod || req.URL.Path != fixedPath || req.Body != http.NoBody ||
			req.Header.Get("Upgrade") != "orrery-owner" ||
			(req.URL.RawQuery != "" && req.URL.RawQuery != "link") || req.Header.Values(protocol.HeaderSession) != nil ||
			req.Header.Values(protocol.HeaderHost) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		value, _ := r.fixed.Load(peer.host)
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
	pin.Peer = pin.Peer.Snapshot()
	return func(ctx context.Context, id fleetinstall.ServiceIdentity) (fleetinstall.ControllerLink, error) {
		if !pin.valid(id, true) || who == nil || cfg.Secret == "" {
			return nil, errFixed
		}
		open := pin.opener(cfg, who, id)
		control, err := open(ctx, "?link")
		if err != nil {
			return nil, err
		}
		return &fixedLink[fleettransport.EvidenceStream]{control, control.exchangeWith(open)}, nil
	}
}

type openFixed func(context.Context, string) (*fixedStream, error)

func (pin FixedPeer) opener(cfg ForwardConfig, who node.WhoIs, id fleetinstall.ServiceIdentity) openFixed {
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
		check := pin.controllerCheck(conn, who, cfg.Address, login, id)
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
		req.Header.Set(protocol.HeaderSecret, cfg.Secret)
		reader := bufio.NewReader(conn)
		if req.Write(conn) != nil || !ready(reader) || !check(liveCtx) {
			closeFixed(conn)
			return nil, errFixed
		}
		return newFixedStream(liveCtx, conn, reader, pin.Peer, check), nil
	}
}

func (pin FixedPeer) controllerCheck(
	conn net.Conn,
	who node.WhoIs,
	address, login string,
	id fleetinstall.ServiceIdentity,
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
			resp.Node.StableID == pin.Stable &&
			matches(resp.Node, address) &&
			pin.verified(live, conn, id)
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
	go func() {
		defer cancel()
		line, err := bufio.NewReader(io.LimitReader(reader, fleettransport.MaxFrameBytes)).ReadBytes('\n')
		if err != nil {
			return
		}
		stream.receive <- line
		// EOF, read failure and additional frames all end this exchange.
		if _, err = reader.ReadByte(); err == nil {
			stream.closed.Store(true)
		}
	}()
	return stream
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
