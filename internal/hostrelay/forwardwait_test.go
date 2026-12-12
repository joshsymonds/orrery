package hostrelay

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The messages the forwarder logs as an outage starts and as it ends, by the words a test counts them by.
const (
	unreachedLog = "cannot be reached"
	reachedLog   = "reached again"
)

// heldController is the dial of a controller that a test takes away and brings back. While it is down, each dial is
// refused, and the context the dial ran under is sent on refused, so a test waits there for each dial. While it is up,
// a dial connects to its address.
type heldController struct {
	down    atomic.Bool
	refused chan context.Context
}

// newHeldController returns a controller that is down.
func newHeldController() *heldController {
	controller := &heldController{refused: make(chan context.Context, 16)}
	controller.down.Store(true)
	return controller
}

// dial is the controller's dial, as ForwardConfig.Dial takes it.
func (c *heldController) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if c.down.Load() {
		c.refused <- ctx
		return nil, &net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED}
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

// redial is one wait the forwarder asked for between two dials: how long it asked to wait, and the channel that ends
// the wait when the test sends on it. No wait ends on the wall clock.
type redial struct {
	asked time.Duration
	end   chan<- time.Time
}

// heldAfter returns the After of a forwarder whose waits a test ends: each wait is sent on waits as it is asked for.
func heldAfter(waits chan<- redial) func(time.Duration) <-chan time.Time {
	return func(d time.Duration) <-chan time.Time {
		end := make(chan time.Time, 1)
		waits <- redial{asked: d, end: end}
		return end
	}
}

// logRecorder is a slog.Handler that keeps the message of each record.
type logRecorder struct {
	mu       sync.Mutex
	messages []string
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *logRecorder) Handle(_ context.Context, record slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, record.Message)
	return nil
}

func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }

func (r *logRecorder) WithGroup(string) slog.Handler { return r }

// count returns how many records' messages contain part.
func (r *logRecorder) count(part string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, message := range r.messages {
		if strings.Contains(message, part) {
			n++
		}
	}
	return n
}

// answer is what a client got for one request: the status and body of the response, or the error of the call.
type answer struct {
	status int
	body   string
	err    error
}

// bodyForms names the two forms a client sends a request's body in, by whether the form is chunked: with its length
// declared, as a Connect unary call sends it, and in chunks with no length, as the call that opens a Connect server
// stream sends it.
func bodyForms() map[string]bool {
	return map[string]bool{"sized": false, "chunked": true}
}

// post sends body to the forwarder as a POST through client, in chunks with no declared length when chunked is set, and
// returns its answer.
func post(ctx context.Context, client *http.Client, body string, chunked bool) answer {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://forward"+streamPath, strings.NewReader(body))
	if err != nil {
		return answer{err: err}
	}
	if chunked {
		req.ContentLength = -1
	}
	resp, err := client.Do(req)
	if err != nil {
		return answer{err: err}
	}
	got, err := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, body: string(got), err: errors.Join(err, resp.Body.Close())}
}

// TestNodeRelayForwardWaitsForController checks that a request whose controller cannot be dialed waits for it: the
// forwarder dials again after each wait, which doubles, answers nothing while the dials fail, and sends the request
// once when a dial succeeds, though it is a POST, with its body whole. The outage is logged once as it starts and once
// as it ends, however many dials fail. The body is larger than a server's read buffer, so the read-ahead of the wait
// takes it in several reads. It holds for a body of either form.
func TestNodeRelayForwardWaitsForController(t *testing.T) {
	for form, chunked := range bodyForms() {
		t.Run(form, func(t *testing.T) { forwardWaitsForController(t, chunked) })
	}
}

