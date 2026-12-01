package fleetctl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Compile-time check that the Keeper is the fleethost.Keeper that a Host of a remote host works through.
var _ fleethost.Keeper = (*Keeper)(nil)

// unsupported is the error a stub method returns. It names the method and wraps errors.ErrUnsupported.
func unsupported(method string) error {
	return fmt.Errorf("fleetctl: %s: %w", method, errors.ErrUnsupported)
}

// CallHost queues work in host's inbox, waits for the host to answer it, and returns the Result the host gives it. It is
// a stub: it fails with an error that wraps errors.ErrUnsupported.
func (k *Keeper) CallHost(_ context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	return nil, unsupported("CallHost")
}

// Link queues work in host's inbox for a host-work kind that needs a connection: attach, gate_attach or gone. It returns
// the connection that the host dialed for the Work, and the Result the host gives the Work. It is a stub: it fails with
// an error that wraps errors.ErrUnsupported.
func (k *Keeper) Link(_ context.Context, _ string, _ *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	return nil, nil, unsupported("Link")
}

// LinkHandler returns the relay-side handler of LinkPath, which takes the holder link that a host dials for a Work. It
// is a stub: every request it serves is answered 501 Not Implemented, with an error that names it and wraps
// errors.ErrUnsupported.
func (k *Keeper) LinkHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, unsupported("LinkHandler").Error(), http.StatusNotImplemented)
	})
}
