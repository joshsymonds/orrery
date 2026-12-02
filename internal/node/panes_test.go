package node

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// fakePane is the pane that fakePanes answers, and fakeSeq is the seq of the delta that its WatchConversation streams.
const (
	fakePane = "%1"
	fakeSeq  = 7
)

// fakePanes is the orrery.v1.Panes service of these tests. Screen answers fakePane and fails every other pane with
// CodeNotFound. WatchConversation streams one delta for fakePane, then ends with CodeResourceExhausted.
type fakePanes struct {
	orreryv1connect.UnimplementedPanesHandler
}

// List lists fakePane alone.
func (fakePanes) List(
	context.Context, *connect.Request[orreryv1.PanesListRequest],
) (*connect.Response[orreryv1.PanesListResponse], error) {
	return connect.NewResponse(&orreryv1.PanesListResponse{Panes: []*orreryv1.Pane{{Id: fakePane}}}), nil
}

// Screen answers with the screen of fakePane, and fails any other pane with CodeNotFound.
func (fakePanes) Screen(
	_ context.Context, req *connect.Request[orreryv1.ScreenRequest],
) (*connect.Response[orreryv1.ScreenResponse], error) {
	if req.Msg.GetPane() != fakePane {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no such pane"))
	}
	return connect.NewResponse(&orreryv1.ScreenResponse{Screen: []byte("screen of " + fakePane)}), nil
}

// WatchConversation streams one delta for fakePane, then ends with CodeResourceExhausted.
func (fakePanes) WatchConversation(
	_ context.Context,
	req *connect.Request[orreryv1.WatchConversationRequest],
	stream *connect.ServerStream[orreryv1.WatchConversationResponse],
) error {
	if req.Msg.GetPane() != fakePane {
		return connect.NewError(connect.CodeNotFound, errors.New("no such pane"))
	}
	if err := stream.Send(&orreryv1.WatchConversationResponse{Transcript: "t1", Seq: fakeSeq}); err != nil {
		return fmt.Errorf("send the delta: %w", err)
	}
	return connect.NewError(connect.CodeResourceExhausted, errors.New("fake stream ends"))
}

// fakeHostPanes is the HostPanes of these tests. Its handler serves fakePanes. Its Watch sends events, then waits for
// its ctx, and signals ended when it returns, so a test that watches gives it a buffered ended channel. Its Load
// answers load.
type fakeHostPanes struct {
	events []PaneEvent
	load   Load
	ended  chan struct{}
	// declineErr is what DeclinePane answers, and declined records the pane and question hash of each of its calls.
	declineErr error
	declined   [][2]string
}

// Handler serves fakePanes.
func (*fakeHostPanes) Handler() http.Handler {
	_, handler := orreryv1connect.NewPanesHandler(fakePanes{})
	return handler
}

// Watch sends each of the fake's events in order, then waits until ctx ends.
func (p *fakeHostPanes) Watch(ctx context.Context, send func(PaneEvent) error) error {
	defer func() { p.ended <- struct{}{} }()
	for _, event := range p.events {
		if err := send(event); err != nil {
			return fmt.Errorf("send a pane event: %w", err)
		}
	}
	<-ctx.Done()
	return fmt.Errorf("the watch ends: %w", ctx.Err())
}

// Load answers with the fake's load.
func (p *fakeHostPanes) Load(context.Context) (Load, error) {
	return p.load, nil
}

// DeclinePane records the pane and question hash, and answers the fake's declineErr. The agent calls it on the goroutine
// that serves the connection, and the test reads declined only after the client's call has returned, so it takes no
// lock.
func (p *fakeHostPanes) DeclinePane(_ context.Context, pane, questionHash string) error {
	p.declined = append(p.declined, [2]string{pane, questionHash})
	return p.declineErr
}

// TestNodeDeclinePane answers a decline-pane Work through the agent. The agent hands the pane and question hash to its
// HostPanes, and each refusal the HostPanes gives keeps its code in the Result: a pane in a tmux mode, and any other
// failure, which is a refusal. An agent with no panes refuses the op. A question not open is answered in
// TestAnswerWorkWakeDeclineAndState.
func TestNodeDeclinePane(t *testing.T) {
	declineWork := &fleetv1.Work{Id: answerID, Kind: &fleetv1.Work_DeclinePane{DeclinePane: &fleetv1.DeclinePane{
		Pane: fakePane, QuestionHash: "h-ask",
	}}}
	for _, tc := range []struct {
		name       string
		declineErr error
		code       Code
	}{
		{name: "declined"},
		{name: "pane in a tmux mode", declineErr: fmt.Errorf("copy mode: %w", ErrPaneInMode), code: CodePaneInMode},
		{name: "other failure", declineErr: errors.New("tmux is gone"), code: CodeFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panes := &fakeHostPanes{declineErr: tc.declineErr}
			rig := newAnswerRig(t, AgentConfig{Panes: panes})
			got := rig.answer(t, declineWork)
			if tc.code == "" {
				wantResult(t, got, &fleetv1.Result{Id: answerID, Ok: true})
			} else {
				wantCode(t, got, tc.code)
			}
			if want := [][2]string{{fakePane, "h-ask"}}; !slices.Equal(panes.declined, want) {
				t.Fatalf("declined = %v, want %v", panes.declined, want)
			}
		})
	}
	rig := newAnswerRig(t, AgentConfig{})
	wantCode(t, rig.answer(t, declineWork), CodeFailed)
}

