package hostrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// firstRedial is the wait before the second dial of a controller that cannot be reached. Each later wait is redialGrowth
// times the one before, up to maxRedial, as rpcretry.Do spaces its calls. The waits space the dials and bound nothing:
// the request's own context is what ends them.
const (
	firstRedial  = 100 * time.Millisecond
	redialGrowth = 2
	maxRedial    = 5 * time.Second
)

// readAheadChunk is how many bytes of a client's body one read of a read-ahead asks for.
const readAheadChunk = 32 << 10

// goneKey is the context key under which a relayed request's context carries the channel that closes when the request
// ends, and bodyKey the one under which it carries the request's body, when it has one.
type (
	goneKey struct{}
	bodyKey struct{}
)

// relayed returns req as the forwarder sends it on: its body is an aheadBody over the client's, and its context holds
// that body and the context's own Done channel as values. The transport dials for a request under a context that keeps
// the request's values and does not end when the request does, so the dial finds there what tells it the request has
// ended, and ends its wait with it.
func relayed(req *http.Request) *http.Request {
	ctx := context.WithValue(req.Context(), goneKey{}, req.Context().Done())
	if req.Body == nil || req.Body == http.NoBody {
		return req.WithContext(ctx)
	}
	body := newAheadBody(req.Body)
	req = req.WithContext(context.WithValue(ctx, bodyKey{}, body))
	req.Body = body
	return req
}

// controllerDialer dials the controller for the forwarder's transport, and waits for a controller that cannot be
// reached. dial connects to the controller, after gives the wait between two dials, and logger is told of each outage.
type controllerDialer struct {
	dial   func(ctx context.Context, network, address string) (net.Conn, error)
	after  func(d time.Duration) <-chan time.Time
	logger *slog.Logger

	mu sync.Mutex
	// unreached is true from a dial that fails until the next dial that succeeds. That stretch is one outage, however
	// many requests dial in it, and it is logged once as it starts and once as it ends.
	unreached bool
}

// connect dials address for one request. After each dial that fails it waits and dials again, until a dial succeeds or
// the request ends. ctx is the transport's context for the dial, which carries what relayed set: the channel that
// closes when the request ends, and the request's body. The dial in flight and the wait after it end when ctx ends or
// the request does, and a request that waits has its body read ahead, so that its client's end is seen (see
// aheadBody). It returns the connection, or the last dial's error once the request has ended.
func (d *controllerDialer) connect(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if gone, ok := ctx.Value(goneKey{}).(<-chan struct{}); ok {
		go func() {
			select {
			case <-gone:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	wait := firstRedial
	for {
		conn, err := d.dial(ctx, network, address)
		if err == nil {
			d.reached(ctx, address)
			return conn, nil
		}
		err = fmt.Errorf("hostrelay: forward: dial the controller at %s: %w", address, err)
		if ctx.Err() != nil {
			return nil, err
		}
		d.notReached(ctx, address, err)
		if body, ok := ctx.Value(bodyKey{}).(*aheadBody); ok {
			body.readAhead()
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-d.after(wait):
		}
		wait = min(redialGrowth*wait, maxRedial)
	}
}

// notReached records a dial of address that failed with err, and logs it when it is the first of its outage.
func (d *controllerDialer) notReached(ctx context.Context, address string, err error) {
	d.mu.Lock()
	first := !d.unreached
	d.unreached = true
	d.mu.Unlock()
	if first {
		d.logger.WarnContext(ctx, "hostrelay: forward: the controller cannot be reached, and its requests wait for it",
			"address", address, "error", err)
	}
}

// reached records a dial of address that succeeded, and logs it when it ends an outage.
func (d *controllerDialer) reached(ctx context.Context, address string) {
	d.mu.Lock()
	ended := d.unreached
	d.unreached = false
	d.mu.Unlock()
	if ended {
		d.logger.InfoContext(ctx, "hostrelay: forward: the controller is reached again", "address", address)
	}
}

// aheadBody is the body of a relayed request, over the body its client sends. The transport reads a request's body
// only once it has a connection to the controller, and each Read then reads the client's body itself. While a request
// waits for a controller that cannot be reached, nothing reads its body, and an HTTP/1 server watches a connection for
// its client's end only once the request's body has been read to its end. A client that gave up during the wait would
// go unseen: its request's context would live on, and the request would be sent when the controller came back.
// readAhead therefore reads the client's body into memory during the wait, so the server sees the client go and ends
// the request's context. Read then gives what was read ahead, and waits for more while the client still sends.
type aheadBody struct {
	client io.ReadCloser

	mu sync.Mutex
	// direct is true once Read has read the client's body itself, and readAhead then starts nothing.
	direct bool
	// ahead is true once readAhead has started its reads, and each Read then takes from held.
	ahead bool
	// more is signaled when the read-ahead holds more bytes, when it ends, and when the body is closed.
	more *sync.Cond
	// held is what the read-ahead has read and Read has not yet given.
	held bytes.Buffer
	// ended is the error that ended the read-ahead: io.EOF at the end of the client's body.
	ended error
	// closed is true once Close was called.
	closed bool
}

// newAheadBody returns the aheadBody over client, the body a client sends.
func newAheadBody(client io.ReadCloser) *aheadBody {
	body := &aheadBody{client: client}
	body.more = sync.NewCond(&body.mu)
	return body
}

// Read reads the client's body. Without a read-ahead it reads the body itself. With one it gives what the read-ahead
// holds, waits while the read-ahead holds nothing and has not ended, and returns the error that ended the read-ahead
// once it has given everything. A read of a closed body fails with http.ErrBodyReadAfterClose, as a server's body does.
func (b *aheadBody) Read(buf []byte) (int, error) {
	b.mu.Lock()
	if !b.ahead {
		b.direct = true
		b.mu.Unlock()
		n, err := b.client.Read(buf)
		return n, bodyError(err)
	}
	defer b.mu.Unlock()
	for b.held.Len() == 0 && b.ended == nil && !b.closed {
		b.more.Wait()
	}
	switch {
	case b.closed:
		return 0, http.ErrBodyReadAfterClose
	case b.held.Len() > 0:
		return copy(buf, b.held.Next(len(buf))), nil
	default:
		return 0, b.ended
	}
}

// readAhead starts reading the client's body into memory, on a goroutine of its own, until the body ends or fails. It
// starts nothing when a read-ahead has started or Read has read the body itself.
func (b *aheadBody) readAhead() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.direct || b.ahead {
		return
	}
	b.ahead = true
	go func() {
		chunk := make([]byte, readAheadChunk)
		for {
			n, err := b.client.Read(chunk)
			b.mu.Lock()
			b.held.Write(chunk[:n])
			b.ended = bodyError(err)
			b.more.Broadcast()
			b.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
}

// Close closes the client's body, and ends a Read that waits on a read-ahead.
func (b *aheadBody) Close() error {
	b.mu.Lock()
	b.closed = true
	b.more.Broadcast()
	b.mu.Unlock()
	if err := b.client.Close(); err != nil {
		return fmt.Errorf("hostrelay: forward: close the request's body: %w", err)
	}
	return nil
}

// bodyError returns err as a Read of an aheadBody gives it: nil for nil, io.EOF itself at the end of the client's body,
// which a reader's callers compare by identity, and any other error wrapped.
func bodyError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, io.EOF):
		return io.EOF
	default:
		return fmt.Errorf("hostrelay: forward: read the request's body: %w", err)
	}
}
