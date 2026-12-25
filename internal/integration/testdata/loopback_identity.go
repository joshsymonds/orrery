// Package node supplies a loopback-only identity provider in a disposable
// integration binary. It has no dependency on the user's tailnet.
package node

import (
	"context"
	"errors"
	"net/netip"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

// WhoIs is the dependency used by the relay.
type WhoIs interface {
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
}

type fixtureIdentity struct{}

// Tailnet returns the test cluster's identity provider.
func Tailnet() WhoIs { return fixtureIdentity{} }

func (fixtureIdentity) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || !endpoint.Addr().IsLoopback() {
		return nil, errors.New("expected test loopback")
	}
	return &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{ComputedName: "fixture-node"},
		UserProfile: &tailcfg.UserProfile{LoginName: "integration@example.test"},
	}, nil
}
