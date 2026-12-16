package hostrelay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
)

// PreparedRelay is a Relay whose listener is bound before its handler is known. The caller needs the relay's bound
// address before it restores its state, and the handler that serves the admitted calls exists only after that restore.
// So the relay is bound first, and BindHandler hands it over once, with its handler. Until then a call that reaches the
// relay is refused, and nothing serves.
type PreparedRelay struct {
	relay *Relay
	fwd   *forwarder

	mu    sync.Mutex
	state preparedState
}

// preparedState is where a PreparedRelay stands: its listener is open and no handler is bound, a handler is bound and the
// relay belongs to the caller, or it was aborted and its listener is closed.
type preparedState int

const (
	unbound preparedState = iota
	handedOff
	aborted
)

// forwarder is the handler that a prepared relay's Config names. It serves each call with the handler that BindHandler
// stored, and refuses a call that arrives before one is stored.
type forwarder struct {
	target atomic.Pointer[http.Handler]
}

// ServeHTTP calls the bound handler, or answers unavailable when none is bound yet.
func (f *forwarder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	target := f.target.Load()
	if target == nil {
		http.Error(w, "hostrelay: the relay has no handler yet", http.StatusServiceUnavailable)
		return
	}
	(*target).ServeHTTP(w, req)
}

// Prepare binds cfg.Address as Listen does, with a forwarding handler in place of cfg.Handler, and returns the
// PreparedRelay that holds the bound relay until BindHandler hands it a handler or Abort frees its listener. cfg.Handler
// must be nil, since the handler is bound later. Prepare returns nil and no error when cfg.Hosts is empty, and otherwise
// fails as Listen does.
func Prepare(ctx context.Context, cfg Config) (*PreparedRelay, error) {
	if cfg.Handler != nil {
		return nil, errors.New(
			"hostrelay: Prepare binds the handler later with BindHandler, so cfg.Handler must be nil",
		)
	}
	fwd := &forwarder{}
	cfg.Handler = fwd
	relay, err := Listen(ctx, cfg)
	if err != nil || relay == nil {
		return nil, err
	}
	return &PreparedRelay{relay: relay, fwd: fwd}, nil
}

// Relay returns the bound relay, whose Addr is its listening address. Serve it only after BindHandler.
func (p *PreparedRelay) Relay() *Relay {
	return p.relay
}

// BindHandler binds h as the handler that serves the calls the relay admits, and hands the relay to the caller to serve.
// It is the single handoff: it fails when h is nil, when a handler is already bound, or when Abort has freed the
// listener. A failed call binds nothing. Once it succeeds, Abort no longer closes the listener.
func (p *PreparedRelay) BindHandler(h http.Handler) error {
	if h == nil {
		return errors.New("hostrelay: no handler to bind")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch p.state {
	case unbound:
		// The only state that accepts a handler; the cases below refuse one.
	case handedOff:
		return errors.New("hostrelay: a handler is already bound")
	case aborted:
		return errors.New("hostrelay: the relay was aborted, and its listener is closed")
	}
	p.fwd.target.Store(&h)
	p.state = handedOff
	return nil
}

// Abort closes the listener of a relay that was never handed off, which frees its address. After BindHandler it does
// nothing, since the caller serves and closes the relay it was handed. Abort is idempotent.
func (p *PreparedRelay) Abort() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != unbound {
		return nil
	}
	p.state = aborted
	if err := p.relay.listener.Close(); err != nil {
		return fmt.Errorf("hostrelay: abort: close the listener: %w", err)
	}
	return nil
}
