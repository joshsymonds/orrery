package hostrelay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// streamPath is the path that the forwarder tests request.
const streamPath = "/stream"

// startForward serves Forward on a unix socket in a temporary directory, relaying to address with the test fleet
// secret, until the test ends. It returns the socket's path. The test fails when Forward returns an error.
func startForward(t *testing.T, address string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	forwarded := make(chan error, 1)
	go func() { forwarded <- Forward(ctx, ln, ForwardConfig{Address: address, Secret: testSecret}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-forwarded; err != nil {
			t.Error(err)
		}
	})
	return sock
}

// unixClient returns an HTTP client whose every connection dials the unix socket at sock.
func unixClient(t *testing.T, sock string) *http.Client {
	t.Helper()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			conn, err := dialer.DialContext(ctx, "unix", sock)
			if err != nil {
				return nil, fmt.Errorf("dial %s: %w", sock, err)
			}
			return conn, nil
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

// TestNodeRelayForwardStreams checks that Forward streams a server stream: the first message reaches the client before
// the upstream sends the second, and the stream ends after the second. The upstream holds the stream open until the
// client has read the first message, so a forwarder that buffers the response never delivers it.
func TestNodeRelayForwardStreams(t *testing.T) {
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if _, err := io.WriteString(w, "first\n"); err != nil {
			t.Errorf("write first message: %v", err)
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush first message: %v", err)
			return
		}
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		if _, err := io.WriteString(w, "second\n"); err != nil {
			t.Errorf("write second message: %v", err)
		}
	}))
	// Cleanups run last in first-registered order: the release comes before upstream.Close, which waits for the handler.
	t.Cleanup(upstream.Close)
	t.Cleanup(releaseOnce)

	sock := startForward(t, upstream.Listener.Addr().String())
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://forward"+streamPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := unixClient(t, sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, want %d", resp.StatusCode, http.StatusOK)
	}
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read first message: %v", err)
	}
	if first != "first\n" {
		t.Fatalf("first message = %q, want %q", first, "first\n")
	}
	releaseOnce()
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read the rest of the stream: %v", err)
	}
	if string(rest) != "second\n" {
		t.Fatalf("rest of the stream = %q, want %q", rest, "second\n")
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
}

// unreachableAddr is a loopback address no listener can hold: a dial of port 0 is refused at once. A port a test frees
// and dials again is not unreachable on a machine running other tests, since another process may bind it in between.
const unreachableAddr = "127.0.0.1:0"

// TestNodeRelayForwardUnreachable checks that Forward answers 502 when the controller it relays to has no listener.
func TestNodeRelayForwardUnreachable(t *testing.T) {
	sock := startForward(t, unreachableAddr)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://forward"+streamPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := unixClient(t, sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d, want %d", resp.StatusCode, http.StatusBadGateway)
	}
}

// requestEnd ends the body of the request TestNodeRelayForwardKeepsStreamWhenAnswerPrecedesBodyEnd sends, so the upstream
// connection can tell the write that carries the end of the body.
const requestEnd = "END-OF-REQUEST"

// heldConn is the upstream connection of a forwarded request. The write that carries requestEnd is reported on sent,
// passed to the connection, and then held until release closes, so the transport has sent the whole body and has not
// yet made its last read of the body when the upstream answers. sent closes before the bytes go out, so a client that
// has the upstream's answer knows the write was reached.
type heldConn struct {
	net.Conn
	sent    chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

// Write passes p to the connection, and holds the write that carries requestEnd as heldConn describes.
func (c *heldConn) Write(p []byte) (int, error) {
	end := strings.Contains(string(p), requestEnd)
	held := false
	if end {
		c.once.Do(func() {
			close(c.sent)
			held = true
		})
	}
	n, err := c.Conn.Write(p)
	if held {
		<-c.release
	}
	return n, err
}

// TestNodeRelayForwardKeepsStreamWhenAnswerPrecedesBodyEnd checks that a stream the upstream answers before the
// forwarder's transport has finished with the request body runs to its end. The transport sends the body, and its last
// read of the body, which finds the body's end, comes after the upstream's first message has reached the client. A
// forwarder whose server closed the body when it wrote the response headers failed that read and closed the upstream
// connection under the stream, as it cut a host's Take on a loaded machine.
func TestNodeRelayForwardKeepsStreamWhenAnswerPrecedesBodyEnd(t *testing.T) {
	second := make(chan struct{})
	secondOnce := sync.OnceFunc(func() { close(second) })
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(req.Body)
		if err != nil || !strings.HasSuffix(string(body), requestEnd) {
			t.Errorf("upstream read body %q, %v, want it ending %q", body, err, requestEnd)
			return
		}
		if _, err = io.WriteString(w, "first\n"); err != nil {
			t.Errorf("write first message: %v", err)
			return
		}
		if err = http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush first message: %v", err)
			return
		}
		select {
		case <-second:
		case <-req.Context().Done():
			return
		}
		if _, err = io.WriteString(w, "second\n"); err != nil {
			t.Errorf("write second message: %v", err)
		}
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(secondOnce)

	sent := make(chan struct{})
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseOnce)
	sock := filepath.Join(t.TempDir(), "sessions.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	forwarded := make(chan error, 1)
	cfg := ForwardConfig{
		Address: upstream.Listener.Addr().String(),
		Secret:  testSecret,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, dialErr := (&net.Dialer{}).DialContext(ctx, network, address)
			if dialErr != nil {
				return nil, dialErr
			}
			return &heldConn{Conn: conn, sent: sent, release: release}, nil
		},
	}
	go func() { forwarded <- Forward(ctx, ln, cfg) }()
	t.Cleanup(func() {
		cancel()
		if err := <-forwarded; err != nil {
			t.Error(err)
		}
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://forward"+streamPath,
		strings.NewReader("take "+requestEnd))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := unixClient(t, sock).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if err != nil || first != "first\n" {
		t.Fatalf("first message = %q, %v, want %q", first, err, "first\n")
	}
	select {
	case <-sent:
	default:
		t.Fatal("the first message arrived before the transport sent the end of the body")
	}
	// The response has started, so the forwarder's server has written its headers. The transport now makes its last read
	// of the body, and the upstream sends the rest of the stream.
	releaseOnce()
	secondOnce()
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != "second\n" {
		t.Fatalf("rest of the stream = %q, %v, want %q", rest, err, "second\n")
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
}

// TestNodeRelayFullDuplexKeepsBodyReadableAfterHeaders checks the server behavior fullDuplex exists for: once a handler
// in full duplex has written its response headers, its last read of a request body it has read to the end finds the
// body's end. Without full duplex an HTTP/1 server closes that body when the headers are written, and the read fails.
func TestNodeRelayFullDuplexKeepsBodyReadableAfterHeaders(t *testing.T) {
	const payload = "take"
	got := make(chan error, 1)
	server := httptest.NewServer(fullDuplex(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := io.ReadAll(io.LimitReader(req.Body, int64(len(payload))))
		if err != nil || string(body) != payload {
			got <- fmt.Errorf("read body %q, %w", body, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		if err = http.NewResponseController(w).Flush(); err != nil {
			got <- fmt.Errorf("flush headers: %w", err)
			return
		}
		n, err := req.Body.Read(make([]byte, 1))
		if n != 0 || !errors.Is(err, io.EOF) {
			got <- fmt.Errorf("last read of the body = %d, %w; want 0, EOF", n, err)
			return
		}
		got <- nil
	}), slog.New(slog.DiscardHandler)))
	t.Cleanup(server.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}
