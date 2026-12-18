package tailnet_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"tailscale.com/client/local"

	"github.com/joshsymonds/orrery/internal/hostrelay"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/journeys/tailnet"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	// owner is the login every member of the private tailnet is signed in as.
	owner = "owner@example.invalid"
	// controllerIP, workerA and workerB are the loopback sources of the three members.
	controllerIP = "127.0.0.1"
	workerA      = "127.0.0.2"
	workerB      = "127.0.0.3"
	// hangGuard bounds each wait so a broken link fails the test instead of hanging it. It never elapses in a passing
	// run: every wait it guards ends on an event the test caused.
	hangGuard = time.Minute
)

// members is the membership every test serves: the controller and two workers.
func members() map[string]string {
	return map[string]string{controllerIP: "controller", workerA: "worker-a", workerB: "worker-b"}
}

// socketPath is a fresh LocalAPI socket path. The name is short so the path fits the unix socket address limit.
func socketPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "ts.sock")
}

// serve starts the LocalAPI substitute on sock for the test. It is closed at cleanup, after t.Context has ended.
func serve(t *testing.T, sock string) *tailnet.Server {
	t.Helper()
	srv, err := tailnet.Serve(t.Context(), sock, members())
	if err != nil {
		t.Fatalf("Serve(%s): %v", sock, err)
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Errorf("close the tailnet server: %v", err)
		}
	})
	return srv
}

// localClient is the production tailscale LocalAPI client, as node.Tailnet returns it, pointed at the test's socket.
func localClient(sock string) *local.Client {
	return &local.Client{Socket: sock, UseSocketOnly: true}
}

// forward opens a link from source to relay for the test's context. It is closed at cleanup.
func forward(t *testing.T, source, relay string) *tailnet.Link {
	t.Helper()
	link, err := tailnet.Forward(t.Context(), source, relay)
	if err != nil {
		t.Fatalf("Forward(%s, %s): %v", source, relay, err)
	}
	closeAtCleanup(t, link)
	return link
}

// closeAtCleanup closes link at cleanup. Close is safe after the link has stopped or been closed.
func closeAtCleanup(t *testing.T, link *tailnet.Link) {
	t.Helper()
	t.Cleanup(func() {
		if err := link.Close(); err != nil {
			t.Errorf("close the link at %s: %v", link.Address(), err)
		}
	})
}

// echoRelay is the synthetic far end of a link. It echoes each connection it accepts and records the source address
// the connection arrived from, in accept order.
type echoRelay struct {
	ln       net.Listener
	accepted chan *relayConn
	mu       sync.Mutex
	total    int
	done     sync.WaitGroup
}

// relayConn is one connection the echo relay accepted: its source and a channel closed once the connection ends.
type relayConn struct {
	source netip.Addr
	ended  chan struct{}
}

// startEcho starts an echo relay on a loopback port. At cleanup it stops accepting and waits for each connection to
// end, which the links' own cleanups cause.
func startEcho(t *testing.T) *echoRelay {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", controllerIP+":0")
	if err != nil {
		t.Fatalf("listen for the echo relay: %v", err)
	}
	r := &echoRelay{ln: ln, accepted: make(chan *relayConn, 16)}
	r.done.Add(1)
	go r.serve(t)
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Errorf("close the echo relay: %v", err)
		}
		ended := make(chan struct{})
		go func() {
			r.done.Wait()
			close(ended)
		}()
		waitClosed(t, ended, "the echo relay's connections ending")
	})
	return r
}

// serve accepts until the listener closes and echoes each connection until its peer ends it. A dropped peer may end
// the copy with a reset or a clean close; both are the drop the tests cause, so the copy's error is not a failure.
func (r *echoRelay) serve(t *testing.T) {
	t.Helper()
	defer r.done.Done()
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				t.Errorf("echo relay accept: %v", err)
			}
			return
		}
		rc := &relayConn{ended: make(chan struct{})}
		if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
			rc.source = tcp.AddrPort().Addr().Unmap()
		}
		r.mu.Lock()
		r.total++
		r.mu.Unlock()
		r.done.Add(1)
		go func() {
			defer r.done.Done()
			defer close(rc.ended)
			_, copyErr := io.Copy(conn, conn)
			if err := conn.Close(); err != nil {
				t.Errorf("close an echoed connection (copy ended with %v): %v", copyErr, err)
			}
		}()
		r.accepted <- rc
	}
}

// next returns the next connection the relay accepted.
func (r *echoRelay) next(t *testing.T) *relayConn {
	t.Helper()
	timer := time.NewTimer(hangGuard)
	defer timer.Stop()
	select {
	case rc := <-r.accepted:
		return rc
	case <-timer.C:
		t.Fatal("the echo relay accepted no connection")
		return nil
	}
}

