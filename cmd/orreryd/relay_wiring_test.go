package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// Synthetic values only. relayAgentName is the hosts.toml agent the relay admits, relayAgentFQDN is the node that agent
// is on the tailnet, and relayOwnerLogin is the login the controller and that node are both signed in as.
const (
	relayAgentName  = "b"
	relayAgentFQDN  = "synthetic-host-b.example"
	relayOwnerLogin = "synthetic-owner@example.com"
	// relayHostsFile names the controller as the --sessions --host seam does, since the activation refuses a hosts file
	// whose top-level name is not the controller's name.
	relayHostsFile = `name = "` + hostMigrationName + `"

[[hosts]]
name = "` + relayAgentName + `"
address = "` + relayAgentFQDN + `:7443"
`
)

// relaySecret is the fleet secret that the test relay admits calls by, and that the test client sends with each call.
const relaySecret = "synthetic-fleet-secret"

// secretOption makes a client send relaySecret as the fleet secret of each call, as an agent's forwarder does.
func secretOption() connect.ClientOption {
	return connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set(protocol.HeaderSecret, relaySecret)
			return next(ctx, req)
		}
	}))
}

// relaySecretFile writes relaySecret to a file that only its owner can read, which --fleet-secret names, and returns
// the file's path.
func relaySecretFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fleet-secret")
	if err := os.WriteFile(path, []byte(relaySecret), 0o600); err != nil {
		t.Fatalf("write the fleet secret file: %v", err)
	}
	return path
}

// relayWhoIs is the WhoIs seam of the relay. It names the relay's own address as the controller's node, and every other
// address as the peer node, and signs both in as relayOwnerLogin.
type relayWhoIs struct {
	own  atomic.Pointer[string]
	peer *tailcfg.Node
}

// WhoIs implements node.WhoIs.
func (w *relayWhoIs) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	peerNode := w.peer
	// Listen looks up the bound listener before it can accept any peers.
	w.own.CompareAndSwap(nil, &addr)
	if addr == *w.own.Load() {
		// The controller's own node: a distinct synthetic StableID, and the loopback address the relay listens on, so
		// the journal endpoint names it as the controller's principal.
		peerNode = &tailcfg.Node{
			ComputedName: "synthetic-controller",
			StableID:     "synthetic-controller-stable",
			Addresses:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		}
	}
	return &apitype.WhoIsResponse{
		Node:        peerNode,
		UserProfile: &tailcfg.UserProfile{LoginName: relayOwnerLogin},
	}, nil
}

// relayFreeAddr returns a loopback address that no socket holds, for the relay to listen on.
func relayFreeAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free loopback address: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("release the free loopback address: %v", err)
	}
	return addr
}

// relayHTTP returns an HTTP client that dials addr over TCP, as an agent's peer dials the relay.
func relayHTTP(t *testing.T, addr string) *http.Client {
	t.Helper()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "tcp", addr)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

func startTestRelay(t *testing.T) string {
	t.Helper()
	getenv, root := hostMigrationEnv(t, relayHostsFile)
	args := append(hostMigrationSessionArgs(t, filepath.Join(root, "orreryd.sock")),
		"--relay-listen", "127.0.0.1:0", "--fleet-secret", relaySecretFile(t))
	opts, err := parseFlags(args, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	who := &relayWhoIs{peer: &tailcfg.Node{Name: relayAgentFQDN + ".", StableID: "synthetic-host-b-stable"}}
	opts.relayWhoIs = who
	opts.fleetRuntime = syntheticFleetRuntime(t)
	startHostMigrationServe(t, getenv, opts)
	addr := who.own.Load()
	if addr == nil {
		t.Fatal("relay ready without a listener WhoIs lookup")
	}
	return *addr
}

// TestRelayAuthOrrerydServesListedAgent checks that a --sessions orreryd with --relay-listen and a hosts file that
// lists agent b answers a Connect call through the relay address, from a peer that WhoIs names as b, signed in as the
// owner.
func TestRelayAuthOrrerydServesListedAgent(t *testing.T) {
	relayAddr := startTestRelay(t)

	client := enginev1connect.NewEpicsClient(relayHTTP(t, relayAddr), "http://epics.invalid",
		secretOption())
	if _, err := client.ListEpics(t.Context(), connect.NewRequest(&v1.ListEpicsRequest{})); err != nil {
		t.Fatalf("ListEpics through the relay at %s: %v", relayAddr, err)
	}
}

// TestRelayAuthOrrerydNoHostsFileOpensNothing checks that a --sessions orreryd with --relay-listen and no hosts file
// serves its sessions socket, and opens no relay: a dial of the relay address is refused.
func TestRelayAuthOrrerydNoHostsFileOpensNothing(t *testing.T) {
	getenv, root := hostMigrationEnv(t, "")
	relayAddr := reserveRelayAddr(t)
	socket := filepath.Join(root, "orreryd.sock")
	args := append(hostMigrationSessionArgs(t, socket), "--relay-listen", relayAddr)
	opts, err := parseFlags(args, getenv)
	if err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	startHostMigrationServe(t, getenv, opts)

	epics := storeRetryEpics(t, protocol.SessionSocketPath(socket))
	if _, err := epics.ListEpics(t.Context(), connect.NewRequest(&v1.ListEpicsRequest{})); err != nil {
		t.Fatalf("ListEpics on the sessions socket: %v", err)
	}
	checkRelayRefused(t, relayAddr)
}

// Hold a TCP port without listening so no other server can take the negative endpoint.
func reserveRelayAddr(t *testing.T) string {
	t.Helper()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := unix.Close(fd); err != nil {
			t.Errorf("close reserved socket: %v", err)
		}
	})
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	addr, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	v4, ok := addr.(*unix.SockaddrInet4)
	if !ok {
		t.Fatalf("unexpected reserved address type %T", addr)
	}
	return (&net.TCPAddr{IP: net.IP(v4.Addr[:]), Port: v4.Port}).String()
}

func checkRelayRefused(t *testing.T, relayAddr string) {
	t.Helper()
	conn, dialErr := (&net.Dialer{}).DialContext(t.Context(), "tcp", relayAddr)
	if dialErr == nil {
		if err := conn.Close(); err != nil {
			t.Errorf("close the connection to %s: %v", relayAddr, err)
		}
		t.Fatalf("dial of %s succeeded: expected connection refusal", relayAddr)
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) {
		t.Fatalf("dial of %s = %v, want connection refused", relayAddr, dialErr)
	}
}

func TestRelayBoundAddresses(t *testing.T) {
	reserved := reserveRelayAddr(t)
	first, second := startTestRelay(t), startTestRelay(t)
	if first == second {
		t.Fatalf("both relays reported %s", first)
	}
	for _, addr := range []string{first, second} {
		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatalf("dial live relay %s: %v", addr, err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("distinct concurrently live relay listeners %s and %s", first, second)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", reserved)
	if err == nil {
		if err := ln.Close(); err != nil {
			t.Errorf("close unexpected listener: %v", err)
		}
		t.Fatalf("reserved address %s was available", reserved)
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("listen on %s: %v, want address in use", reserved, err)
	}
	checkRelayRefused(t, reserved)
	t.Logf("reserved non-listening endpoint %s refused connection (ECONNREFUSED)", reserved)
}
