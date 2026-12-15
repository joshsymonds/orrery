package hostrelay

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type exchangeFixture struct {
	enginev1connect.UnimplementedPoolsHandler
	dials    atomic.Int32
	changed  atomic.Bool
	cwd      atomic.Bool
	samples  atomic.Int32
	record   atomic.Pointer[ClientRecord]
	redeemed atomic.Bool
	cut      atomic.Bool
	ready    chan ClientSession
	seen     chan ClientAssertion
	x        *ClientExchange
	origin   *ClientOrigin
	channel  *ClientNodeChannel
	sock     string
	conn     net.Conn
	done     chan error
}

func (f *exchangeFixture) WhoIs(_ context.Context, address string) (*apitype.WhoIsResponse, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errFixed
	}
	peer := &tailcfg.Node{Name: "a.tail1234.ts.net", StableID: "worker"}
	if host == "127.0.0.1" {
		peer = &tailcfg.Node{Name: host, StableID: "controller"}
	} else if f.changed.Load() {
		peer.StableID = "replacement"
	}
	return peerAnswer(testLogin, peer).resp, nil
}

func (f *exchangeFixture) Acquire(
	ctx context.Context,
	req *connect.Request[v1.AcquireRequest],
	stream *connect.ServerStream[v1.AcquireResponse],
) error {
	a, err := ConsumeAssertion(BindClient(ctx, req.Msg, req.Header().Get("Orrery-After-Stop") == "1"))
	if err != nil {
		return errFixed
	}
	f.seen <- a
	if stream.Send(&v1.AcquireResponse{}) != nil {
		return errFixed
	}
	<-ctx.Done()
	return nil
}

func (f *exchangeFixture) Status(
	ctx context.Context,
	req *connect.Request[v1.PoolsStatusRequest],
) (*connect.Response[v1.PoolsStatusResponse], error) {
	if req.Header().Get("Orrery-Client-Terminal") != "grant" || req.Header().Get("Orrery-Client-Result") != "" {
		return nil, errFixed
	}
	record := f.record.Load()
	session, ok := f.x.Session("a")
	if record == nil || !ok {
		return nil, errFixed
	}
	reply, err := f.x.Call(ctx, ClientCommand{Operation: ClientRedeem, Session: session, Attempt: record.Attempt})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	res := connect.NewResponse(&v1.PoolsStatusResponse{})
	res.Header().Set("Orrery-Client-Settled", reply.Record.EventID)
	return res, nil
}

func (f *exchangeFixture) observe(_ context.Context, conn net.Conn) (fleet.ClientProcess, string, string, error) {
	pid := hostexec.LocalPeerPID(conn)
	start, _ := hostexec.LocalPeerProcess(pid)
	p, ok := (localPeer{conn, pid, start}).observe(MeasureMachine)
	if !ok {
		return p, "", "", errFixed
	}
	p.Host, p.Incarnation = "a", "worker"
	dir := "/src"
	if f.cwd.Load() {
		dir = "/other"
	}
	f.samples.Add(1)
	return p, dir, "/config", nil
}

func (f *exchangeFixture) dispatch(_ context.Context, c ClientCommand) (ClientRecord, error) {
	r := f.record.Load()
	if c.Operation == ClientRegister {
		r = &ClientRecord{Attempt: c.Attempt, State: ClientReserved}
		f.record.Store(r)
	}
	if r == nil || !r.Attempt.Matches(c.Attempt) {
		return ClientRecord{}, errFixed
	}
	record := *r
	switch c.Operation {
	case ClientConfirm:
		record.State = ClientStarted
		f.record.Store(&record)
	case ClientRedeem:
		if c.EventID != record.EventID || f.redeemed.Swap(true) {
			return ClientRecord{}, errFixed
		}
		if f.cut.Load() {
			closeFixed(f.conn)
		}
	case ClientAcknowledge:
		if c.EventID != record.EventID {
			return ClientRecord{}, errFixed
		}
		f.record.Store(nil)
	case ClientStop:
		record.State, record.EventID = ClientStopped, "stopped"
		f.record.Store(&record)
	case ClientRegister, ClientInspect, ClientReclaim, ClientReoffer:
	default:
		return ClientRecord{}, errFixed
	}
	return record, nil
}