// forwardWaitsForController is TestNodeRelayForwardWaitsForController for a body sent chunked or sized.
func forwardWaitsForController(t *testing.T, chunked bool) {
	t.Helper()
	var arrived atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		arrived.Add(1)
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Errorf("controller read the body: %v", err)
			return
		}
		if sent := len(req.TransferEncoding) > 0; sent != chunked {
			t.Errorf("the request reached the controller chunked = %v, want %v, as its client sent it", sent, chunked)
		}
		if _, err = io.WriteString(w, req.Method+" "+string(body)); err != nil {
			t.Errorf("controller wrote its answer: %v", err)
		}
	}))
	t.Cleanup(upstream.Close)
	controller := newHeldController()
	waits := make(chan redial, 16)
	logs := &logRecorder{}
	sock := startForwardWith(t, ForwardConfig{
		Address: upstream.Listener.Addr().String(),
		Secret:  testSecret,
		Dial:    controller.dial,
		After:   heldAfter(waits),
		Logger:  slog.New(logs),
	})

	payload := strings.Repeat("orrery ", 64<<10)
	client := unixClient(t, sock)
	answered := make(chan answer, 1)
	go func() { answered <- post(t.Context(), client, payload, chunked) }()
	asked := []time.Duration{firstRedial, redialGrowth * firstRedial}
	for i, want := range asked {
		<-controller.refused
		wait := <-waits
		if wait.asked != want {
			t.Fatalf("wait %d = %v, want %v", i, wait.asked, want)
		}
		select {
		case got := <-answered:
			t.Fatalf("the request was answered %d, %v while its controller could not be dialed", got.status, got.err)
		default:
		}
		if i == len(asked)-1 {
			controller.down.Store(false)
		}
		wait.end <- time.Time{}
	}

	got := <-answered
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.status != http.StatusOK || got.body != http.MethodPost+" "+payload {
		t.Fatalf("answer = %d with %d bytes, want %d with the POST's %d bytes echoed",
			got.status, len(got.body), http.StatusOK, len(payload))
	}
	if n := arrived.Load(); n != 1 {
		t.Fatalf("the controller got the request %d times, want once", n)
	}
	if n := logs.count(unreachedLog); n != 1 {
		t.Fatalf("the outage's start was logged %d times over %d failed dials, want once", n, len(asked))
	}
	if n := logs.count(reachedLog); n != 1 {
		t.Fatalf("the outage's end was logged %d times, want once", n)
	}
}

// TestNodeRelayForwardWaitEndsWithItsRequest checks that the wait lasts only as long as the request: when the client
// of a waiting request goes, the forwarder's dial ends and no later dial is made, so the request is never sent. The
// request is a POST with a body, as a Connect call is, which the forwarder must read ahead to see its client go. It
// holds for a body of either form.
func TestNodeRelayForwardWaitEndsWithItsRequest(t *testing.T) {
	for form, chunked := range bodyForms() {
		t.Run(form, func(t *testing.T) { forwardWaitEndsWithItsRequest(t, chunked) })
	}
}

// forwardWaitEndsWithItsRequest is TestNodeRelayForwardWaitEndsWithItsRequest for a body sent chunked or sized.
func forwardWaitEndsWithItsRequest(t *testing.T, chunked bool) {
	t.Helper()
	controller := newHeldController()
	waits := make(chan redial, 16)
	sock := startForwardWith(t, ForwardConfig{
		Address: "controller.invalid:1",
		Secret:  testSecret,
		Dial:    controller.dial,
		After:   heldAfter(waits),
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := unixClient(t, sock)
	answered := make(chan answer, 1)
	go func() { answered <- post(ctx, client, "payload", chunked) }()
	dialCtx := <-controller.refused
	<-waits
	cancel()
	if got := <-answered; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("the client's call ended with %d, %v, want its own cancellation", got.status, got.err)
	}
	// The dial's context ends when the forwarder stops dialing for the request.
	<-dialCtx.Done()
	if n := len(controller.refused); n != 0 {
		t.Fatalf("the forwarder dialed %d more times for a request whose client had gone", n)
	}
}

// TestNodeRelayForwardDoesNotResendACutRequest checks that only the dial is made again: a controller that takes a
// request and drops the connection without an answer may have acted on it, so the request is answered 502, with one
// connection made and no wait.
func TestNodeRelayForwardDoesNotResendACutRequest(t *testing.T) {
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 16)
	served := make(chan struct{})
	go func() {
		defer close(served)
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			accepted <- struct{}{}
			req, readErr := http.ReadRequest(bufio.NewReader(conn))
			if readErr == nil {
				_, readErr = io.Copy(io.Discard, req.Body)
			}
			if err := errors.Join(readErr, conn.Close()); err != nil {
				t.Errorf("controller took the request and dropped it: %v", err)
			}
		}
	}()
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
		<-served
	})
	waits := make(chan redial, 16)
	sock := startForwardWith(t, ForwardConfig{
		Address: ln.Addr().String(),
		Secret:  testSecret,
		After:   heldAfter(waits),
	})

	got := post(t.Context(), unixClient(t, sock), "payload", false)
	if got.err != nil {
		t.Fatal(got.err)
	}
	if got.status != http.StatusBadGateway {
		t.Fatalf("status %d, want %d", got.status, http.StatusBadGateway)
	}
	if n := len(accepted); n != 1 {
		t.Fatalf("the forwarder connected %d times for a request the controller had taken, want once", n)
	}
	if n := len(waits); n != 0 {
		t.Fatalf("the forwarder waited %d times for a controller it had reached", n)
	}
}

