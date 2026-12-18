// Package accounting serves a world's Claude usage through the production gateway. Start runs a real gateway.Gateway,
// recording into the real ledger of the world's store, in front of a private synthetic upstream. Send is one Claude
// request from a step's peer to the base URL its launch resolved, so when the launch was routed through that gateway
// the ledger holds the usage the Usage service reads back. Both gateway and upstream listen on loopback only, every
// connection either makes is refused unless it is to loopback, and Send reaches nothing but an exact loopback endpoint.
package accounting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	// upstreamListen is where the synthetic upstream listens: an ephemeral loopback port.
	upstreamListen = "127.0.0.1:0"
	// messagesPath is the Messages endpoint a Claude peer calls.
	messagesPath = "/v1/messages"
	// route names the one seat and context of the synthetic route registry.
	route = "journey"
	// requestLimit bounds the body the upstream reads, as the gateway bounds what it forwards.
	requestLimit = 64 << 20
	// errorDetailLimit bounds how much of a refused answer Send reports.
	errorDetailLimit = 4096
	// headerTimeout bounds how long a client may take to send its request headers, as the repository's other servers
	// bound theirs. It never elapses for a client that sends its request.
	headerTimeout = 5 * time.Second
)

// Gateway is the production gateway Start serves, and the synthetic upstream behind it.
type Gateway struct {
	front, back *served
	upstream    *upstream
	ledger      *ledger.Ledger
	transport   *http.Transport
	stop        func() bool
	once        sync.Once
	err         error
}

// Start serves the gateway on gateway.DefaultListen, recording into the ledger of the store os.Getenv locates. BaseURL
// is where it serves. It stops when ctx ends or Close is called.
func Start(ctx context.Context) (*Gateway, error) {
	return start(ctx, os.Getenv, gateway.DefaultListen)
}

// start serves the gateway on listen in front of a new synthetic upstream. The gateway is built as `orrery gateway`
// builds it, over the ledger of the store getenv locates, except that its route registry is one forward seat to the
// upstream and its upstream client reaches loopback only.
func start(ctx context.Context, getenv func(string) string, listen string) (*Gateway, error) {
	storePath, err := store.Path(getenv)
	if err != nil {
		return nil, fmt.Errorf("accounting: %w", err)
	}
	front, err := server.Listen(ctx, listen)
	if err != nil {
		return nil, fmt.Errorf("accounting: gateway: %w", err)
	}
	back, err := server.Listen(ctx, upstreamListen)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("accounting: upstream: %w", err), front.Close())
	}
	led, err := ledger.Open(ctx, ledger.Path(storePath))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("accounting: %w", err), front.Close(), back.Close())
	}
	transport := loopbackTransport()
	upstreamURL := "http://" + back.Addr().String()
	gw, err := gateway.New(gateway.Config{
		Routes:            syntheticRoutes(upstreamURL),
		Ledger:            led,
		Readings:          ledger.NewReader(ledger.Path(storePath)),
		Logger:            slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Client:            &http.Client{Transport: transport, CheckRedirect: lastResponse},
		AnthropicUpstream: upstreamURL,
		Getenv:            getenv,
	})
	if err == nil {
		err = gw.Load(ctx)
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("accounting: %w", err), led.Close(), front.Close(), back.Close())
	}
	g := &Gateway{ledger: led, transport: transport, upstream: new(upstream)}
	g.back = serve(back, g.upstream.handler())
	g.front = serve(front, gw.Handler())
	g.stop = context.AfterFunc(ctx, func() { g.close(context.WithoutCancel(ctx)) })
	return g, nil
}

// Close stops the gateway, if its context has not already, and then the upstream, and closes the ledger. It reports
// every failure either server met and is safe to repeat.
func (g *Gateway) Close(ctx context.Context) error {
	g.stop()
	g.close(ctx)
	return g.err
}

// BaseURL is the URL the gateway serves at, the base URL a launch routed through it is given.
func (g *Gateway) BaseURL() string {
	return "http://" + g.front.ln.Addr().String()
}

// close stops the gateway, waiting for the requests it is serving so that each finishes its ledger row, then the
// upstream, then closes the ledger.
func (g *Gateway) close(ctx context.Context) {
	g.once.Do(func() {
		front := g.front.close(ctx)
		g.transport.CloseIdleConnections()
		back := g.back.close(ctx)
		g.err = errors.Join(front, back, g.upstream.failures(), g.ledger.Close())
	})
}