func startExchange(t *testing.T) *exchangeFixture {
	t.Helper()
	f := &exchangeFixture{ready: make(chan ClientSession, 1), seen: make(chan ClientAssertion, 1)}
	_, handler := enginev1connect.NewPoolsHandler(f)
	relay, err := Listen(
		t.Context(),
		Config{Address: "127.0.0.1:0", Hosts: testAgents(), WhoIs: f, Secret: testSecret, Handler: handler},
	)
	if err != nil {
		t.Fatal(err)
	}
	f.x, err = relay.OpenClientExchange(func(s ClientSession) { f.ready <- s })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.2")}}
	cfg := ForwardConfig{
		Address: relay.Addr().String(),
		Secret:  testSecret,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			f.dials.Add(1)
			return dialer.DialContext(ctx, network, address)
		},
	}
	f.channel, err = OpenClientOrigin(&cfg, "a", f, f.dispatch)
	if err != nil {
		t.Fatal(err)
	}
	f.origin = cfg.Origin
	f.sock = startForwardWith(t, cfg)
	return f
}

func (f *exchangeFixture) connect(t *testing.T) ClientSession {
	t.Helper()
	ctx := t.Context()
	conn, err := f.channel.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.conn = conn
	done := make(chan error, 1)
	f.done = done
	go func() {
		done <- f.channel.Serve(ctx, conn, &ClientObserver{Edges: ClientObserverEdges{Peer: f.observe}})
		close(done)
	}()
	t.Cleanup(func() { closeFixed(conn); <-done })
	select {
	case s := <-f.ready:
		return s
	case err := <-done:
		t.Fatal(err)
		return ClientSession{}
	}
}

func (f *exchangeFixture) acquire(t *testing.T) ClientCommand {
	t.Helper()
	return f.admit(t, "", false)
}

func (f *exchangeFixture) admit(t *testing.T, grant string, afterStop bool) ClientCommand {
	t.Helper()
	client := enginev1connect.NewPoolsClient(unixClient(t, f.sock), "http://forward")
	req := connect.NewRequest(
		&v1.AcquireRequest{ClientPid: int32(os.Getpid()), Command: []string{"test"}, GrantId: grant},
	)
	if afterStop {
		req.Header().Set("Orrery-After-Stop", "1")
	}
	stream, err := client.Acquire(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stream.Close(); err != nil {
			t.Error(err)
		}
	})
	if !stream.Receive() {
		t.Fatal(stream.Err())
	}
	a := <-f.seen
	link, err := f.x.Association(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	return ClientCommand{Session: link.Session, Operation: ClientCurrent, Assertion: a}
}

func (f *exchangeFixture) started(t *testing.T, s ClientSession) ClientRecord {
	t.Helper()
	c := f.acquire(t)
	a := serviceAttempt(t, s)
	a.Lease.Process = c.Assertion.Peer
	a.Lease.Work = c.Assertion.Request.Work
	a.Use.Attempt.Machine.MachineId = a.Lease.Process.MachineID
	c.Attempt = a
	for _, op := range []ClientOperation{ClientRegister, ClientConfirm} {
		c.Operation = op
		if _, err := f.x.Call(t.Context(), c); err != nil {
			t.Fatal(op, err)
		}
	}
	r := *f.record.Load()
	r.Child = ClientChild{PID: 42, Start: 77, Group: 42}
	r.State = ClientLive
	f.record.Store(&r)
	return r
}

