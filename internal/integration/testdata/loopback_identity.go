// Package node supplies a loopback-only identity provider in a disposable
// integration binary. It has no dependency on the user's tailnet.
package node

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

// fixtureName is the name of every loopback peer whose environment lacks ORRERY_TEST_HOST (peerEnv), which names it.
// Every node of a test runs on this machine, so the process that holds a connection is what tells two of them apart.
const (
	fixtureName = "fixture-node"
	peerEnv     = "ORRERY_TEST_HOST="
)

// WhoIs is the dependency used by the relay.
type WhoIs interface {
	WhoIs(context.Context, string) (*apitype.WhoIsResponse, error)
}

// LoopbackIdentity uses the relay listener and the client socket's owner in Proc to identify a peer.
type LoopbackIdentity struct {
	Proc     string
	listener netip.AddrPort
}

// Tailnet returns the test cluster's identity provider.
func Tailnet() WhoIs { return &LoopbackIdentity{Proc: "/proc"} }

func (f *LoopbackIdentity) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || !endpoint.Addr().IsLoopback() {
		return nil, errors.New("expected test loopback")
	}
	// hostrelay.Listen calls ownLogin once before Serve admits any peers on this provider.
	name := fixtureName
	if !f.listener.IsValid() {
		f.listener = endpoint
	} else {
		name, err = f.peerName(endpoint)
		if err != nil {
			return nil, err
		}
	}
	return &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{ComputedName: name},
		UserProfile: &tailcfg.UserProfile{LoginName: "integration@example.test"},
	}, nil
}

// Only a known socket owner with no host override gets the default name.
func (f *LoopbackIdentity) peerName(client netip.AddrPort) (string, error) {
	inode := socketInode(f.Proc, client, f.listener)
	if inode == "" {
		return "", errors.New("no unique established loopback socket")
	}
	var owner string
	fds, err := filepath.Glob(filepath.Join(f.Proc, "[0-9]*", "fd", "*"))
	if err != nil {
		return "", err
	}
	for _, fd := range fds {
		if target, err := os.Readlink(fd); err != nil || target != "socket:["+inode+"]" {
			continue
		}
		dir := filepath.Dir(filepath.Dir(fd))
		if owner != "" && owner != dir {
			return "", errors.New("multiple loopback socket owners")
		}
		owner = dir
	}
	if owner == "" {
		return "", errors.New("missing loopback socket owner")
	}
	env, err := os.ReadFile(filepath.Join(owner, "environ"))
	if err != nil {
		return "", err
	}
	for pair := range strings.SplitSeq(string(env), "\x00") {
		if name, ok := strings.CutPrefix(pair, peerEnv); ok && name != "" {
			return name, nil
		}
	}
	return fixtureName, nil
}

// socketInode matches the client side, including IPv4 clients using an IPv6 socket.
func socketInode(proc string, client, listener netip.AddrPort) string {
	var inode string
	for _, table := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile(filepath.Join(proc, "net", table))
		if err != nil {
			continue
		}
		local, remote := procEndpoint(client, table), procEndpoint(listener, table)
		for line := range strings.SplitSeq(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "01" || fields[1] != local || fields[2] != remote {
				continue
			}
			if n, err := strconv.ParseUint(fields[9], 10, 64); err != nil || n == 0 {
				continue
			}
			if inode != "" && inode != fields[9] {
				return ""
			}
			inode = fields[9]
		}
	}
	return inode
}

// Linux prints each 32-bit address word in native byte order and the port as a hex number.
func procEndpoint(endpoint netip.AddrPort, table string) string {
	ip := endpoint.Addr()
	if table == "tcp" && ip.Unmap().Is4() {
		v4 := ip.As4()
		return fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32(v4[:]), endpoint.Port())
	}
	v6 := ip.As16()
	var addr strings.Builder
	for i := 0; i < len(v6); i += 4 {
		fmt.Fprintf(&addr, "%08X", binary.NativeEndian.Uint32(v6[i:]))
	}
	return fmt.Sprintf("%s:%04X", addr.String(), endpoint.Port())
}