// syntheticRoutes is a route registry whose one context sends every request through one forward seat to upstreamURL.
// It names no account, so the caller's own credential, which a peer does not send, passes through.
func syntheticRoutes(upstreamURL string) routes {
	return routes{snapshot: store.RoutesSnapshot{Routes: llmroutes.Registry{
		DefaultContext: route,
		Seats:          []llmroutes.Seat{{ID: route, AuthMode: llmroutes.AuthForward, Upstream: upstreamURL}},
		Contexts:       []llmroutes.Context{{ID: route, DefaultSeat: route}},
	}}}
}

// routes is a gateway.RoutesReader that always reads its snapshot.
type routes struct {
	snapshot store.RoutesSnapshot
}

// RoutesSnapshot returns the synthetic snapshot.
func (r routes) RoutesSnapshot(context.Context) (store.RoutesSnapshot, error) {
	return r.snapshot, nil
}

// Send makes one streamed Claude Messages request, as Claude Code makes it, to the gateway at base: model, session in
// metadata.user_id and the X-Claude-Code-Session-Id header, a user message of input bytes and max_tokens output. The
// synthetic upstream counts a token for each byte of the messages and answers with max_tokens output tokens.
//
// base is the ANTHROPIC_BASE_URL a step's launch resolved, so Send trusts no part of it beyond the one shape the world's
// gateway has: http to a loopback IP literal and a port, with no user, path, query or fragment. Any other base, the
// empty one included, is refused before a connection is made. The request goes to the endpoint rebuilt from the parsed
// address, through no proxy and following no redirect, and no error Send returns quotes the base or the address.
//
// The answer is a stream, so the gateway relays it chunked and the final chunk is written only once its handler has
// returned, after it finished the ledger row. Reading the answer to its end therefore waits for the row.
func Send(ctx context.Context, base, session, model string, input, output int) error {
	if session == "" || model == "" || input < 0 || output < 0 {
		return fmt.Errorf("accounting: send needs a session, a model and token counts, got %q %q %d %d",
			session, model, input, output)
	}
	endpoint, err := loopbackEndpoint(base)
	if err != nil {
		return err
	}
	userID, err := json.Marshal(map[string]string{"device_id": "journey-peer", "session_id": session})
	if err != nil {
		return fmt.Errorf("accounting: encode user id: %w", err)
	}
	body, err := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": output,
		"stream":     true,
		"messages":   []map[string]string{{"role": "user", "content": strings.Repeat("x", input)}},
		"metadata":   map[string]string{"user_id": string(userID)},
	})
	if err != nil {
		return fmt.Errorf("accounting: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+messagesPath, bytes.NewReader(body))
	if err != nil {
		return failure("build request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("X-Claude-Code-Session-Id", session)
	transport := loopbackTransport()
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport, CheckRedirect: lastResponse}).Do(req)
	if err != nil {
		return failure("send", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		detail, readErr := io.ReadAll(io.LimitReader(resp.Body, errorDetailLimit))
		if readErr != nil {
			readErr = failure("read refusal", readErr)
		}
		return errors.Join(fmt.Errorf("accounting: gateway answered %d: %s", resp.StatusCode, detail), readErr)
	}
	if _, err = io.Copy(io.Discard, resp.Body); err != nil {
		return failure("read answer", err)
	}
	return nil
}

// loopbackEndpoint returns the endpoint base names when base is exactly http://, a loopback IP literal and a port, and
// nothing more, rebuilt from the parsed address. It refuses any other base without quoting it.
func loopbackEndpoint(base string) (string, error) {
	address, ok := strings.CutPrefix(base, "http://")
	if !ok {
		return "", errors.New("accounting: the base URL is not an http URL")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", errors.New("accounting: the base URL is not a host and port alone")
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return "", errors.New("accounting: the base URL's host is not a loopback IP address")
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", errors.New("accounting: the base URL's port is not a port number")
	}
	return "http://" + net.JoinHostPort(ip.String(), strconv.FormatUint(number, 10)), nil
}

// failure reports a request that failed at stage without quoting where it went, since an HTTP client's errors name the
// URL and a socket's errors name both addresses. It keeps a context error or the system error underneath, which quote
// nothing, and otherwise names only the cause's type.
func failure(stage string, err error) error {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, cause) {
			return fmt.Errorf("accounting: %s: %w", stage, cause)
		}
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Errorf("accounting: %s: %w", stage, errno)
	}
	return fmt.Errorf("accounting: %s failed (%T)", stage, err)
}

// upstream is the synthetic Anthropic the gateway forwards to. It answers each Messages request with a stream that
// reports the requested model, a token for each byte of the messages' text as input and max_tokens as output.
type upstream struct {
	mu   sync.Mutex
	errs []error
}

