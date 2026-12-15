package hostrelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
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

func (o *fixedObservations) pin(binding fleetinstall.FixedBinding) FixedPeer {
	return FixedPeer{Binding: binding, Current: func(context.Context) (fleetinstall.FixedBinding, error) {
		if o.missing.Load() {
			return fleetinstall.FixedBinding{}, errFixed
		}
		current := binding
		if o.rotated.Load() {
			current.Owner.Revision = "new"
		}
		return current, nil
	}}
}

// Report a different TCP port while retaining the same authorized device.
type differentSocket struct {
	net.Conn
	local bool
}

func (c differentSocket) LocalAddr() net.Addr {
	if c.local {
		return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	}
	return c.Conn.LocalAddr()
}

func (c differentSocket) RemoteAddr() net.Addr {
	if !c.local {
		return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	}
	return c.Conn.RemoteAddr()
}

func fixedAuthority(name string) fleet.Authority {
	return fleet.Authority{
		Name:       name,
		Worker:     name == "a",
		Controller: name != "a",
		BootID:     "boot",
		Mapping:    "mapping",
		Machine:    &fleetv1.FleetMachine{MachineId: name, Incarnation: "fixed"},
	}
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
	workerID := fleetinstall.ServiceIdentity{Principal: "worker", Protocol: fleetinstall.FixedOwner, Revision: "1"}
	controllerID := fleetinstall.ServiceIdentity{
		Principal: "controller",
		Protocol:  fleetinstall.FixedJournal,
		Revision:  "2",
	}
	binding := fleetinstall.FixedBinding{
		Worker:     fixedAuthority("a"),
		Controller: fixedAuthority("central"),
		Owner:      workerID,
		Journal:    controllerID,
	}
	worker, controller := server.pin(binding), client.pin(binding)
	cfg := ForwardConfig{
		Address: server.address,
		Secret:  testSecret,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if tcp, ok := conn.(*net.TCPConn); ok {
				client.first.CompareAndSwap(nil, tcp)
			}
			if err == nil && (client.wrong.Load() || server.wrong.Load()) {
				return differentSocket{conn, server.wrong.Load()}, nil
			}
			return conn, err
		},
	}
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
		{"missing-service-binding", &server.missing}, {"wrong-connection", &server.wrong},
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
			t.Fatal("reused service binding")
		}
		refused++
		if closeErr := client.first.Load().Close(); closeErr != nil {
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

func TestFleetR9_BuildStream(t *testing.T) {
	source, controller := net.Pipe()
	var archive bytes.Buffer
	owner := struct {
		io.Reader
		io.Writer
	}{bytes.NewBufferString("needack"), &archive}
	done := make(chan error, 1)
	go func() {
		err := bridgeExport(controller, owner)
		done <- errors.Join(err, controller.Close())
	}()
	transfer := func() error {
		builder := exportPipe{source}
		var reply [3]byte
		if _, err := io.ReadFull(builder, reply[:]); err != nil || string(reply[:]) != "nee" {
			return errFixed
		}
		var last [1]byte
		if _, err := io.ReadFull(builder, last[:]); err != nil || last[0] != 'd' {
			return errFixed
		}
		if _, err := builder.Write([]byte("archive")); err != nil {
			return errFixed
		}
		if _, err := io.ReadFull(builder, reply[:]); err != nil || string(reply[:]) != "ack" {
			return errFixed
		}
		if binary.Write(source, binary.BigEndian, int64(0)) != nil {
			return errFixed
		}
		return nil
	}
	if err := errors.Join(transfer(), source.Close(), <-done); err != nil || archive.String() != "archive" {
		t.Fatalf("export stream %q: %v", archive.String(), err)
	}
}
