// Package node supplies a loopback-only identity provider in a disposable
// integration binary. It has no dependency on the user's tailnet.
package node

import (
	"context"
	"errors"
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

type fixtureIdentity struct{}

// Tailnet returns the test cluster's identity provider.
func Tailnet() WhoIs { return fixtureIdentity{} }

func (fixtureIdentity) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	endpoint, err := netip.ParseAddrPort(addr)
	if err != nil || !endpoint.Addr().IsLoopback() {
		return nil, errors.New("expected test loopback")
	}
	return &apitype.WhoIsResponse{
		Node:        &tailcfg.Node{ComputedName: peerName(endpoint.Port())},
		UserProfile: &tailcfg.UserProfile{LoginName: "integration@example.test"},
	}, nil
}

// peerName names the node that holds the loopback connection from port: the name in its environment, or the fixture's.
func peerName(port uint16) string {
	inode := socketInode(port)
	if inode == "" {
		return fixtureName
	}
	fds, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, fd := range fds {
		if target, err := os.Readlink(fd); err != nil || target != "socket:["+inode+"]" {
			continue
		}
		env, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(fd)), "environ"))
		if err != nil {
			return fixtureName
		}
		for _, pair := range strings.Split(string(env), "\x00") {
			if name, ok := strings.CutPrefix(pair, peerEnv); ok && name != "" {
				return name
			}
		}
		return fixtureName
	}
	return fixtureName
}

// socketInode returns the inode of the local TCP socket on port, as /proc/net lists it, or "" when there is none.
func socketInode(port uint16) string {
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			// The local address reads as hex address:port, and the inode is the tenth field.
			at := strings.LastIndexByte(fields[1], ':')
			if at < 0 {
				continue
			}
			if local, err := strconv.ParseUint(fields[1][at+1:], 16, 16); err == nil && uint16(local) == port {
				return fields[9]
			}
		}
	}
	return ""
}
