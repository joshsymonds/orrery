package hostrelay

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync"
	"testing"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/protocol"
)

const (
	testLogin  = "josh@example.com"
	otherLogin = "someone@example.com"
	callPath   = "/calls/ping"
	testSecret = "test-fleet-secret"
)

// testAgents are the agents of hosts.toml that the relay admits.
func testAgents() []hosts.Host {
	return []hosts.Host{
		{Name: "a", Address: "a.tail1234.ts.net:7443"},
		{Name: "b", Address: "b.tail1234.ts.net:7443"},
	}
}

// fakeWhoIs names each peer by its address, as tailscaled's WhoIs names a connection's peer. An address with no answer
// fails.
type fakeWhoIs struct {
	answers map[string]whoIsAnswer
}

type whoIsAnswer struct {
	release <-chan struct{}
	resp    *apitype.WhoIsResponse
	err     error
}

func (f fakeWhoIs) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	answer, ok := f.answers[addr]
	if !ok {
		return nil, errors.New("fake WhoIs: no peer at " + addr)
	}
	return answer.resp, answer.err
}

// ownAnswer is the WhoIs answer for the relay's own address: its own node, signed in as the owner.
func ownAnswer() whoIsAnswer {
	return peerAnswer(testLogin, &tailcfg.Node{ComputedName: "orreryd-box"})
}

// peerAnswer is the WhoIs answer for a peer whose node is peer, signed in as login.
func peerAnswer(login string, peer *tailcfg.Node) whoIsAnswer {
	return whoIsAnswer{resp: &apitype.WhoIsResponse{
		Node:        peer,
		UserProfile: &tailcfg.UserProfile{LoginName: login},
	}}
}

// call is one request that the spy handler recorded: its path, the Orrery-Host it carried, and the values of the fleet
// secret header it carried, which are none once the relay has deleted it.
type call struct {
	remote  string
	path    string
	host    string
	secrets []string
}

// spy is the handler that the relay serves admitted calls to. It records each request before it answers, so a client
// that has its answer finds the record in seen.
type spy struct {
	seen chan call
}

func newSpy() spy {
	return spy{seen: make(chan call, 16)}
}

func (s spy) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	s.seen <- call{
		remote:  req.RemoteAddr,
		path:    req.URL.Path,
		host:    req.Header.Get(protocol.HeaderHost),
		secrets: req.Header.Values(protocol.HeaderSecret),
	}
	w.WriteHeader(http.StatusNoContent)
}

// freeLoopbackAddr supplies an address for tests that expect no listener.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

type relayFixture struct {
	addr  string
	seen  chan call
	mu    sync.Mutex
	peers map[string]whoIsAnswer
}

func (f *relayFixture) WhoIs(_ context.Context, addr string) (*apitype.WhoIsResponse, error) {
	if f.peers == nil { // Listen looks up its own bound address before Serve starts.
		return ownAnswer().resp, nil
	}
	f.mu.Lock()
	answer, ok := f.peers[addr]
	delete(f.peers, addr)
	f.mu.Unlock()
	if !ok {
		return nil, errors.New("no pending connection from " + addr)
	}
	if answer.release != nil {
		<-answer.release
	}
	return answer.resp, answer.err
}

func startRelay(t *testing.T, agents []hosts.Host) *relayFixture {
	t.Helper()
	f := &relayFixture{}
	spied := newSpy()
	relay, err := Listen(t.Context(), Config{
		Address: "127.0.0.1:0",
		Hosts:   agents,
		WhoIs:   f,
		Handler: spied,
		Secret:  testSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.addr = relay.Addr().String()
	f.seen = spied.seen
	f.peers = make(map[string]whoIsAnswer)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return f
}

// Accept may run before DialContext returns. Hold off WhoIs until the kernel's
// choice of source address is registered for this connection.
func (f *relayFixture) dial(ctx context.Context, peer whoIsAnswer) (net.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", f.addr)
	if err != nil {
		return nil, err
	}
	f.peers[conn.LocalAddr().String()] = peer
	return conn, nil
}

func (f *relayFixture) client(t *testing.T, peer whoIsAnswer) *http.Client {
	t.Helper()
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return f.dial(ctx, peer)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

// callRequest returns a call to the relay at addr, which sends its own Orrery-Host and the test fleet secret.
func callRequest(t *testing.T, addr string) *http.Request {
	t.Helper()
	return callWithSecret(t, addr, testSecret)
}

// callWithSecret returns a call to the relay at addr, which sends its own Orrery-Host, and secret as its fleet secret
// when secret is not empty.
func callWithSecret(t *testing.T, addr, secret string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+callPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(protocol.HeaderHost, "spoofed")
	if secret != "" {
		req.Header.Set(protocol.HeaderSecret, secret)
	}
	return req
}

// expectAdmitted calls the relay at addr from client, and checks that the handler saw the call with Orrery-Host host,
// and that the client got the handler's answer.
func expectAdmitted(t *testing.T, client *http.Client, addr string, seen chan call, host string) {
	t.Helper()
	resp, err := client.Do(callRequest(t, addr))
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
	select {
	case got := <-seen:
		if got.path != callPath {
			t.Fatalf("handler saw path %q, want %q", got.path, callPath)
		}
		if got.host != host {
			t.Fatalf("handler saw Orrery-Host %q, want %q", got.host, host)
		}
	default:
		t.Fatal("handler did not see the admitted call")
	}
}

// expectRefused calls the relay at addr from client, and checks that the call fails and that the handler saw nothing.
func expectRefused(t *testing.T, client *http.Client, addr string, seen chan call) {
	t.Helper()
	resp, err := client.Do(callRequest(t, addr))
	if err == nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatalf("refused peer got status %d", resp.StatusCode)
	}
	select {
	case got := <-seen:
		t.Fatalf("handler saw a call from a refused peer: %+v", got)
	default:
	}
}

// expectNoListener checks that nothing listens on addr, by dialing it and expecting the dial to fail.
func expectNoListener(t *testing.T, addr string) {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), "tcp", addr)
	if err == nil {
		if closeErr := conn.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatalf("dialed %s, which should have no listener", addr)
	}
}