// count returns how many connections the relay has accepted.
func (r *echoRelay) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.total
}

// waitClosed waits for ch to close and fails the test if the hang guard elapses first.
func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(hangGuard)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("%s never happened", what)
	}
}

// dial connects to addr for the test. The connection is closed at cleanup.
func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the connection to %s: %v", addr, err)
		}
	})
	guard(t, conn)
	return conn
}

// guard sets conn's hang guard deadline.
func guard(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetDeadline(time.Now().Add(hangGuard)); err != nil {
		t.Fatalf("set the hang guard: %v", err)
	}
}

// roundTrip sends msg on conn and requires the relay's echo of exactly msg.
func roundTrip(t *testing.T, conn net.Conn, msg string) {
	t.Helper()
	if _, err := io.WriteString(conn, msg); err != nil {
		t.Fatalf("write %q: %v", msg, err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read the echo of %q: %v", msg, err)
	}
	if string(got) != msg {
		t.Fatalf("echo = %q, want %q", got, msg)
	}
}

// requireDropped fails the test unless conn ends without carrying another byte. The guard's deadline is not a drop.
func requireDropped(t *testing.T, conn net.Conn) {
	t.Helper()
	buf := make([]byte, 1)
	n, err := conn.Read(buf)
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		t.Fatal("the connection was held open, not dropped")
	case err == nil:
		t.Fatalf("read %q from a connection that should be dropped", buf[:n])
	}
}

// requireWithheld fails the test unless a new connection to addr is refused, or ends before it carries a byte. A
// connection held open without an answer fails too: a withheld route must fail at once, so nothing on the other side
// waits out a real timeout.
func requireWithheld(t *testing.T, addr string) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		return
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the probe to %s: %v", addr, err)
		}
	}()
	guard(t, conn)
	if _, err := io.WriteString(conn, "probe"); err != nil {
		return
	}
	got := make([]byte, len("probe"))
	_, err = io.ReadFull(conn, got)
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		t.Fatalf("a new connection to %s was held open, not withheld", addr)
	case err == nil:
		t.Fatalf("a new connection to %s carried %q to the relay", addr, got)
	}
}

// TestServeAnswersWhoIsForEachMember asks the production LocalAPI client about each member's loopback source, with
// and without a port, and gets an untagged node of the owner named as the membership names it.
func TestServeAnswersWhoIsForEachMember(t *testing.T) {
	t.Parallel()
	sock := socketPath(t)
	serve(t, sock)
	lc := localClient(sock)

	for ip, name := range members() {
		for _, addr := range []string{ip + ":41234", ip} {
			resp, err := lc.WhoIs(t.Context(), addr)
			if err != nil {
				t.Fatalf("WhoIs(%s): %v", addr, err)
			}
			if resp.Node == nil || resp.UserProfile == nil {
				t.Fatalf("WhoIs(%s) = %+v, want a node and a user profile", addr, resp)
			}
			if resp.Node.ComputedName != name {
				t.Errorf("WhoIs(%s) node = %q, want %q", addr, resp.Node.ComputedName, name)
			}
			if resp.Node.IsTagged() {
				t.Errorf("WhoIs(%s) node is tagged %v, want an untagged device of the owner", addr, resp.Node.Tags)
			}
			if resp.UserProfile.LoginName != owner {
				t.Errorf("WhoIs(%s) login = %q, want %q", addr, resp.UserProfile.LoginName, owner)
			}
			want := netip.MustParseAddr(ip)
			found := false
			for _, prefix := range resp.Node.Addresses {
				found = found || prefix.Addr().Unmap() == want
			}
			if !found {
				t.Errorf("WhoIs(%s) addresses = %v, want %s among them", addr, resp.Node.Addresses, want)
			}
		}
	}
}

// TestServeRefusesUnknownPeers answers every address outside the membership as tailscaled answers an unknown peer.
func TestServeRefusesUnknownPeers(t *testing.T) {
	t.Parallel()
	sock := socketPath(t)
	serve(t, sock)
	lc := localClient(sock)

	for _, addr := range []string{"127.0.0.9:41234", "192.0.2.1:41234", "100.64.0.2:41234", "[::1]:41234"} {
		resp, err := lc.WhoIs(t.Context(), addr)
		if !errors.Is(err, local.ErrPeerNotFound) {
			t.Errorf("WhoIs(%s) = %+v, %v; want ErrPeerNotFound", addr, resp, err)
		}
	}
}

