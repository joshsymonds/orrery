package hostrelay

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// ServeExchanges waits on Done once it has installed the handler.
type registrationContext struct {
	context.Context
	registered chan struct{}
	once       sync.Once
}

func (c *registrationContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.registered) })
	return c.Context.Done()
}

type fixedObservations struct {
	first                                    atomic.Pointer[net.TCPConn]
	revoke                                   atomic.Bool
	address                                  string
	changed, tagged, missing, wrong, rotated atomic.Bool
}

func (o *fixedObservations) WhoIs(_ context.Context, address string) (*apitype.WhoIsResponse, error) {
	peer := &tailcfg.Node{Name: "a.tail1234.ts.net", StableID: "worker"}
	if address == o.address || o.address == "" {
		peer = &tailcfg.Node{Name: "127.0.0.1", StableID: "controller"}
	}
	if o.changed.Load() {
		peer.StableID = "replacement"
	}
	if o.tagged.Load() {
		peer.Tags = []string{"tag:service"}
	}
	return peerAnswer(testLogin, peer).resp, nil
}

func (o *fixedObservations) pin(name string, stable tailcfg.StableNodeID, id fleetinstall.ServiceIdentity) FixedPeer {
	auth := fleet.Authority{
		Name:       name,
		Worker:     name == "a",
		Controller: name != "a",
		BootID:     "boot",
		Mapping:    "mapping",
		Machine:    &fleetv1.FleetMachine{MachineId: name, Incarnation: "fixed"},
	}
	return FixedPeer{Peer: auth, Stable: stable, Verify: func(_ context.Context, conn net.Conn) (ProcessProof, error) {
		if tcp, ok := conn.(*net.TCPConn); ok {
			o.first.CompareAndSwap(nil, tcp)
		}
		if o.missing.Load() {
			return ProcessProof{}, errFixed
		}
		proof := ProcessProof{Socket: conn, Peer: auth, Service: id, Stable: stable}
		if o.wrong.Load() {
			proof.Socket = &peerConn{Conn: conn}
		}
		if o.rotated.Load() {
			proof.Service.Revision = "new"
		}
		return proof, nil
	}}
}

const (
	fixedQuestion = "read\n"
	fixedAnswer   = "evidence\n"
)