func TestRelayKernelPorts(t *testing.T) {
	f := startRelay(t, testAgents())
	peers := []string{"a", "b", "unlisted"}
	type result struct {
		name   string
		addr   netip.AddrPort
		status int
		err    error
	}
	ready := make(chan result, len(peers))
	release := make(chan struct{})
	done := make(chan result, len(peers))
	for _, name := range peers {
		// Keep even the refused connection open until all ports have been checked.
		peer := peerAnswer(testLogin, &tailcfg.Node{Name: name + ".tail1234.ts.net."})
		peer.release = release
		client := f.client(t, peer)
		req := callRequest(t, f.addr)
		go func() {
			r := result{name: name}
			connected := false
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
				addr, err := netip.ParseAddrPort(info.Conn.LocalAddr().String())
				if err != nil {
					t.Error(err)
				}
				r.addr = addr
				connected = true
				ready <- r
			}}
			resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
			r.err = err
			if err == nil {
				r.status = resp.StatusCode
				if err := resp.Body.Close(); err != nil {
					t.Error(err)
				}
			}
			if !connected {
				ready <- r
			}
			done <- r
		}()
	}

	ports := make(map[uint16]string)
	want := make(map[string]string)
	for range peers {
		r := <-ready
		port := r.addr.Port()
		if port == 0 || ports[port] != "" {
			t.Errorf("invalid or duplicate source port for %s: %v (%v)", r.name, r.addr, r.err)
		}
		ports[port] = r.name
		if r.name != "unlisted" {
			want[r.addr.String()] = r.name
		}
	}
	close(release)
	refused := 0
	for range peers {
		r := <-done
		if r.err != nil {
			refused++
			if r.name != "unlisted" {
				t.Errorf("%s: %v", r.name, r.err)
			}
			continue
		}
		if r.status != http.StatusNoContent || r.name == "unlisted" {
			t.Errorf("%s got status %d", r.name, r.status)
		}
	}
	for len(f.seen) > 0 {
		got := <-f.seen
		if host, ok := want[got.remote]; !ok || got.host != host {
			t.Errorf("handler saw %s as %q, want %q", got.remote, got.host, host)
		}
		delete(want, got.remote)
	}
	if len(want) != 0 {
		t.Errorf("missing calls from %v", want)
	}
	if refused != 1 {
		t.Errorf("got %d refusals, want 1", refused)
	}
	if !t.Failed() {
		t.Logf("distinct active source ports %v, refusal count %d", ports, refused)
	}
}

func TestRelayAuthServesHostsAgent(t *testing.T) {
	f := startRelay(t, testAgents())
	peer := peerAnswer(testLogin, &tailcfg.Node{
		Name:         "b.tail1234.ts.net.",
		ComputedName: "b",
	})
	expectAdmitted(t, f.client(t, peer), f.addr, f.seen, "b")
}

func TestRelayAuthRefusesUnlistedNode(t *testing.T) {
	f := startRelay(t, testAgents())
	peer := peerAnswer(testLogin, &tailcfg.Node{
		Name:         "c.tail1234.ts.net.",
		ComputedName: "c",
	})
	expectRefused(t, f.client(t, peer), f.addr, f.seen)
}

func TestRelayAuthRefusesOtherLogin(t *testing.T) {
	f := startRelay(t, testAgents())
	peer := peerAnswer(otherLogin, &tailcfg.Node{
		Name:         "b.tail1234.ts.net.",
		ComputedName: "b",
	})
	expectRefused(t, f.client(t, peer), f.addr, f.seen)
}

func TestRelayAuthRefusesFailedWhoIs(t *testing.T) {
	f := startRelay(t, testAgents())
	peer := whoIsAnswer{err: errors.New("tailscaled is not running")}
	expectRefused(t, f.client(t, peer), f.addr, f.seen)
}