// TestServeRefusesMembershipOutsidePrivateLoopback refuses any membership that is not distinct names on loopback
// sources, and leaves no socket behind.
func TestServeRefusesMembershipOutsidePrivateLoopback(t *testing.T) {
	t.Parallel()
	for name, membership := range map[string]map[string]string{
		"empty":            {},
		"non-loopback":     {controllerIP: "controller", "192.0.2.1": "worker-a"},
		"not an address":   {controllerIP: "controller", "worker-a": "worker-a"},
		"address and port": {controllerIP: "controller", workerA + ":41234": "worker-a"},
		"unnamed member":   {controllerIP: "controller", workerA: ""},
		"repeated name":    {controllerIP: "controller", workerA: "worker-a", workerB: "worker-a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sock := socketPath(t)
			srv, err := tailnet.Serve(t.Context(), sock, membership)
			if err == nil {
				t.Errorf("Serve(%v) succeeded, want a refusal", membership)
				if closeErr := srv.Close(); closeErr != nil {
					t.Errorf("close the accepted server: %v", closeErr)
				}
			}
			if _, statErr := os.Stat(sock); !errors.Is(statErr, fs.ErrNotExist) {
				t.Errorf("socket after a refused Serve: stat = %v, want none", statErr)
			}
		})
	}
}

// TestCloseStopsTheLocalAPI closes the server, which removes its socket so nothing answers on it. The check dials the
// socket directly: the tailscale client retries a failed connect on the wall clock early in a process's life.
func TestCloseStopsTheLocalAPI(t *testing.T) {
	t.Parallel()
	sock := socketPath(t)
	srv := serve(t, sock)
	if _, err := localClient(sock).WhoIs(t.Context(), workerA); err != nil {
		t.Fatalf("WhoIs before Close: %v", err)
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if _, err := os.Stat(sock); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("socket after Close: stat = %v, want none", err)
	}
	if conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", sock); err == nil {
		t.Errorf("dial %s after Close succeeded", sock)
		if closeErr := conn.Close(); closeErr != nil {
			t.Errorf("close the unexpected connection: %v", closeErr)
		}
	}
}

// TestLinkCarriesAStreamFromItsSource forwards a real TCP stream both ways, arriving at the relay from the worker's own
// loopback source, through a loopback address of the link's own.
func TestLinkCarriesAStreamFromItsSource(t *testing.T) {
	t.Parallel()
	relay := startEcho(t)
	link := forward(t, workerA, relay.ln.Addr().String())

	addr, err := netip.ParseAddrPort(link.Address())
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatalf("Address() = %q (%v), want a loopback address with its own port", link.Address(), err)
	}
	conn := dial(t, link.Address())
	roundTrip(t, conn, "hello from worker-a")
	roundTrip(t, conn, "and again")

	if rc := relay.next(t); rc.source != netip.MustParseAddr(workerA) {
		t.Errorf("relay saw the stream from %s, want %s", rc.source, workerA)
	}
	if got := relay.count(); got != 1 {
		t.Errorf("relay accepted %d connections, want the one stream", got)
	}
}

// TestPartitionDropsAndWithholdsUntilRestore partitions one worker's link: its established stream drops at both ends
// and a new connection is withheld, while the other worker's link carries on. Restore lets the worker relink at the
// same address, and the relay never saw the withheld connection.
func TestPartitionDropsAndWithholdsUntilRestore(t *testing.T) {
	t.Parallel()
	relay := startEcho(t)
	a := forward(t, workerA, relay.ln.Addr().String())
	b := forward(t, workerB, relay.ln.Addr().String())
	address := a.Address()

	ca := dial(t, a.Address())
	roundTrip(t, ca, "a before")
	ra := relay.next(t)
	cb := dial(t, b.Address())
	roundTrip(t, cb, "b before")
	if rb := relay.next(t); ra.source != netip.MustParseAddr(workerA) || rb.source != netip.MustParseAddr(workerB) {
		t.Fatalf("relay saw the streams from %s and %s, want %s and %s", ra.source, rb.source, workerA, workerB)
	}

	if err := a.Partition(); err != nil {
		t.Fatalf("Partition: %v", err)
	}
	requireDropped(t, ca)
	waitClosed(t, ra.ended, "the relay's end of the partitioned stream closing")
	requireWithheld(t, address)
	roundTrip(t, cb, "b during")

	if err := a.Restore(); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if a.Address() != address {
		t.Fatalf("Address() after Restore = %q, want %q unchanged", a.Address(), address)
	}
	again := dial(t, address)
	roundTrip(t, again, "a after")
	if rc := relay.next(t); rc.source != netip.MustParseAddr(workerA) {
		t.Errorf("relay saw the relinked stream from %s, want %s", rc.source, workerA)
	}
	if got := relay.count(); got != 3 {
		t.Errorf("relay accepted %d connections, want 3: the withheld one must never reach it", got)
	}
}