func fixedRead(ctx context.Context, t *testing.T, link fleetinstall.ControllerLink) {
	t.Helper()
	stream, err := link.Exchange(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if peer, ok := stream.Peer(); !ok || peer.Name != "central" {
		t.Fatal("missing controller")
	}
	if _, err = io.WriteString(stream, fixedQuestion); err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(stream, fixedQuestion); err == nil {
		t.Fatal("second request")
	}
	data, err := io.ReadAll(stream)
	if err != nil || string(data) != fixedAnswer {
		t.Fatalf("answer %q: %v", data, err)
	}
	if err = stream.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := stream.Peer(); ok {
		t.Fatal("stale authority")
	}
}

func TestFleetR9_FixedExchange(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var server, client fixedObservations
	relay, err := Listen(ctx, Config{
		Address: "127.0.0.1:0",
		Hosts:   testAgents(),
		WhoIs:   &server,
		Secret:  testSecret,
		Handler: http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	server.address = relay.Addr().String()
	client.address = server.address
	workerID := fleetinstall.ServiceIdentity{Principal: "agent", Process: "owner", Revision: "1"}
	controllerID := fleetinstall.ServiceIdentity{Principal: "controller", Process: "journal", Revision: "2"}
	worker := server.pin("a", "worker", workerID)
	controller := client.pin("central", "controller", controllerID)
	cfg := ForwardConfig{Address: server.address, Secret: testSecret}
	open := OpenController(cfg, &client, controller)
	var accepted atomic.Int32
	var refused, reconnects int
	registration := &registrationContext{Context: ctx, registered: make(chan struct{})}
	stopped := make(chan error, 2)
	go func() { stopped <- relay.Serve(ctx) }()
	go func() {
		stopped <- relay.ServeExchanges(worker)(registration, workerID, func(_ context.Context, stream fleettransport.EvidenceStream) error {
			data, readErr := io.ReadAll(stream)
			if readErr != nil {
				return readErr
			}
			if peer, ok := stream.Peer(); !ok || peer.Name != "a" || string(data) != fixedQuestion {
				return errFixed
			}
			if server.revoke.Load() {
				server.rotated.Store(true)
			} else {
				accepted.Add(1)
			}
			if _, writeErr := io.WriteString(stream, fixedAnswer); writeErr != nil {
				return writeErr
			}
			return stream.Close()
		})
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if stopErr := <-stopped; stopErr != nil {
				t.Error(stopErr)
			}
		}
	})
	<-registration.registered
	link, err := open(ctx, controllerID)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("single-read", func(t *testing.T) { fixedRead(ctx, t, link) })
	for _, tc := range []struct {
		name string
		bad  *atomic.Bool
	}{
		{"missing-process-proof", &server.missing}, {"wrong-connection", &server.wrong},
		{"changed-peer", &server.changed}, {"tagged-peer", &server.tagged},
		{"controller-changed-peer", &client.changed}, {"controller-wrong-connection", &client.wrong},
		{"controller-rotated", &client.rotated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.bad.Store(true)
			defer tc.bad.Store(false)
			if _, openErr := open(ctx, controllerID); openErr == nil {
				t.Fatal("admitted invalid proof")
			}
			refused++
		})
	}
	t.Run("forwarded-session", func(t *testing.T) {
		var dialed atomic.Bool
		forward := cfg
		forward.Dial = func(dialCtx context.Context, network, address string) (net.Conn, error) {
			dialed.Store(true)
			conn, dialErr := (&net.Dialer{}).DialContext(dialCtx, network, address)
			if dialErr != nil {
				return nil, errFixed
			}
			return conn, nil
		}
		sock := startForwardWith(t, forward)
		fixedHTTP(t.Context(), t, unixClient(t, sock), server.address, fixedMethod, fixedPath, http.StatusForbidden)
		if dialed.Load() {
			t.Fatal("forwarded private method")
		}
		refused++
	})
	t.Run("forged-host", func(t *testing.T) {
		fixedHTTP(ctx, t, http.DefaultClient, server.address, fixedMethod, fixedPath, http.StatusForbidden)
		refused++
	})
	t.Run("wrong-secret", func(t *testing.T) {
		wrong := cfg
		wrong.Secret = "wrong"
		if _, openErr := OpenController(wrong, &client, controller)(ctx, controllerID); openErr == nil {
			t.Fatal("accepted wrong fleet secret")
		}
		refused++
	})
	t.Run("ordinary-traffic", func(t *testing.T) {
		pending, exchangeErr := link.Exchange(ctx)
		if exchangeErr != nil {
			t.Fatal(exchangeErr)
		}
		fixedHTTP(ctx, t, http.DefaultClient, server.address, http.MethodGet, callPath, http.StatusNoContent)
		if closeErr := pending.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		readCtx, stop := context.WithCancel(ctx)
		defer stop()
		stream, exchangeErr := link.Exchange(readCtx)
		if exchangeErr != nil {
			t.Fatal(exchangeErr)
		}
		done := make(chan error, 1)
		go func() { _, readErr := stream.Read(make([]byte, 1)); done <- readErr }()
		stop()
		if <-done == nil {
			t.Fatal("read survived cancellation")
		}
		if _, ok := stream.Peer(); ok {
			t.Fatal("cancelled stream authenticated")
		}
	})
	t.Run("changed-before-disclosure", func(t *testing.T) {
		stream, exchangeErr := link.Exchange(ctx)
		if exchangeErr != nil {
			t.Fatal(exchangeErr)
		}
		server.revoke.Store(true)
		defer server.revoke.Store(false)
		defer server.rotated.Store(false)
		if _, writeErr := io.WriteString(stream, fixedQuestion); writeErr != nil {
			t.Fatal(writeErr)
		}
		if data, readErr := io.ReadAll(stream); readErr == nil || len(data) != 0 || !server.rotated.Load() {
			t.Fatal("failed to fence changed proof")
		}
		refused++
	})
	t.Run("reconnect", func(t *testing.T) {
		server.rotated.Store(true)
		if _, exchangeErr := link.Exchange(ctx); exchangeErr == nil {
			t.Fatal("reused process proof")
		}
		refused++
		if closeErr := server.first.Load().Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		previous, ok := link.(*fixedLink[fleettransport.EvidenceStream])
		if !ok {
			t.Fatal("missing live link")
		}
		<-previous.control.done
		if _, authenticated := link.Peer(); authenticated {
			t.Fatal("disconnected link authenticated")
		}
		server.rotated.Store(false)
		fresh, openErr := open(ctx, controllerID)
		if openErr != nil {
			t.Fatal(openErr)
		}
		fixedRead(ctx, t, fresh)
		reconnects++
	})
	if accepted.Load() != 2 || refused != 12 || reconnects != 1 {
		t.Fatalf("unexpected counts %d %d %d", accepted.Load(), refused, reconnects)
	}
	t.Logf("checked accepted-read=%d refused-read=%d reconnect=%d", accepted.Load(), refused, reconnects)
}

func fixedHTTP(ctx context.Context, t *testing.T, client *http.Client, address, method, path string, status int) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(protocol.HeaderSecret, testSecret)
	req.Header.Set(protocol.HeaderHost, "a")
	req.Header.Set("Upgrade", "orrery-owner")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != status {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