// TestNodeRelayForwardLogsEachOutageOnce checks the forwarder's dial itself: two requests that dial in one outage log
// its start once and its end once, a later outage is logged again, and a dial whose context ends returns the last
// dial's error.
func TestNodeRelayForwardLogsEachOutageOnce(t *testing.T) {
	upstream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(upstream.Close)
	address := upstream.Listener.Addr().String()
	controller := newHeldController()
	waits := make(chan redial, 16)
	logs := &logRecorder{}
	dialer := &controllerDialer{dial: controller.dial, after: heldAfter(waits), logger: slog.New(logs)}
	connect := func(ctx context.Context) <-chan error {
		connected := make(chan error, 1)
		go func() {
			conn, err := dialer.connect(ctx, "tcp", address)
			if err == nil {
				err = conn.Close()
			}
			connected <- err
		}()
		return connected
	}

	first, second := connect(t.Context()), connect(t.Context())
	held := make([]redial, 0, 2)
	for range 2 {
		<-controller.refused
		held = append(held, <-waits)
	}
	if n := logs.count(unreachedLog); n != 1 {
		t.Fatalf("an outage two requests dialed in was logged %d times as it started, want once", n)
	}
	controller.down.Store(false)
	for _, wait := range held {
		wait.end <- time.Time{}
	}
	for _, connected := range []<-chan error{first, second} {
		if err := <-connected; err != nil {
			t.Fatal(err)
		}
	}
	if n := logs.count(reachedLog); n != 1 {
		t.Fatalf("an outage two requests dialed in was logged %d times as it ended, want once", n)
	}

	controller.down.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	third := connect(ctx)
	<-controller.refused
	<-waits
	if n := logs.count(unreachedLog); n != 2 {
		t.Fatalf("two outages were logged %d times as they started, want twice", n)
	}
	cancel()
	if err := <-third; !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("a dial whose request ended returned %v, want the last dial's error", err)
	}
}

// TestNodeRelayAheadBodyReadsDirectlyWithoutAWait checks the body of a request that never waited: Read reads the
// client's body itself, and a read-ahead asked for after that starts nothing, so the two never read the body at once.
func TestNodeRelayAheadBodyReadsDirectlyWithoutAWait(t *testing.T) {
	body := newAheadBody(io.NopCloser(strings.NewReader("payload")))
	head := make([]byte, 3)
	if _, err := io.ReadFull(body, head); err != nil {
		t.Fatal(err)
	}
	body.readAhead()
	rest, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(head) + string(rest); got != "payload" {
		t.Fatalf("body = %q, want %q", got, "payload")
	}
	if body.ahead {
		t.Fatal("a read-ahead started on a body that Read had read itself")
	}
}

// TestNodeRelayAheadBodyGivesWhatItReadAhead checks the body of a request that waited: Read gives each piece the
// read-ahead took as the client sent it, without waiting for the body's end, and then the end of the body.
func TestNodeRelayAheadBodyGivesWhatItReadAhead(t *testing.T) {
	client, send := io.Pipe()
	body := newAheadBody(client)
	body.readAhead()
	body.readAhead()
	piece := make([]byte, 16)
	for _, want := range []string{"first", "second"} {
		if _, err := io.WriteString(send, want); err != nil {
			t.Fatal(err)
		}
		n, err := body.Read(piece)
		if err != nil || string(piece[:n]) != want {
			t.Fatalf("read %q, %v, want %q", piece[:n], err, want)
		}
	}
	if err := send.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := body.Read(piece); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read at the body's end = %d, %v, want 0, EOF", n, err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestNodeRelayAheadBodyCloseEndsAWaitingRead checks that a Read that waits on a read-ahead of a client that sends
// nothing ends when the body is closed, as a read of a server's closed body does.
func TestNodeRelayAheadBodyCloseEndsAWaitingRead(t *testing.T) {
	client, send := io.Pipe()
	t.Cleanup(func() {
		if err := send.Close(); err != nil {
			t.Error(err)
		}
	})
	body := newAheadBody(client)
	body.readAhead()
	read := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 1))
		read <- err
	}()
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-read; !errors.Is(err, http.ErrBodyReadAfterClose) {
		t.Fatalf("a read of the closed body returned %v, want %v", err, http.ErrBodyReadAfterClose)
	}
}