// TestLinkStopsOnCancelAndClose ends a link by its context and by Close: either drops the established stream at both
// ends and accepts nothing new, and Close stays safe to repeat.
func TestLinkStopsOnCancelAndClose(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(context.CancelFunc, *tailnet.Link) error{
		"cancel": func(cancel context.CancelFunc, _ *tailnet.Link) error {
			cancel()
			return nil
		},
		"close": func(_ context.CancelFunc, link *tailnet.Link) error { return link.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			relay := startEcho(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			link, err := tailnet.Forward(ctx, workerA, relay.ln.Addr().String())
			if err != nil {
				t.Fatalf("Forward: %v", err)
			}
			closeAtCleanup(t, link)
			conn := dial(t, link.Address())
			roundTrip(t, conn, "before")
			rc := relay.next(t)

			if err := stop(cancel, link); err != nil {
				t.Fatalf("stop the link: %v", err)
			}

			requireDropped(t, conn)
			waitClosed(t, rc.ended, "the relay's end of the stopped link closing")
			if err := link.Close(); err != nil {
				t.Fatalf("Close after the link stopped: %v", err)
			}
			requireWithheld(t, link.Address())
			if got := relay.count(); got != 1 {
				t.Errorf("relay accepted %d connections, want only the one before the stop", got)
			}
		})
	}
}

// TestForwardRefusesRoutesOutsideLoopback refuses a source or relay that is not a loopback address literal, before any
// connection is made.
func TestForwardRefusesRoutesOutsideLoopback(t *testing.T) {
	t.Parallel()
	for name, route := range map[string][2]string{
		"non-loopback source": {"192.0.2.1", controllerIP + ":7000"},
		"named source":        {"worker-a", controllerIP + ":7000"},
		"source with port":    {workerA + ":41234", controllerIP + ":7000"},
		"non-loopback relay":  {workerA, "192.0.2.1:7000"},
		"named relay":         {workerA, "localhost:7000"},
		"relay without port":  {workerA, controllerIP},
	} {
		link, err := tailnet.Forward(t.Context(), route[0], route[1])
		if err == nil {
			t.Errorf("%s: Forward(%s, %s) succeeded, want a refusal", name, route[0], route[1])
			if closeErr := link.Close(); closeErr != nil {
				t.Errorf("%s: close the accepted link: %v", name, closeErr)
			}
		}
	}
}

// TestHostRelayAdmitsOnlyTheLinkedAgent runs the production host relay with the production LocalAPI client on the
// substitute. The relay names its own address as the owner's controller, admits worker-a through worker-a's link with
// its host header set from WhoIs, and refuses worker-b, a member of the owner that hosts.toml does not list.
func TestHostRelayAdmitsOnlyTheLinkedAgent(t *testing.T) {
	t.Parallel()
	const secret = "journey-fleet-secret"
	sock := socketPath(t)
	serve(t, sock)

	var mu sync.Mutex
	var seen []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Header.Get(protocol.HeaderHost)
		mu.Lock()
		seen = append(seen, host)
		mu.Unlock()
		if _, err := io.WriteString(w, host); err != nil {
			t.Errorf("answer the admitted call: %v", err)
		}
	})
	relay, err := hostrelay.Listen(t.Context(), hostrelay.Config{
		Address: controllerIP + ":0",
		Hosts:   []hosts.Host{{Name: "worker-a", Address: "worker-a:7000"}},
		WhoIs:   localClient(sock),
		Handler: handler,
		Secret:  secret,
	})
	if err != nil {
		t.Fatalf("hostrelay.Listen through the substitute: %v", err)
	}
	relayCtx, stopRelay := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(relayCtx) }()
	t.Cleanup(func() {
		stopRelay()
		if err := <-served; err != nil {
			t.Errorf("host relay: %v", err)
		}
	})

	call := func(source string) (string, error) {
		link := forward(t, source, relay.Addr().String())
		transport := &http.Transport{}
		t.Cleanup(transport.CloseIdleConnections)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+link.Address()+"/", nil)
		if err != nil {
			t.Fatalf("build the call from %s: %v", source, err)
		}
		req.Header.Set(protocol.HeaderSecret, secret)
		resp, err := (&http.Client{Transport: transport}).Do(req)
		if err != nil {
			return "", err
		}
		defer func() {
			if err := resp.Body.Close(); err != nil {
				t.Errorf("close the answer to %s: %v", source, err)
			}
		}()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read the answer to %s: %v", source, err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("call from %s = %s %q, want 200", source, resp.Status, body)
		}
		return string(body), nil
	}

	if host, err := call(workerA); err != nil || host != "worker-a" {
		t.Fatalf("call through worker-a's link = %q, %v; want admitted as worker-a", host, err)
	}
	if host, err := call(workerB); err == nil {
		t.Fatalf("call through worker-b's link was admitted as %q, want the connection refused", host)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "worker-a" {
		t.Errorf("handler saw hosts %v, want only worker-a", seen)
	}
}