// fakeEvents returns the events that the fake watch sends: a full listing, then a change that moved the pane's state,
// then a change that did not.
func fakeEvents() []PaneEvent {
	pane := PaneSnapshot{
		Server:  "default",
		Pane:    fakePane,
		ID:      "p1",
		Session: "work",
		Window:  2,
		Fields:  store.Fields{State: "working", Label: "fix it"},
	}
	moved := pane
	moved.Fields.State = "done"
	return []PaneEvent{
		{Full: true, Listing: []PaneSnapshot{pane}},
		{Pane: &moved, Transition: &PaneTransition{
			From:        protocol.StateWorking,
			To:          protocol.StateDone,
			Cwd:         "/work",
			Transcript:  "t1",
			LastMessage: "done",
		}},
		{Pane: &pane},
	}
}

// startPanesAgent serves an Agent whose panes are panes, on a loopback listener until the test ends. Its holders are a
// fakeHost, which no pane op calls. A nil panes makes the agent serve no panes. It returns the listener's address.
func startPanesAgent(t *testing.T, panes HostPanes) string {
	t.Helper()
	ln := listenLoopback(t)
	agent, err := NewAgent(AgentConfig{
		Controller: testController,
		WhoIs:      peerWhoIs{own: ln.Addr().String()},
		Holders:    &fakeHost{},
		Panes:      panes,
		Secret:     testSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- agent.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
	return ln.Addr().String()
}

// panesOf returns the orrery.v1.Panes client of the agent at addr, whose every request takes an OpPanes connection, so a
// test can call the agent's Panes handler for its unary calls and streams.
func panesOf(addr string) orreryv1connect.PanesClient {
	return orreryv1connect.NewPanesClient(&http.Client{Transport: panesTransport{addr: addr}}, "http://remote")
}

// panesTransport is the http.RoundTripper of panesOf. Each request dials the agent at addr and sends the OpPanes Request
// line on the connection, as a controller does. The agent answers that line with a Response line, and then the HTTP
// request that follows it is answered by the agent's Panes handler.
type panesTransport struct {
	addr string
}

// RoundTrip sends req on a new connection to the agent's Panes handler, as panesTransport describes. The response body
// owns the connection until it is closed.
func (t panesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	conn, err := (&net.Dialer{}).DialContext(req.Context(), "tcp", t.addr)
	if err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	if err = openPanes(conn, reader); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	out := req.Clone(req.Context())
	out.Close = true
	if err = out.Write(conn); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	resp.Body = connBody{ReadCloser: resp.Body, conn: conn}
	return resp, nil
}

// openPanes sends the OpPanes Request line on conn, and reads the Response line that answers it. The line must carry no
// Code, since the agent serves no HTTP on a connection it refused.
func openPanes(conn net.Conn, reader *bufio.Reader) error {
	line, err := json.Marshal(Request{Version: Version, Secret: testSecret, Op: OpPanes})
	if err != nil {
		return err
	}
	if _, err = conn.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("send the OpPanes request: %w", err)
	}
	answer, err := reader.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("read the OpPanes response: %w", err)
	}
	var resp Response
	if err = json.Unmarshal(answer, &resp); err != nil {
		return fmt.Errorf("decode the OpPanes response: %w", err)
	}
	if resp.Code != "" {
		return fmt.Errorf("agent refused panes with code %s: %s", resp.Code, resp.Message)
	}
	return nil
}

// connBody is the body of a response that panesTransport read from its connection. Closing it closes the connection too.
type connBody struct {
	io.ReadCloser
	conn net.Conn
}

// Close closes the body and then its connection.
func (b connBody) Close() error {
	return errors.Join(b.ReadCloser.Close(), b.conn.Close())
}

// TestNodePanesCall makes a unary call and opens a WatchConversation stream through the Panes client of the agent. Each
// reaches the fake handler, and the Connect error that the handler answers keeps its code through the transport.
func TestNodePanesCall(t *testing.T) {
	panes := panesOf(startPanesAgent(t, &fakeHostPanes{}))
	ctx := t.Context()

	shown, err := panes.Screen(ctx, connect.NewRequest(&orreryv1.ScreenRequest{Pane: fakePane}))
	if err != nil {
		t.Fatalf("screen of %s: %v", fakePane, err)
	}
	if got := string(shown.Msg.GetScreen()); got != "screen of "+fakePane {
		t.Fatalf("screen = %q, want the screen of %s", got, fakePane)
	}
	_, err = panes.Screen(ctx, connect.NewRequest(&orreryv1.ScreenRequest{Pane: "%9"}))
	if code := connect.CodeOf(err); code != connect.CodeNotFound {
		t.Fatalf("screen of an unknown pane has code %v, want %v (err %v)", code, connect.CodeNotFound, err)
	}

	stream, err := panes.WatchConversation(ctx, connect.NewRequest(&orreryv1.WatchConversationRequest{Pane: fakePane}))
	if err != nil {
		t.Fatalf("watch conversation of %s: %v", fakePane, err)
	}
	if !stream.Receive() {
		t.Fatalf("watch conversation receives no delta: %v", stream.Err())
	}
	if seq := stream.Msg().GetSeq(); seq != fakeSeq {
		t.Fatalf("delta seq = %d, want %d", seq, fakeSeq)
	}
	if stream.Receive() {
		t.Fatal("watch conversation receives a second delta")
	}
	if code := connect.CodeOf(stream.Err()); code != connect.CodeResourceExhausted {
		t.Fatalf("watch conversation ends with code %v, want %v (err %v)",
			code, connect.CodeResourceExhausted, stream.Err())
	}
}

