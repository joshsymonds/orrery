package hostrelay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

// preparedConfig is the Config that these tests prepare: an ephemeral loopback address, the agents of hosts.toml, and a
// WhoIs that names the relay's own address as its owner's device and no peer, so no connection is ever admitted.
func preparedConfig() Config {
	return Config{
		Address: "127.0.0.1:0",
		Hosts:   testAgents(),
		WhoIs:   &relayFixture{},
		Secret:  testSecret,
	}
}

// mustPrepare prepares preparedConfig, and aborts the relay when the test ends, which does nothing once it is handed off.
func mustPrepare(t *testing.T) *PreparedRelay {
	t.Helper()
	p, err := Prepare(t.Context(), preparedConfig())
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		t.Fatal("Prepare with hosts returned no relay")
	}
	t.Cleanup(func() {
		if err := p.Abort(); err != nil {
			t.Error(err)
		}
	})
	return p
}

// addressTaken reports whether addr has a listener, by trying to listen on it and closing the listener it gets.
func addressTaken(t *testing.T, addr string) bool {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	if err != nil {
		return true
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return false
}

// serveCall sends a request through the relay's handler, as Serve would after admitting its connection and checking its
// secret, and returns the status the relay answered with.
func serveCall(p *PreparedRelay) int {
	rec := httptest.NewRecorder()
	p.Relay().handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, callPath, nil))
	return rec.Code
}

