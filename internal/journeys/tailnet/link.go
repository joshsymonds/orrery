package tailnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
)

// errLinkClosed refuses a partition or restore of a link that has stopped.
var errLinkClosed = errors.New("tailnet: the link is closed")

// Link carries one worker's TCP streams to the controller's relay. Each stream accepted at Address is dialed to the
// relay from the worker's loopback source, so the relay's WhoIs names the worker. Partition drops the streams it carries
// and withholds new ones, which end as soon as they are accepted and never reach the relay, until Restore.
type Link struct {
	listener *net.TCPListener
	source   netip.Addr
	relay    netip.AddrPort
	cancel   context.CancelFunc
	stopped  chan struct{}

	mu          sync.Mutex
	partitioned bool
	closed      bool
	streams     map[*stream]struct{}
	errs        []error
}

// stream is one connection the link carries: the worker's end, accepted at Address, and the relay's end, which is nil
// until the relay answers the dial.
type stream struct {
	client  *net.TCPConn
	relay   *net.TCPConn
	dropped bool
}

// Forward starts a link from sourceIP, a loopback IP without a port, to relayAddress, a loopback IP and port. It listens
// on an ephemeral port of sourceIP and runs until ctx ends or Close is called. It refuses any other source or relay
// before it opens a socket.
func Forward(ctx context.Context, sourceIP, relayAddress string) (*Link, error) {
	source, err := loopbackIP(sourceIP)
	if err != nil {
		return nil, err
	}
	relay, err := netip.ParseAddrPort(relayAddress)
	if err != nil {
		return nil, fmt.Errorf("tailnet: relay %q is not an IP address and port: %w", relayAddress, err)
	}
	if !relay.Addr().IsLoopback() || relay.Addr().Zone() != "" || relay.Port() == 0 {
		return nil, fmt.Errorf("tailnet: relay %s is not a loopback address with a port", relay)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", netip.AddrPortFrom(source, 0).String())
	if err != nil {
		return nil, fmt.Errorf("tailnet: listen for the link from %s: %w", source, err)
	}
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		return nil, errors.Join(fmt.Errorf("tailnet: the link's listener is %T, not TCP", listener), listener.Close())
	}
	linkCtx, cancel := context.WithCancel(ctx)
	l := &Link{
		listener: tcp,
		source:   source,
		relay:    relay,
		cancel:   cancel,
		stopped:  make(chan struct{}),
		streams:  make(map[*stream]struct{}),
	}
	var carriers sync.WaitGroup
	carriers.Go(func() { l.accept(linkCtx, &carriers) })
	go l.stopAt(linkCtx, &carriers)
	return l, nil
}

// Address returns the loopback address and port the link accepts the worker's streams on. It does not change while the
// link is partitioned or restored.
func (l *Link) Address() string {
	return l.listener.Addr().String()
}

// Partition drops every stream the link carries, at both ends, and withholds new ones until Restore. It returns once
// the dropped streams are closed.
func (l *Link) Partition() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return errLinkClosed
	}
	l.partitioned = true
	dropped := l.takeStreams()
	l.mu.Unlock()
	return closeStreams(dropped)
}

// Restore lets new streams through the link again. Streams dropped by Partition stay dropped: the worker relinks.
func (l *Link) Restore() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errLinkClosed
	}
	l.partitioned = false
	return nil
}

// Close stops the link, if its context has not already: it stops accepting, drops every stream and returns once each
// has ended. It reports every failure the link met and is safe to repeat.
func (l *Link) Close() error {
	l.cancel()
	<-l.stopped
	l.mu.Lock()
	defer l.mu.Unlock()
	return errors.Join(l.errs...)
}

// accept hands each accepted stream to a carrier until the link stops. An accept failure before then stops the link,
// and Close reports it.
func (l *Link) accept(ctx context.Context, carriers *sync.WaitGroup) {
	for {
		client, err := l.listener.AcceptTCP()
		if err != nil {
			if ctx.Err() == nil {
				l.fail(fmt.Errorf("tailnet: accept on %s: %w", l.Address(), err))
				l.cancel()
			}
			return
		}
		carriers.Go(func() { l.carry(ctx, client) })
	}
}