// TestNodePanesWatch opens the pane watch of the agent and reads the events that its watch sends, in order. Closing the
// connection ends the watch, and the agent's watch ends once the controller has disconnected.
func TestNodePanesWatch(t *testing.T) {
	panes := &fakeHostPanes{events: fakeEvents(), ended: make(chan struct{}, 1)}
	addr := startPanesAgent(t, panes)
	resp, reader, conn := openStream(t, addr, Request{Version: Version, Secret: testSecret, Op: OpWatchPanes})
	if resp.Code != "" {
		t.Fatalf("watch panes: %+v", resp)
	}
	events := json.NewDecoder(reader)
	for i, want := range panes.events {
		var got PaneEvent
		if err := events.Decode(&got); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("event %d = %+v, want %+v", i, got, want)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close the watch: %v", err)
	}
	<-panes.ended
}

// TestNodePanesLoad asks the agent for the host's load, which its HostPanes answers. A load above 100 comes through
// unchanged, since LoadPercent is uncapped.
func TestNodePanesLoad(t *testing.T) {
	want := Load{LoadPercent: 250, MemoryPercent: 61.5}
	addr := startPanesAgent(t, &fakeHostPanes{load: want})
	resp := ask(t, addr, Request{Version: Version, Secret: testSecret, Op: OpLoad})
	if resp.Code != "" || resp.Load == nil {
		t.Fatalf("load = %+v, want the load", resp)
	}
	if got := *resp.Load; got != want {
		t.Fatalf("load = %+v, want %+v", got, want)
	}
}

// TestNodePanesListPanes lists the panes of an agent through the Panes client, over the OpPanes transport. The agent lists
// the one pane the fake lists.
func TestNodePanesListPanes(t *testing.T) {
	client := panesOf(startPanesAgent(t, &fakeHostPanes{}))

	listed, err := client.List(t.Context(), connect.NewRequest(&orreryv1.PanesListRequest{}))
	if err != nil {
		t.Fatalf("list panes: %v", err)
	}
	panes := listed.Msg.GetPanes()
	if len(panes) != 1 || panes[0].GetId() != fakePane {
		t.Fatalf("listed panes = %v, want only %s", panes, fakePane)
	}
}

// TestNodePanesPipelined sends the OpPanes Request and an HTTP request in one write. The agent's HTTP server reads that
// request from the bytes that follow the Request line, so its response follows the Response line.
func TestNodePanesPipelined(t *testing.T) {
	addr := startPanesAgent(t, &fakeHostPanes{})
	conn := dialController(t, addr)
	line, err := json.Marshal(Request{Version: Version, Secret: testSecret, Op: OpPanes})
	if err != nil {
		t.Fatal(err)
	}
	httpReq := "GET /orrery.v1.Panes/Missing HTTP/1.1\r\nHost: remote\r\nConnection: close\r\n\r\n"
	if _, err = conn.Write(append(append(line, '\n'), httpReq...)); err != nil {
		t.Fatalf("write the pipelined request: %v", err)
	}
	reader := bufio.NewReader(conn)
	responseLine, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read the response line: %v", err)
	}
	var resp Response
	if err = json.Unmarshal(responseLine, &resp); err != nil {
		t.Fatalf("decode the response line: %v", err)
	}
	if resp.Code != "" {
		t.Fatalf("panes answered code %q, want no code", resp.Code)
	}
	httpResp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read the HTTP response: %v", err)
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusNotFound {
		t.Fatalf("HTTP status = %d, want %d for a path the Panes service does not serve", httpResp.StatusCode,
			http.StatusNotFound)
	}
}

// TestNodePanesNone asks an agent with no Panes for each pane op. Each op is refused with CodeFailed "agent serves no
// panes".
func TestNodePanesNone(t *testing.T) {
	addr := startPanesAgent(t, nil)
	for _, op := range []Op{OpPanes, OpWatchPanes, OpLoad} {
		t.Run(string(op), func(t *testing.T) {
			resp := ask(t, addr, Request{Version: Version, Secret: testSecret, Op: op})
			if resp.Code != CodeFailed || resp.Message != "agent serves no panes" {
				t.Fatalf("%s = code %q message %q, want code %q message %q",
					op, resp.Code, resp.Message, CodeFailed, "agent serves no panes")
			}
		})
	}
}
