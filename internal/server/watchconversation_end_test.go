package server_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	enginev1connect "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
)

// convLargeReplies is the number of replies writeLargeConversation writes. Each reply is deadlineSummaryBytes long, so
// the reset that opens a stream holds far more than the socket buffers.
const convLargeReplies = 40

// writeLargeConversation writes a synthetic transcript of replies replies, each with a deadlineSummaryBytes text, to
// a new file in t.TempDir and returns its path.
func writeLargeConversation(t *testing.T, replies int) string {
	t.Helper()
	lines := []string{`{"type":"user","message":{"role":"user","content":"` + synthOrigin + `"}}`}
	for n := 1; n <= replies; n++ {
		lines = append(lines, `{"type":"assistant","message":{"content":[{"type":"text","text":"`+
			deadlineSummary(n)+`"}]}}`)
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return path
}

// convEndHost is the host the conversation end tests' streams name. Its node serves the panes of the test's tmux
// server.
const convEndHost = "synthetic-host"

// convEndHandler builds the guarded handler that admits allowedLogin and routes to tmux, reading its change feed from
// changes. Its WatchConversation streams go to convEndHost, whose node serves the panes of tmux, and end when shutdown
// closes. A send that stays blocked past sendTimeout ends its stream. A nil shutdown never closes, and a zero
// sendTimeout takes the default.
func convEndHandler(
	t *testing.T,
	tmux *tmuxctl.Client,
	shutdown <-chan struct{},
	sendTimeout time.Duration,
	changes enginev1connect.ChangesClient,
) http.Handler {
	t.Helper()
	node := hostPanesMux(server.HostPanesConfig{Tmux: tmux, Host: convEndHost, ConversationKeepalive: convKeepalive})
	handler, err := server.New(server.Config{
		Logins:                []string{allowedLogin},
		Tmux:                  tmux,
		Push:                  newPushStore(t),
		Changes:               changes,
		ConversationKeepalive: convKeepalive,
		EventSendTimeout:      sendTimeout,
		Shutdown:              shutdown,
		Hosts:                 []string{convEndHost},
		Fleet:                 convEndFleet(t, panesClient(t, node)),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// convEndFleet returns the Hosts client of a controller whose one host is served by panes, its node's Panes. The
// service's Watch relays each delta that the node's stream sends, so a stream the controller relays is the node's.
func convEndFleet(t *testing.T, panes orreryv1connect.PanesClient) fleetv1connect.HostsClient {
	t.Helper()
	path, handler := fleetv1connect.NewHostsHandler(convEndHosts{panes: panes})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fleetv1connect.NewHostsClient(srv.Client(), srv.URL)
}

// convEndHosts is the Hosts service of convEndFleet. Only Watch is served.
type convEndHosts struct {
	fleetv1connect.UnimplementedHostsHandler
	panes orreryv1connect.PanesClient
}

// Watch opens the node's WatchConversation for the request, and sends each delta it streams, until the node's stream
// ends or the send fails. Its context ends the node's stream, so a cancelled Watch ends the node's stream too.
func (h convEndHosts) Watch(
	ctx context.Context,
	req *connect.Request[fleetv1.HostsWatchRequest],
	stream *connect.ServerStream[fleetv1.HostsWatchResponse],
) error {
	upstream, err := h.panes.WatchConversation(ctx, connect.NewRequest(req.Msg.GetRequest()))
	if err != nil {
		return err
	}
	for upstream.Receive() {
		if err := stream.Send(&fleetv1.HostsWatchResponse{Delta: upstream.Msg()}); err != nil {
			return errors.Join(err, upstream.Close())
		}
	}
	return errors.Join(upstream.Err(), upstream.Close())
}

// startConvDeadlineServer serves handler over connections whose write buffers are deadlineSocketBuffer bytes. It
// returns the URL, a channel that receives the remote address of each connection as it closes, and the listener that
// observes the writes on each connection.
func startConvDeadlineServer(t *testing.T, handler http.Handler) (string, <-chan string, *observedListener) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	obs := &observedListener{Listener: smallBufferListener{Listener: listener}}
	closed := make(chan string, deadlineConnCapacity)
	srv := &httptest.Server{
		Listener: obs,
		Config: &http.Server{Handler: handler, ConnState: func(conn net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				closed <- conn.RemoteAddr().String()
			}
		}},
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv.URL, closed, obs
}

// waitStalledWrite fails the test unless a write on obs stays in progress with no byte completing for stallSamples
// consecutive event ticks. Such a write is a send the client is not reading. It fails at once if the server closes
// every connection first.
func waitStalledWrite(t *testing.T, obs *observedListener) {
	t.Helper()
	tick := time.NewTicker(eventPoll)
	defer tick.Stop()
	last, stable := int64(-1), 0
	for stable < stallSamples {
		<-tick.C
		writing, written, allClosed := obs.writeState()
		if allClosed {
			t.Fatalf(
				"no write stalled on the unread client: the server closed every connection first, %d bytes written",
				written,
			)
		}
		if writing && written == last {
			stable++
		} else {
			stable = 0
		}
		last = written
	}
}

// TestWatchConversationEndsOnShutdown holds a conversation stream waiting for its next poll. Closing the shutdown
// signal must end the stream with Unavailable and the fixed shutdown message.
func TestWatchConversationEndsOnShutdown(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := writeConversation(t, 2)
	pane := conversationPane(t, tmux, liveOptions(path))
	shutdown := make(chan struct{})
	client := panesClient(t, convEndHandler(t, tmux, shutdown, 0, nil))
	stream := openConversation(t, client, &orreryv1.WatchConversationRequest{Pane: pane, Limit: 2, Host: convEndHost})
	stream.next(t)
	stream.settle(t)

	close(shutdown)
	wantShutdownError(t, stream.end(t))
}

// TestWatchConversationEndsStalledReaderAtSendDeadline holds one conversation stream blocked in a send on a client
// that stops reading. Its send deadline must end that stream, and a second stream on the same server must keep
// receiving deltas while the first is blocked.
func TestWatchConversationEndsStalledReaderAtSendDeadline(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := writeLargeConversation(t, convLargeReplies)
	pane := conversationPane(t, tmux, liveOptions(path))
	feed, changes := startChanges(t, nil)
	url, closed, obs := startConvDeadlineServer(t, convEndHandler(t, tmux, nil, deadlineStalledSendTimeout, changes))
	req := &orreryv1.WatchConversationRequest{Pane: pane, Limit: convLargeReplies, Host: convEndHost}

	// Both connections hold their write deadlines. The stalled send's stays unapplied until the healthy stream has
	// been checked, and release applies it as already due. The healthy stream's sends wait on its reader, never on a
	// real deadline, so a reader slowed by load cannot see its stream ended. It is idle with no deadline in force by
	// the release, which then changes nothing for it.
	obs.holdNew()
	dialed := make(chan net.Conn, 1)
	stalledHTTP := &http.Client{Transport: headerTransport{base: stalledTransport(dialed), login: allowedLogin}}
	stalled := openConversation(t, orreryv1connect.NewPanesClient(stalledHTTP, url), req)
	stalledAddr := (<-dialed).LocalAddr().String()
	waitStalledWrite(t, obs)

	healthy := openConversation(t, orreryv1connect.NewPanesClient(guardedHTTPClient(), url), req)
	if first := healthy.next(t); !first.GetReset_() {
		t.Fatalf("healthy first delta reset=%v, want a reset", first.GetReset_())
	}
	appendTranscript(t, path, replyLine(convLargeReplies+1))
	feed.Publish(0, []string{convChangedSession})
	assertTexts(t, healthy.nextDelta(t).GetItems(), "synthetic reply 41")
	assertStillOpen(t, closed, stalledAddr)

	if err := obs.releaseAll(); err != nil {
		t.Fatalf("release stalled connection: %v", err)
	}
	waitClosed(t, closed, stalledAddr)
	if err := stalled.end(t); err == nil {
		t.Fatal("stalled stream ended cleanly, want a transport error with no end-of-stream message")
	}
}

// TestWatchConversationShutdownEndsBlockedSendWithinGrace holds a conversation stream blocked in a send on a client
// that stopped reading, with a send deadline far above the shutdown grace. Closing the shutdown signal must end the
// blocked send, and the connection with it. The send deadline is stallSendTimeout, so only the shutdown can end it.
func TestWatchConversationShutdownEndsBlockedSendWithinGrace(t *testing.T) {
	t.Parallel()

	tmux := newTmuxServer(t)
	path := writeLargeConversation(t, convLargeReplies)
	pane := conversationPane(t, tmux, liveOptions(path))
	shutdown := make(chan struct{})
	url, closed, obs := startConvDeadlineServer(t, convEndHandler(t, tmux, shutdown, stallSendTimeout, nil))

	dialed := make(chan net.Conn, 1)
	stalledHTTP := &http.Client{Transport: headerTransport{base: stalledTransport(dialed), login: allowedLogin}}
	openConversation(t, orreryv1connect.NewPanesClient(stalledHTTP, url),
		&orreryv1.WatchConversationRequest{Pane: pane, Limit: convLargeReplies, Host: convEndHost})
	stalledAddr := (<-dialed).LocalAddr().String()
	waitStalledWrite(t, obs)

	close(shutdown)
	waitClosed(t, closed, stalledAddr)
}