// TestPrepareWithoutHostsOpensNothing checks that Prepare returns no relay and no error when cfg has no hosts, as Listen
// does.
func TestPrepareWithoutHostsOpensNothing(t *testing.T) {
	cfg := preparedConfig()
	cfg.Hosts = nil
	p, err := Prepare(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if p != nil {
		t.Fatal("Prepare with no hosts returned a relay")
	}
}

// TestPrepareBindsBeforeHandler checks that Prepare binds the relay's address before any handler is bound, so that the
// caller has a real bound address to name while it restores its state.
func TestPrepareBindsBeforeHandler(t *testing.T) {
	p := mustPrepare(t)
	addr := p.Relay().Addr().String()
	if !addressTaken(t, addr) {
		t.Fatalf("Prepare returned %s, but nothing holds that address", addr)
	}
}

// TestPrepareRefusesWithoutWhoIs checks that Prepare fails as Listen does when cfg has no WhoIs, and returns no relay.
func TestPrepareRefusesWithoutWhoIs(t *testing.T) {
	cfg := preparedConfig()
	cfg.WhoIs = nil
	p, err := Prepare(t.Context(), cfg)
	if err == nil {
		t.Fatal("Prepare succeeded without a WhoIs")
	}
	if p != nil {
		t.Fatal("Prepare failed but returned a relay")
	}
}

// TestPrepareRejectsHandler checks that Prepare refuses a cfg that names its own handler, since the handler is bound later
// and a handler given here would be dropped.
func TestPrepareRejectsHandler(t *testing.T) {
	cfg := preparedConfig()
	cfg.Handler = newSpy()
	if _, err := Prepare(t.Context(), cfg); err == nil {
		t.Fatal("Prepare accepted a handler")
	}
}

// TestPreparedRelayRefusesBeforeHandlerIsBound checks that a call that arrives before BindHandler is refused, and that
// the first handler bound then serves the calls that follow.
func TestPreparedRelayRefusesBeforeHandlerIsBound(t *testing.T) {
	p := mustPrepare(t)
	if code := serveCall(p); code != http.StatusServiceUnavailable {
		t.Fatalf("call before BindHandler answered %d, want %d", code, http.StatusServiceUnavailable)
	}
	spied := newSpy()
	if err := p.BindHandler(spied); err != nil {
		t.Fatal(err)
	}
	if code := serveCall(p); code != http.StatusNoContent {
		t.Fatalf("call after BindHandler answered %d, want %d", code, http.StatusNoContent)
	}
	if n := len(spied.seen); n != 1 {
		t.Fatalf("the bound handler saw %d calls, want 1", n)
	}
}

// TestPreparedRelayGuardsBinding checks that BindHandler refuses a nil handler without binding anything, and refuses a
// second handler once one is bound.
func TestPreparedRelayGuardsBinding(t *testing.T) {
	p := mustPrepare(t)
	if err := p.BindHandler(nil); err == nil {
		t.Fatal("BindHandler accepted a nil handler")
	}
	if code := serveCall(p); code != http.StatusServiceUnavailable {
		t.Fatalf("a refused BindHandler left a handler bound: call answered %d", code)
	}
	if err := p.BindHandler(newSpy()); err != nil {
		t.Fatal(err)
	}
	if err := p.BindHandler(newSpy()); err == nil {
		t.Fatal("BindHandler accepted a second handler")
	}
}

// TestPreparedRelayAbortFreesPort checks that Abort closes the listener of a relay that has no handler, so its address is
// free again, and that a second Abort does nothing and no later BindHandler succeeds.
func TestPreparedRelayAbortFreesPort(t *testing.T) {
	p := mustPrepare(t)
	addr := p.Relay().Addr().String()
	if err := p.Abort(); err != nil {
		t.Fatal(err)
	}
	if addressTaken(t, addr) {
		t.Fatalf("Abort left %s bound", addr)
	}
	if err := p.Abort(); err != nil {
		t.Fatalf("second Abort: %v", err)
	}
	if err := p.BindHandler(newSpy()); err == nil {
		t.Fatal("BindHandler succeeded after Abort")
	}
}

// TestPreparedRelayHandedOffSurvivesAbort checks that once BindHandler hands the relay off, Abort leaves its listener
// open, and the relay then serves and shuts down through its own Serve.
func TestPreparedRelayHandedOffSurvivesAbort(t *testing.T) {
	p := mustPrepare(t)
	addr := p.Relay().Addr().String()
	if err := p.BindHandler(newSpy()); err != nil {
		t.Fatal(err)
	}
	if err := p.Abort(); err != nil {
		t.Fatalf("Abort after handoff: %v", err)
	}
	if !addressTaken(t, addr) {
		t.Fatalf("Abort closed the handed-off relay's address %s", addr)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- p.Relay().Serve(ctx) }()
	cancel()
	if err := <-served; err != nil {
		t.Fatalf("Serve of the handed-off relay: %v", err)
	}
}

// journalWho answers every WhoIs with one node signed in as testLogin, so that Listen admits its own address and
// JournalEndpoint resolves the relay's address to the node that the test names.
type journalWho struct {
	node *tailcfg.Node
}

func (w journalWho) WhoIs(context.Context, string) (*apitype.WhoIsResponse, error) {
	return &apitype.WhoIsResponse{
		Node:        w.node,
		UserProfile: &tailcfg.UserProfile{LoginName: testLogin},
	}, nil
}

// TestPreparedRelayJournalEndpointVerifiesController checks that JournalEndpoint, called on a prepared relay before its
// Serve or BindHandler, names the controller only when WhoIs of the relay's own loopback address gives a node with a
// stable identity that matches the address. A missing identity or a node that names another address is refused.
func TestPreparedRelayJournalEndpointVerifiesController(t *testing.T) {
	const controller = "control"
	cases := []struct {
		name    string
		node    *tailcfg.Node
		wantErr bool
	}{
		{
			name: "verified identity matches the loopback address",
			node: &tailcfg.Node{StableID: "controller-stable", Name: "127.0.0.1."},
		},
		{
			name:    "missing stable identity is refused",
			node:    &tailcfg.Node{Name: "127.0.0.1."},
			wantErr: true,
		},
		{
			name: "node naming another address is refused",
			node: &tailcfg.Node{
				StableID:  "controller-stable",
				Name:      "other-box",
				Addresses: []netip.Prefix{netip.MustParsePrefix("100.64.0.9/32")},
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := preparedConfig()
			cfg.WhoIs = journalWho{node: tc.node}
			p, err := Prepare(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if p == nil {
				t.Fatal("Prepare with hosts returned no relay")
			}
			t.Cleanup(func() {
				if err := p.Abort(); err != nil {
					t.Error(err)
				}
			})
			endpoint, err := p.Relay().JournalEndpoint(t.Context(), controller)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("JournalEndpoint accepted %+v as %+v", tc.node, endpoint)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := InstallEndpoint{
				Name:      controller,
				Address:   p.Relay().Addr().String(),
				Principal: string(tc.node.StableID),
			}
			if endpoint != want {
				t.Fatalf("JournalEndpoint = %+v, want %+v", endpoint, want)
			}
		})
	}
}
