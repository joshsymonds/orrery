package hostrelay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"tailscale.com/tailcfg"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// linkHost is the orrery name of the host the link tests work with: the agent that testAgents names as b.
const linkHost = "b"

// linkAnswer is what a Link answered with.
type linkAnswer struct {
	conn   net.Conn
	result *fleetv1.Result
	err    error
}

// linkTime is the time the link tests' Keeper reads.
func linkTime() time.Time {
	return time.Unix(1700005000, 0)
}

// newLinkKeeper returns a Keeper over a new store in a temporary directory, which the test closes when it ends. Its timers
// never fire, so a wait ends only by a signal the test sends.
func newLinkKeeper(t *testing.T) *fleetctl.Keeper {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "orrery.db"), storetest.NoSync())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return fleetctl.New(fleetctl.Config{
		Store: st,
		Now:   linkTime,
		After: func(time.Duration) <-chan time.Time {
			return make(chan time.Time)
		},
		Logger: slog.New(slog.DiscardHandler),
	})
}

// startLinkRelay serves a Relay on relayAddr, which admits the agent of linkHost at agentAddr and hands the calls it admits to
// handler, until the test ends. The test fails when Listen or Serve returns an error.
func startLinkRelay(t *testing.T, relayAddr, agentAddr string, handler http.Handler) {
	t.Helper()
	whois := fakeWhoIs{answers: map[string]whoIsAnswer{
		relayAddr: ownAnswer(),
		agentAddr: peerAnswer(testLogin, &tailcfg.Node{Name: "b.tail1234.ts.net.", ComputedName: linkHost}),
	}}
	relay, err := Listen(t.Context(), Config{
		Address: relayAddr,
		Hosts:   testAgents(),
		WhoIs:   whois,
		Handler: handler,
		Secret:  testSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- relay.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
}

// startLinkForward serves Forward on a unix socket in a temporary directory, relaying to relayAddr from agentAddr, so that the
// relay admits the forwarder as the agent of linkHost, until the test ends. It returns the socket's path.
func startLinkForward(t *testing.T, relayAddr, agentAddr string) string {
	t.Helper()
	local, err := net.ResolveTCPAddr("tcp", agentAddr)
	if err != nil {
		t.Fatal(err)
	}
	dialer := net.Dialer{LocalAddr: local}
	sock := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	forwarded := make(chan error, 1)
	go func() {
		forwarded <- Forward(ctx, ln, ForwardConfig{Address: relayAddr, Dial: dialer.DialContext, Secret: testSecret})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-forwarded; err != nil {
			t.Error(err)
		}
	})
	return sock
}

// openLinkTake runs a Take of linkHost in its own goroutine, and returns once it is open, as a Link that follows finds it.
// It queues a marker update that only an open Take sends, receives it through the Take, and settles it. It returns the
// channel of the Works the Take sends after the marker, and the Take's cancel and return value.
func openLinkTake(t *testing.T, keeper *fleetctl.Keeper) (<-chan *fleetv1.Work, context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	marker, queued, err := keeper.QueueUpdate(ctx, linkHost, "0000", []string{"install"}, nil)
	if err != nil || !queued {
		t.Fatalf("QueueUpdate marker: queued %v, err %v", queued, err)
	}
	works := make(chan *fleetv1.Work)
	done := make(chan error, 1)
	go func() {
		done <- keeper.Take(ctx, linkHost, func(resp *fleetv1.TakeResponse) error {
			select {
			case works <- resp.GetWork():
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	if got := <-works; got.GetId() != marker {
		t.Fatalf("first Work = %s, want the marker update %s", got.GetId(), marker)
	}
	settle := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: &fleetv1.Result{Id: marker, Ok: true}}}
	if _, err := keeper.Report(ctx, linkHost, settle); err != nil {
		t.Fatalf("Report marker: %v", err)
	}
	return works, cancel, done
}

// endLinkTake stops the Take that cancel stops, and reports an error unless the Take returned nil.
func endLinkTake(t *testing.T, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Errorf("Take returned %v, want nil", err)
	}
}

// attachWork returns the Work of an attach, without an id: a host-work Work that a Link queues.
func attachWork() *fleetv1.Work {
	return &fleetv1.Work{Kind: &fleetv1.Work_Attach{Attach: &fleetv1.Attach{Session: "s1"}}}
}

// dialLink dials the link at path through the forwarder at sock, as a host dials it, and returns the connection, the reader
// of the connection, and the response the relay answered with.
func dialLink(t *testing.T, sock, path string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	var dialer net.Dialer
	conn, err := dialer.DialContext(t.Context(), "unix", sock)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("close the dialed link: %v", err)
		}
	})
	request := "GET " + path + " HTTP/1.1\r\nHost: orrery\r\nConnection: Upgrade\r\nUpgrade: " + protocol.LinkUpgrade + "\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("write the link request: %v", err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read the link response: %v", err)
	}
	return conn, reader, resp
}