// stopAt stops the link once ctx ends: it closes the listener, drops every stream and waits for the accept loop and
// every carrier to return.
func (l *Link) stopAt(ctx context.Context, carriers *sync.WaitGroup) {
	<-ctx.Done()
	l.mu.Lock()
	l.closed = true
	dropped := l.takeStreams()
	l.mu.Unlock()
	var errs []error
	if err := l.listener.Close(); err != nil {
		errs = append(errs, fmt.Errorf("tailnet: close the link at %s: %w", l.Address(), err))
	}
	errs = append(errs, closeStreams(dropped))
	carriers.Wait()
	l.fail(errors.Join(errs...))
	close(l.stopped)
}

// carry carries client's stream to the relay, from the worker's source, until either side ends it or the link drops
// it. A withheld stream is closed at once. A relay that cannot be dialed ends the stream, as an unreachable peer would.
func (l *Link) carry(ctx context.Context, client *net.TCPConn) {
	s := &stream{client: client}
	if !l.admit(s) {
		l.fail(closeConn(client))
		return
	}
	dialer := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(l.source, 0))}
	conn, err := dialer.DialContext(ctx, "tcp", l.relay.String())
	if err != nil {
		l.drop(s)
		return
	}
	relay, ok := conn.(*net.TCPConn)
	if !ok {
		l.fail(errors.Join(fmt.Errorf("tailnet: the relay connection is %T, not TCP", conn), conn.Close()))
		l.drop(s)
		return
	}
	if !l.attach(s, relay) {
		l.fail(closeConn(relay))
		return
	}
	var pipes sync.WaitGroup
	pipes.Go(func() { l.pipe(s, relay, client) })
	pipes.Go(func() { l.pipe(s, client, relay) })
	pipes.Wait()
	l.drop(s)
}

// pipe copies src to dst. When src ends cleanly, dst's write side is closed so the peer sees the same end. A failed
// copy or half-close, a reset or a drop, ends the whole stream.
func (l *Link) pipe(s *stream, dst, src *net.TCPConn) {
	_, err := io.Copy(dst, src)
	if err == nil {
		err = dst.CloseWrite()
	}
	if err != nil {
		l.drop(s)
	}
}

// admit registers s as carried, unless the link withholds new streams.
func (l *Link) admit(s *stream) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.partitioned || l.closed {
		return false
	}
	l.streams[s] = struct{}{}
	return true
}

// attach gives s its relay end, unless the link dropped s while the relay was dialed.
func (l *Link) attach(s *stream, relay *net.TCPConn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s.dropped {
		return false
	}
	s.relay = relay
	return true
}

// drop closes both ends of s, unless it was already dropped.
func (l *Link) drop(s *stream) {
	l.mu.Lock()
	if s.dropped {
		l.mu.Unlock()
		return
	}
	s.dropped = true
	delete(l.streams, s)
	l.mu.Unlock()
	l.fail(closeStreams([]*stream{s}))
}

// takeStreams marks every carried stream dropped and returns them for closing. The caller holds l.mu.
func (l *Link) takeStreams() []*stream {
	dropped := make([]*stream, 0, len(l.streams))
	for s := range l.streams {
		s.dropped = true
		dropped = append(dropped, s)
	}
	clear(l.streams)
	return dropped
}

// fail records err, if any, for Close to report.
func (l *Link) fail(err error) {
	if err == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

// closeStreams closes both ends of each stream. A stream marked dropped no longer changes, so its ends are read
// without the lock.
func closeStreams(streams []*stream) error {
	var errs []error
	for _, s := range streams {
		errs = append(errs, closeConn(s.client))
		if s.relay != nil {
			errs = append(errs, closeConn(s.relay))
		}
	}
	return errors.Join(errs...)
}

// closeConn closes conn.
func closeConn(conn *net.TCPConn) error {
	if err := conn.Close(); err != nil {
		return fmt.Errorf("tailnet: close the stream with %s: %w", conn.RemoteAddr(), err)
	}
	return nil
}