func (f *exchangeFixture) terminal(t *testing.T, s ClientSession) ClientCommand {
	t.Helper()
	r := f.started(t, s)
	r.State, r.EventID, r.ExitCode = ClientExited, "observed", 17
	f.record.Store(&r)
	f.origin.Notify()
	if <-f.ready != s {
		t.Fatal("wrong notification")
	}
	return ClientCommand{Session: s, Operation: ClientRedeem, Attempt: r.Attempt}
}

func TestFleetR9_ClientExchange(t *testing.T) {
	t.Run("reclaim-stop", testClientReclaimStop)
	t.Run("wrong-secret", testClientWrongSecret)
	t.Run("legacy-status", testLegacyStatus)
	t.Run("current", func(t *testing.T) {
		f := startExchange(t)
		f.connect(t)
		c := f.acquire(t)
		for range 2 {
			reply, err := f.x.Call(t.Context(), c)
			if err != nil || reply.Reading.Config != "/config" {
				t.Fatal(reply, err)
			}
		}
		if f.samples.Load() != 3 {
			t.Fatal("cached reading")
		}
		forged := c
		forged.Assertion.ID = "invented"
		if _, err := f.x.Call(t.Context(), forged); err == nil {
			t.Fatal("accepted invented assertion")
		}
		forged = c
		forged.Assertion.Request.Work = "changed"
		if _, err := f.x.Call(t.Context(), forged); err == nil {
			t.Fatal("accepted changed work")
		}
		f.cwd.Store(true)
		if _, err := f.x.Call(t.Context(), c); err == nil {
			t.Fatal("accepted changed directory")
		}
	})
	t.Run("terminal", func(t *testing.T) {
		f := startExchange(t)
		c := f.terminal(t, f.connect(t))
		reply, err := f.x.Call(t.Context(), c)
		if err != nil || reply.Record.ExitCode != 17 {
			t.Fatal(reply, err)
		}
		c.Operation, c.EventID = ClientAcknowledge, reply.Record.EventID
		if _, err = f.x.Call(t.Context(), c); err != nil || f.record.Load() != nil {
			t.Fatal("ack", err)
		}
	})
	t.Run("forged-hint", func(t *testing.T) {
		f := startExchange(t)
		s := f.connect(t)
		client := enginev1connect.NewPoolsClient(unixClient(t, f.sock), "http://forward")
		req := connect.NewRequest(&v1.PoolsStatusRequest{})
		req.Header().Set("Orrery-Client-Terminal", "grant")
		req.Header().Set("Orrery-Client-Result", "success")
		f.record.Store(&ClientRecord{Attempt: serviceAttempt(t, s), State: ClientLive})
		if _, err := client.Status(
			t.Context(),
			req,
		); connect.CodeOf(err) != connect.CodeFailedPrecondition ||
			f.redeemed.Load() {
			t.Fatal("trusted hint", err)
		}
		f.terminal(t, s)
		reply, err := client.Status(t.Context(), req)
		if err != nil || reply.Header().Get("Orrery-Client-Settled") != "observed" {
			t.Fatal("selector", err)
		}
	})
	t.Run("replay", func(t *testing.T) {
		f := startExchange(t)
		c := f.terminal(t, f.connect(t))
		if _, err := f.x.Call(t.Context(), c); err != nil {
			t.Fatal(err)
		}
		f.redeemed.Store(false)
		if _, err := f.x.Call(t.Context(), c); err == nil {
			t.Fatal("accepted duplicate event")
		}
	})
	t.Run("wrong-session", func(t *testing.T) {
		f := startExchange(t)
		c := f.terminal(t, f.connect(t))
		wrong := c
		wrong.Session.Generation = "other"
		if _, err := f.x.Call(t.Context(), wrong); err == nil {
			t.Fatal("wrong generation")
		}
		c.Attempt.Use.Attempt.AttemptID = "different"
		if _, err := f.x.Call(t.Context(), c); err == nil || f.redeemed.Load() {
			t.Fatal("wrong attempt")
		}
	})
	t.Run("changed-device", func(t *testing.T) {
		f := startExchange(t)
		f.connect(t)
		c := f.acquire(t)
		f.changed.Store(true)
		if _, err := f.x.Call(t.Context(), c); err == nil {
			t.Fatal("accepted changed device")
		}
	})
	t.Run("reconnect", func(t *testing.T) {
		f := startExchange(t)
		first := f.connect(t)
		c := f.acquire(t)
		closeFixed(f.conn)
		<-f.done
		next := f.connect(t)
		if next == first {
			t.Fatal("reused session")
		}
		c.Session = next
		if _, err := f.x.Call(t.Context(), c); err == nil {
			t.Fatal("reused old admission")
		}
		f.acquire(t)
	})
	t.Run("link-loss", func(t *testing.T) {
		f := startExchange(t)
		c := f.terminal(t, f.connect(t))
		f.cut.Store(true)
		if _, err := f.x.Call(t.Context(), c); err == nil || !f.redeemed.Load() {
			t.Fatal("expected lost reply")
		}
		<-f.done
		c.Session = f.connect(t)
		if _, err := f.x.Call(t.Context(), c); err == nil {
			t.Fatal("replayed after loss")
		}
		c.Operation = ClientInspect
		reply, err := f.x.Call(t.Context(), c)
		if err != nil || reply.Record.ExitCode != 17 {
			t.Fatal("lost retained observation", err)
		}
	})
	t.Run("private-forward", func(t *testing.T) {
		f := startExchange(t)
		client := unixClient(t, f.sock)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://forward"+controlPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil || resp.StatusCode != http.StatusForbidden || f.dials.Load() != 0 {
			t.Fatal(resp.Status, err)
		}
	})
}