func TestRelayAuthRefusesTaggedNode(t *testing.T) {
	f := startRelay(t, testAgents())
	peer := peerAnswer(testLogin, &tailcfg.Node{
		Name:         "b.tail1234.ts.net.",
		ComputedName: "b",
		Tags:         []string{"tag:server"},
	})
	expectRefused(t, f.client(t, peer), f.addr, f.seen)
}

// TestRelayAuthMatchesHostByNameOrAddress checks each rule by which a node matches an agent's address: its Name without
// the trailing dot, its ComputedName in any case, and an IP literal that one of its Addresses holds.
func TestRelayAuthMatchesHostByNameOrAddress(t *testing.T) {
	cases := []struct {
		name string
		peer tailcfg.Node
		host string // the host that the node is admitted as, or empty when it is refused
	}{
		{
			name: "Name with its trailing dot",
			peer: tailcfg.Node{Name: "a.tail1234.ts.net.", ComputedName: "other"},
			host: "a",
		},
		{
			name: "ComputedName in another case",
			peer: tailcfg.Node{Name: "other.tail1234.ts.net.", ComputedName: "B.TAIL1234.TS.NET"},
			host: "b",
		},
		{
			name: "IP literal that one of its Addresses holds",
			peer: tailcfg.Node{
				ComputedName: "other",
				Addresses:    []netip.Prefix{netip.MustParsePrefix("100.64.0.2/32")},
			},
			host: "c",
		},
		{
			name: "IP literal that none of its Addresses holds",
			peer: tailcfg.Node{
				ComputedName: "other",
				Addresses:    []netip.Prefix{netip.MustParsePrefix("100.64.0.9/32")},
			},
		},
	}
	agents := []hosts.Host{
		{Name: "a", Address: "a.tail1234.ts.net:7443"},
		{Name: "b", Address: "b.tail1234.ts.net:7443"},
		{Name: "c", Address: "100.64.0.2:7443"},
	}
	f := startRelay(t, agents)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := f.client(t, peerAnswer(testLogin, &tc.peer))
			if tc.host == "" {
				expectRefused(t, client, f.addr, f.seen)
				return
			}
			expectAdmitted(t, client, f.addr, f.seen, tc.host)
		})
	}
}

func TestRelayAuthNoHostsOpensNothing(t *testing.T) {
	addr := freeLoopbackAddr(t)
	relay, err := Listen(t.Context(), Config{
		Address: addr,
		WhoIs:   fakeWhoIs{},
		Handler: newSpy(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if relay != nil {
		t.Fatal("Listen with no hosts returned a relay")
	}
	expectNoListener(t, addr)
}

// TestRelayAuthRefusesOwnAddressWithoutLogin checks that Listen fails, and closes its listener, when WhoIs of the
// relay's own address does not name an untagged node with a login.
func TestRelayAuthRefusesOwnAddressWithoutLogin(t *testing.T) {
	cases := []struct {
		name   string
		answer whoIsAnswer
	}{
		{"WhoIs of its own address fails", whoIsAnswer{err: errors.New("tailscaled is not running")}},
		{"own address names no node", whoIsAnswer{resp: &apitype.WhoIsResponse{
			UserProfile: &tailcfg.UserProfile{LoginName: testLogin},
		}}},
		{"own address names no user profile", whoIsAnswer{resp: &apitype.WhoIsResponse{
			Node: &tailcfg.Node{ComputedName: "orreryd-box"},
		}}},
		{"own address names a tagged node", peerAnswer(testLogin, &tailcfg.Node{
			ComputedName: "orreryd-box",
			Tags:         []string{"tag:server"},
		})},
		{"own address names no login", peerAnswer("", &tailcfg.Node{ComputedName: "orreryd-box"})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := freeLoopbackAddr(t)
			whois := fakeWhoIs{answers: map[string]whoIsAnswer{addr: tc.answer}}
			relay, err := Listen(t.Context(), Config{
				Address: addr,
				Hosts:   testAgents(),
				WhoIs:   whois,
				Handler: newSpy(),
				Secret:  testSecret,
			})
			if err == nil {
				t.Fatal("Listen succeeded")
			}
			if relay != nil {
				t.Fatal("Listen failed but returned a relay")
			}
			expectNoListener(t, addr)
		})
	}
}

// TestRelayAuthNeedsWhoIsAndHandler checks that Listen fails, and opens no socket, when cfg has no WhoIs or no handler.
func TestRelayAuthNeedsWhoIsAndHandler(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"no WhoIs", Config{Hosts: testAgents(), Handler: newSpy(), Secret: testSecret}},
		{"no handler", Config{Hosts: testAgents(), WhoIs: fakeWhoIs{}, Secret: testSecret}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := freeLoopbackAddr(t)
			tc.cfg.Address = addr
			relay, err := Listen(t.Context(), tc.cfg)
			if err == nil {
				t.Fatal("Listen succeeded")
			}
			if relay != nil {
				t.Fatal("Listen failed but returned a relay")
			}
			expectNoListener(t, addr)
		})
	}
}