// TestLinkPairsHostDial checks that a link the host dials through Forward and the Relay reaches the Link that waits for it, and
// that the two carry bytes both ways: the host's upgrade and the Work's ok Result together give the Link its connection.
func TestLinkPairsHostDial(t *testing.T) {
	t.Parallel()
	keeper := newLinkKeeper(t)
	relayAddr := freeLoopbackAddr(t)
	agentAddr := freeLoopbackAddr(t)
	startLinkRelay(t, relayAddr, agentAddr, keeper.LinkHandler())
	sock := startLinkForward(t, relayAddr, agentAddr)
	works, cancelTake, takeDone := openLinkTake(t, keeper)
	t.Cleanup(func() { endLinkTake(t, cancelTake, takeDone) })

	answers := make(chan linkAnswer, 1)
	go func() {
		conn, result, err := keeper.Link(t.Context(), linkHost, attachWork())
		answers <- linkAnswer{conn: conn, result: result, err: err}
	}()
	sent := <-works
	if sent.GetAttach() == nil {
		t.Fatalf("sent %v, want the attach Work", sent)
	}
	id := sent.GetId()

	dialed, reader, resp := dialLink(t, sock, protocol.LinkPath+id)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("link status %d, want %d", resp.StatusCode, http.StatusSwitchingProtocols)
	}
	if got := resp.Header.Get("Upgrade"); got != protocol.LinkUpgrade {
		t.Fatalf("link Upgrade = %q, want %q", got, protocol.LinkUpgrade)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	ok := &fleetv1.Result{Id: id, Ok: true}
	if _, err := keeper.Report(t.Context(), linkHost, &fleetv1.ReportRequest{
		Body: &fleetv1.ReportRequest_Result{Result: ok},
	}); err != nil {
		t.Fatalf("Report: %v", err)
	}

	answer := <-answers
	if answer.err != nil {
		t.Fatalf("Link: %v", answer.err)
	}
	if !proto.Equal(answer.result, ok) {
		t.Fatalf("Link answered result %v, want %v", answer.result, ok)
	}
	t.Cleanup(func() {
		if err := answer.conn.Close(); err != nil {
			t.Errorf("close the linked connection: %v", err)
		}
	})

	if _, err := io.WriteString(dialed, "ping\n"); err != nil {
		t.Fatalf("host writes: %v", err)
	}
	linked := bufio.NewReader(answer.conn)
	if line, err := linked.ReadString('\n'); err != nil || line != "ping\n" {
		t.Fatalf("Link read %q, %v; want %q", line, err, "ping\n")
	}
	if _, err := io.WriteString(answer.conn, "pong\n"); err != nil {
		t.Fatalf("Link writes: %v", err)
	}
	if line, err := reader.ReadString('\n'); err != nil || line != "pong\n" {
		t.Fatalf("host read %q, %v; want %q", line, err, "pong\n")
	}
}

// TestLinkRefusesUnknownWork checks that the relay answers 404 to a host's dial of a link that no Link of the host waits for,
// and that the Link that does wait keeps waiting: the refusal names the id, not the host.
func TestLinkRefusesUnknownWork(t *testing.T) {
	t.Parallel()
	keeper := newLinkKeeper(t)
	relayAddr := freeLoopbackAddr(t)
	agentAddr := freeLoopbackAddr(t)
	startLinkRelay(t, relayAddr, agentAddr, keeper.LinkHandler())
	sock := startLinkForward(t, relayAddr, agentAddr)
	works, cancelTake, takeDone := openLinkTake(t, keeper)
	t.Cleanup(func() { endLinkTake(t, cancelTake, takeDone) })

	linkCtx, cancelLink := context.WithCancel(t.Context())
	answers := make(chan linkAnswer, 1)
	go func() {
		conn, result, err := keeper.Link(linkCtx, linkHost, attachWork())
		answers <- linkAnswer{conn: conn, result: result, err: err}
	}()
	pending := (<-works).GetId()

	const unknown = "h999"
	if pending == unknown {
		t.Fatalf("the pending link is %s, which the test dials as unknown", pending)
	}
	_, _, resp := dialLink(t, sock, protocol.LinkPath+unknown)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("dial of unknown link %s: status %d, want %d", unknown, resp.StatusCode, http.StatusNotFound)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}

	cancelLink()
	answer := <-answers
	var unavailable *fleetctl.UnavailableError
	if !errors.As(answer.err, &unavailable) {
		t.Fatalf("Link of %s answered %v, want the *UnavailableError it is withdrawn with", pending, answer.err)
	}
	if answer.conn != nil {
		t.Fatalf("withdrawn Link answered a connection")
	}
}