func testClientReclaimStop(t *testing.T) {
	f := startExchange(t)
	s := f.connect(t)
	r := f.started(t, s)
	grant := r.Attempt.Use.Attempt.GrantID
	reclaim := f.admit(t, grant, false)
	reclaim.Attempt, reclaim.Operation = r.Attempt, ClientReclaim
	reply, err := f.x.Call(t.Context(), reclaim)
	if err != nil || reply.Record.Child != r.Child {
		t.Fatal("reclaim", err)
	}
	stop := ClientCommand{Session: s, Operation: ClientStop, Attempt: r.Attempt}
	if _, err = f.x.Call(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	reoffer := f.admit(t, grant, true)
	reoffer.Attempt, reoffer.Operation = r.Attempt, ClientReoffer
	reply, err = f.x.Call(t.Context(), reoffer)
	if err != nil || reply.Record.State != ClientStopped {
		t.Fatal("reoffer", err)
	}
}

func testClientWrongSecret(t *testing.T) {
	t.Helper()
	f := startExchange(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn, err := f.channel.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- f.origin.serve(ctx, conn, &ClientObserver{Edges: ClientObserverEdges{Peer: f.observe}}, "incorrect")
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("missing authentication failure")
		}
	case <-f.ready:
		cancel()
		<-done
		t.Fatal("published unauthenticated connection")
	}
}

func testLegacyStatus(t *testing.T) {
	const hint = "Orrery-Client-Terminal"
	check := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Values(hint) != nil {
			t.Error("terminal hint reached an unnegotiated service")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	endpoint := httptest.NewServer(check)
	defer endpoint.Close()
	sock := startForward(t, endpoint.Listener.Addr().String())
	url := "http://forward" + enginev1connect.PoolsStatusProcedure
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(hint, "grant")
	reply, err := unixClient(t, sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err = reply.Body.Close(); err != nil || reply.StatusCode != http.StatusNoContent {
		t.Fatal(reply.Status, err)
	}

	ctx := context.WithValue(t.Context(), socketKey{}, &peerConn{host: "a"})
	direct := httptest.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	direct.Header.Set(hint, "grant")
	recorder := httptest.NewRecorder()
	new(Relay).clientHandler(check).ServeHTTP(recorder, direct)
	if recorder.Code != http.StatusNoContent {
		t.Fatal(recorder.Code)
	}
}
