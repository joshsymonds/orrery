package node

import (
	"context"

	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
)

// WhoIs names the tailnet peer that a remote address belongs to. *local.Client from tailscale.com/client/local satisfies
// it, as its WhoIs method does.
type WhoIs interface {
	WhoIs(ctx context.Context, remoteAddr string) (*apitype.WhoIsResponse, error)
}

// Tailnet returns the WhoIs of this machine's tailscaled, through its local client. The relay asks it who each connection's
// peer is.
func Tailnet() WhoIs {
	return &local.Client{}
}