func (u *upstream) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+messagesPath, u.messages)
	return mux
}

func (u *upstream) messages(w http.ResponseWriter, r *http.Request) {
	req, err := readMessages(http.MaxBytesReader(w, r.Body, requestLimit))
	if err != nil {
		u.fail(err)
		http.Error(w, "malformed Messages request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if err = writeStream(w, req); err != nil {
		u.fail(err)
	}
}

func (u *upstream) fail(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.errs = append(u.errs, err)
}

func (u *upstream) failures() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	return errors.Join(u.errs...)
}

// messagesRequest is what the upstream answers by.
type messagesRequest struct {
	model         string
	input, output int
}

// readMessages decodes the model, max_tokens and the text of each message of a request whose messages are strings.
func readMessages(body io.Reader) (messagesRequest, error) {
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(body).Decode(&fields); err != nil {
		return messagesRequest{}, fmt.Errorf("accounting: upstream: decode request: %w", err)
	}
	var req messagesRequest
	var messages []struct {
		Content string `json:"content"`
	}
	if err := errors.Join(
		json.Unmarshal(fields["model"], &req.model),
		json.Unmarshal(fields["max_tokens"], &req.output),
		json.Unmarshal(fields["messages"], &messages),
	); err != nil {
		return messagesRequest{}, fmt.Errorf("accounting: upstream: decode request fields: %w", err)
	}
	if req.model == "" || req.output < 0 {
		return messagesRequest{}, errors.New("accounting: upstream: no model or negative max_tokens")
	}
	for _, m := range messages {
		req.input += len(m.Content)
	}
	return req, nil
}

// writeStream answers req as Anthropic streams a message: message_start with the model and input tokens, message_delta
// with the output tokens, then message_stop. It flushes before returning so the answer carries no Content-Length.
func writeStream(w http.ResponseWriter, req messagesRequest) error {
	events := []struct {
		kind   string
		fields map[string]any
	}{
		{"message_start", map[string]any{"message": map[string]any{
			"id": "msg_journey", "type": "message", "role": "assistant", "model": req.model, "content": []any{},
			"usage": map[string]int{"input_tokens": req.input, "output_tokens": 0},
		}}},
		{"message_delta", map[string]any{
			"delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": req.output},
		}},
		{"message_stop", map[string]any{}},
	}
	for _, e := range events {
		e.fields["type"] = e.kind
		data, err := json.Marshal(e.fields)
		if err != nil {
			return fmt.Errorf("accounting: upstream: encode %s: %w", e.kind, err)
		}
		if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.kind, data); err != nil {
			return fmt.Errorf("accounting: upstream: write %s: %w", e.kind, err)
		}
	}
	if err := http.NewResponseController(w).Flush(); err != nil {
		return fmt.Errorf("accounting: upstream: flush: %w", err)
	}
	return nil
}

// served is one HTTP server and the listener it serves.
type served struct {
	srv  *http.Server
	ln   net.Listener
	done chan struct{}
	err  error
}

func serve(ln net.Listener, handler http.Handler) *served {
	s := &served{
		srv:  &http.Server{Handler: handler, ReadHeaderTimeout: headerTimeout},
		ln:   ln,
		done: make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		if err := s.srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = fmt.Errorf("accounting: serve %s: %w", ln.Addr(), err)
		}
	}()
	return s
}

// close shuts the server down, waiting for the requests it is serving, waits for Serve to return and closes the
// listener, which a server shut down before Serve started never closes.
func (s *served) close(ctx context.Context) error {
	shutdownErr := s.srv.Shutdown(ctx)
	if shutdownErr != nil {
		shutdownErr = fmt.Errorf("accounting: shut down %s: %w", s.ln.Addr(), shutdownErr)
	}
	<-s.done
	var closeErr error
	if err := s.ln.Close(); !errors.Is(err, net.ErrClosed) && err != nil {
		closeErr = fmt.Errorf("accounting: close %s: %w", s.ln.Addr(), err)
	}
	return errors.Join(shutdownErr, s.err, closeErr)
}

// loopbackTransport is an HTTP transport with no proxy that refuses to connect anywhere but loopback. The check runs on
// the resolved address, so no host name can lead it elsewhere.
func loopbackTransport() *http.Transport {
	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("accounting: dial %s: %w", address, err)
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("accounting: dial %s refused: not loopback", address)
		}
		return nil
	}}
	return &http.Transport{Proxy: nil, DialContext: dialer.DialContext}
}

// lastResponse stops a client at the first response, so no redirect leads it anywhere.
func lastResponse(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}
