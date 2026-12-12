package enginehost

import (
	"context"
	"net"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Only the controller socket stamps this key. Neither a relay nor request metadata establishes process provenance.
type publicPeerKey struct{}

func publicPeerContext(ctx context.Context, conn net.Conn) context.Context {
	if !hostexec.PublicServePeer(conn) {
		return ctx
	}
	return context.WithValue(ctx, publicPeerKey{}, true)
}
