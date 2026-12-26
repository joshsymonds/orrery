package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/joshsymonds/orrery/internal/accountroute"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/llmroutes"
	"github.com/joshsymonds/orrery/internal/store"
)

// requestLimitBytes caps the request body the gateway holds in memory: 64 MiB. The body is buffered whole so it can be
// replayed upstream, so an unbounded read would be an out-of-memory kill any caller could ask for.
const requestLimitBytes = 64 << 20

// streamChunkBytes is the read size of the response copy loop. Every chunk is written and flushed as it arrives, so
// this bounds latency, not throughput.
const streamChunkBytes = 32 << 10

// Error types from Anthropic's own taxonomy. A failure the gateway originates is described in the vocabulary a client
// already knows, so that it never has to learn a type of the gateway's invention.
const (
	errorTypeAPI            = "api_error"
	errorTypeAuthentication = "authentication_error"
	errorTypeInvalidRequest = "invalid_request_error"
	errorTypeNotFound       = "not_found_error"
	errorTypePermission     = "permission_error"
)

// The messages a refusal's body carries. They are fixed strings, so a body never echoes what the caller or the upstream
// sent. The detail of a failure goes to the gateway's log instead.
const (
	msgRegistryNotLoaded = "gateway: the route registry has not been read yet"
	msgBodyUnreadable    = "gateway: the request body could not be read"
	msgContextUnknown    = "gateway: the request names a context the route registry does not define"
	msgRegistryInvalid   = "gateway: the route registry names a seat it does not define"
	msgAccountUnresolved = "gateway: the account the request runs on could not be resolved"
	msgDirectoryPeer     = "gateway: the directory path is honored only from a loopback peer"
	msgDirectoryInvalid  = "gateway: the directory path names no absolute directory"
	msgSeatNotForwarded  = "gateway: the seat the request resolved to is not served yet"
	msgCallerKeyRefused  = "gateway: the request does not present the caller key the seat requires"
	msgSeatUpstreamBad   = "gateway: the seat's upstream is not an absolute http or https URL"
	msgAPIKeyUnavailable = "gateway: the seat's API key could not be read"
	msgAccountNoToken    = "gateway: the default account has no token"
	msgRequestBuild      = "gateway: the upstream request could not be built"
	msgUpstreamFailed    = "gateway: the upstream request failed"
)

// fallbackErrorBody is returned when the error envelope itself fails to encode, which keeps the caller's contract of
// Anthropic-shaped JSON even then.
const fallbackErrorBody = `{"type":"error","error":{"type":"api_error","message":"gateway: internal error"}}`

// errRegistryNotLoaded is what a request is refused with before Load has read the route registry.
var errRegistryNotLoaded = errors.New("gateway: the route registry has not been read yet")

// errBuildRequest marks a failure to build the upstream request, which is the gateway's own fault rather than the
// upstream's.
var errBuildRequest = errors.New("gateway: build upstream request")

// errorEnvelope is the Anthropic error wire shape.
type errorEnvelope struct {
	Type  string       `json:"type"`
	Error errorPayload `json:"error"`
}

// errorPayload is the detail object inside an Anthropic error.
type errorPayload struct {
	Type    string            `json:"type"`
	Message string            `json:"message"`
	Details map[string]string `json:"details,omitempty"`
}

// ServeHTTP serves one request from the route registry current at admission. The context its path names and
// the seat that context chooses for its model and subagent identity answer it. A leading /dir/<escaped> segment names
// the request's directory, honored from a loopback peer only, and the request continues without it.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	capture := &answerCapture{
		ResponseWriter: w,
		clock:          g.clock,
		attempt: ledger.Attempt{
			Kind:      "preflight",
			StartedMS: g.clock.Now().UnixMilli(),
			Failure:   "routing",
			Usage:     "missing",
		},
	}
	defer g.complete(r.Context(), capture)
	bound, ok := g.bindPathDirectory(capture, r)
	if !ok {
		return
	}
	g.serve(capture, bound)
}

// serve serves a request whose leading directory segment, if it had one, is bound to its context. See ServeHTTP.
func (g *Gateway) serve(w *answerCapture, r *http.Request) {
	if g.snapshot.Load() == nil {
		g.abort(r.Context(), w, http.StatusServiceUnavailable, errorTypeAPI, msgRegistryNotLoaded, errRegistryNotLoaded)
		return
	}

	// For HTTP/1, net/http can detect a disconnected caller while we wait
	// only once it has finished reading the request body.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, requestLimitBytes))
	if err != nil {
		g.abort(r.Context(), w, readFailureStatus(err), errorTypeAPI, msgBodyUnreadable,
			fmt.Errorf("gateway: read request body: %w", err))
		return
	}

	if err = g.admission.Acquire(r.Context(), 1); err != nil {
		w.attempt.Kind, w.attempt.Failure = "admission", "cancel"
		return
	}
	defer g.admission.Release(1)

	// Load never clears a snapshot. Use the latest routes after the wait.
	snap := g.snapshot.Load()
	name, rest := SplitContext(r.URL.EscapedPath())
	w.countTokens = rest == messagesCountPath
	w.model = requestModel(body)
	res, err := Resolve(snap.Routes, name, w.model, observeSubagent(r.Header))
	if err != nil {
		w.identify(body)
		g.refuseResolution(r.Context(), w, err)
		return
	}

	res, place, err := g.routeRequest(r, snap, body, res)
	if err != nil {
		w.identify(body)
		g.abort(r.Context(), w, http.StatusServiceUnavailable, errorTypeAPI, msgAccountUnresolved, err)
		return
	}

	g.serveResolved(w, r, snap, res, place, body)
}

func (g *Gateway) serveResolved(
	w *answerCapture,
	r *http.Request,
	snap *store.RoutesSnapshot,
	res Resolution,
	place placement,
	body []byte,
) {
	// An account pin is judged before the seat is served, so that a pin no loopback peer makes, or one that names no
	// stored account or a seat other than forward, is refused before anything is sent upstream. A refused pin is empty
	// and sends no account's token, so the request is recorded under the caller's own account.
	pin, pinRefused := pinnedToken(r, res.Seat, snap.AccountTokens)

	// A request that resolved to its seat is recorded in the ledger, including one the gateway refuses below: its row is
	// started before anything is sent upstream, and finished once the answer is served. The answer goes through capture,
	// which keeps it so that its usage can be read.
	ledgerCtx := context.WithoutCancel(r.Context())
	capture := w
	capture.resolved = true
	capture.route(res)
	capture.record = g.startRecord(ledgerCtx, r.Header, body, res, place, pin, snap, capture.attempt)

	if pinRefused != nil {
		g.abort(r.Context(), capture, pinRefused.status, pinRefused.errType, pinRefused.message, pinRefused.err)
		return
	}

	// An inject or sigv4 seat spends the household key, so a request to one must present the caller key before anything
	// is read or sent upstream. A forward seat spends the caller's own credential and needs no key.
	if res.Seat.AuthMode != llmroutes.AuthForward {
		if keyErr := g.checkCallerKey(r); keyErr != nil {
			g.abort(r.Context(), capture, http.StatusUnauthorized, errorTypeAuthentication, msgCallerKeyRefused, keyErr)
			return
		}

		var servable bool
		if body, servable = g.threadServable(r.Context(), capture, res.SeatID, body); !servable {
			return
		}
	}

	switch res.Seat.AuthMode {
	case llmroutes.AuthForward, llmroutes.AuthInject:
		// The seat's rewrites (its model, speed and cache control) apply to the body before it is sent, so that the
		// upstream receives the rewritten request. An inject seat's model is the one the request is rewritten to: an
		// upstream such as the Codex translator knows the seat's model id, not the selector the caller named.
		rewritten, failure := rewriteBody(body, res.Seat)
		if failure != nil {
			g.abort(r.Context(), capture, failure.status, failure.errType, failure.message, failure.err)
			return
		}
		if res.Seat.AuthMode == llmroutes.AuthInject {
			g.inject(capture, r, res.Seat, rewritten)
			return
		}
		g.forward(capture, r, res.Seat, place.account, snap.AccountTokens, pin, rewritten)
	case llmroutes.AuthSigV4:
		g.bedrock(capture, r, res.Seat, body)
	default:
		g.abort(r.Context(), capture, http.StatusNotImplemented, errorTypeAPI, msgSeatNotForwarded,
			fmt.Errorf("%w: seat %q authenticates with %s", errNotImplemented, res.SeatID, res.Seat.AuthMode))
	}
}

// routeRequest returns the seat a request is served through and where the request is placed: the directory it resolves
// to, the account that directory uses with the pin that holds it, and the account the request runs on. A forward request
// with no header pin runs on the account the owner's standing answer names, or on the account a failover chooses, when
// its resolved account is limited (limitPlacement). A forward seat is served through the seat of its account when that
// account is billed, since a billed account holds no token to send. A request that pins an account itself keeps its
// forward seat, since the pinned account is the one it runs on. Any other request keeps the seat its context chose. A
// failed directory read or a billed seat the registry does not define is an error.
func (g *Gateway) routeRequest(
	r *http.Request,
	snap *store.RoutesSnapshot,
	body []byte,
	res Resolution,
) (Resolution, placement, error) {
	dir, err := g.requestDirectory(r, snap, body)
	if err != nil {
		return res, placement{}, err
	}
	route := accountroute.Resolve(snap.Pins, snap.Default, dir)
	place := placement{directory: dir, route: route, account: route.Account}
	pinned := len(r.Header.Values(accountPinHeader)) > 0
	if res.Seat.AuthMode == llmroutes.AuthForward && !pinned {
		place = g.limitPlacement(snap, place)
	}

	acct := snap.Accounts[place.account]
	if res.Seat.AuthMode != llmroutes.AuthForward || acct.Kind != store.KindBilled || pinned {
		return res, place, nil
	}

	served, err := servedBy(snap.Routes, res, acct.Seat)
	if err != nil {
		return res, place, err
	}

	return served, place, nil
}

// forward sends the request to the upstream a forward seat reaches and relays the upstream's answer. The caller's own
// credential passes through untouched unless an account is named, whose token replaces it: the account the request
// pinned, when it pinned one, and otherwise the account its directory resolves to.
func (g *Gateway) forward(
	w http.ResponseWriter,
	r *http.Request,
	seat llmroutes.Seat,
	account string,
	tokens map[string]string,
	pin string,
	body []byte,
) {
	token := pin
	if token == "" {
		contextToken, err := accountToken(account, tokens)
		if err != nil {
			g.abort(r.Context(), w, http.StatusInternalServerError, errorTypeAPI, msgAccountNoToken, err)
			return
		}
		token = contextToken
	}

	g.exchange(w, r, seat, g.upstream, token, body)
}

// inject sends the request to the upstream the inject seat names, with the API key the seat's key file holds in place
// of the caller's credential. The key file is read for this request, so that a rotated key takes effect at once, and
// the fingerprint of the key read is recorded in the ledger when it differs from the one last recorded for the seat.
func (g *Gateway) inject(w http.ResponseWriter, r *http.Request, seat llmroutes.Seat, body []byte) {
	key, err := readAPIKey(g.getenv, seat.APIKeyEnvFile)
	if err != nil {
		g.abort(r.Context(), w, http.StatusInternalServerError, errorTypeAPI, msgAPIKeyUnavailable, err)
		return
	}
	g.recordSeatKey(context.WithoutCancel(r.Context()), seat.ID, key)

	upstream, err := url.Parse(seat.Upstream)
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") || upstream.Host == "" {
		g.abort(r.Context(), w, http.StatusInternalServerError, errorTypeAPI, msgSeatUpstreamBad,
			fmt.Errorf("gateway: seat %q upstream %q is not an absolute http or https URL", seat.ID, seat.Upstream))
		return
	}

	g.exchange(w, r, seat, upstream, key, body)
}

// exchange sends the request to base with bearer as the credential the seat pays with, then relays the upstream's
// answer. A failure to build the request is the gateway's own fault; any other failure is the upstream's.
func (g *Gateway) exchange(
	w http.ResponseWriter,
	r *http.Request,
	seat llmroutes.Seat,
	base *url.URL,
	bearer string,
	body []byte,
) {
	resp, err := g.send(w, r, seat, base, bearer, body)
	if errors.Is(err, errBuildRequest) {
		g.abort(r.Context(), w, http.StatusInternalServerError, errorTypeAPI, msgRequestBuild, err)
		return
	}
	if err != nil {
		g.abort(r.Context(), w, http.StatusBadGateway, errorTypeAPI, msgUpstreamFailed, err)
		return
	}
	defer resp.Body.Close()

	g.relay(r.Context(), w, resp)
}

// accountToken returns the token of account, or the empty string when account is "", the caller's own login. It refuses
// an account with no token, rather than falling back to the caller's credential.
func accountToken(account string, tokens map[string]string) (string, error) {
	if account == "" {
		return "", nil
	}

	token, ok := tokens[account]
	if !ok || token == "" {
		return "", fmt.Errorf("gateway: account %q has no token in the route registry", account)
	}

	return token, nil
}

// send builds the request a seat sends upstream and sends it: the base URL's scheme and host, the path the caller named
// after its context, the caller's method, query and body, and the caller's headers without the caller key or the
// account pin. The seat's stripped betas are removed from the anthropic-beta header. When bearer is set, the caller's
// Authorization and x-api-key are replaced by it.
//
// The target is a copy of base, so no part of the caller's request can change its scheme or host. The path after the
// context is set as both the decoded path and the escaped path, so an escaped byte reaches the upstream as it arrived.
// The request is built on base's own URL and a fixed method, and the caller's method and the target are assigned to it,
// so the caller's method is never handed to the constructor.
//
// The request is built and sent in one function, so that the request the client sends is the one this function built.
// It returns an error wrapping errBuildRequest when the request cannot be built, and any other error is the upstream's.
func (g *Gateway) send(
	w http.ResponseWriter,
	r *http.Request,
	seat llmroutes.Seat,
	base *url.URL,
	bearer string,
	body []byte,
) (*http.Response, error) {
	_, rest := SplitContext(r.URL.EscapedPath())
	path, err := url.PathUnescape(rest)
	if err != nil {
		return nil, fmt.Errorf("%w: unescape the request path: %w", errBuildRequest, err)
	}

	target := *base
	target.Path = strings.TrimSuffix(base.Path, "/") + path
	target.RawPath = strings.TrimSuffix(base.EscapedPath(), "/") + rest
	target.RawQuery = r.URL.RawQuery

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBuildRequest, err)
	}
	req.Method = r.Method
	req.URL = &target

	// The answer is asked for uncompressed, whatever the caller accepts, because the ledger reads its model and usage
	// from the bytes the caller is sent, and a compressed answer names neither.
	copyHeader(req.Header, r.Header,
		droppedHeaders(r.Header, headerContentLength, headerAcceptEncoding, patchbayKeyHeader, accountPinHeader))
	req.Header.Set(headerAcceptEncoding, encodingIdentity)
	stripBetaHeader(req.Header, seat.StripBetas)
	if bearer != "" {
		applyAuth(req.Header, bearer)
	}

	g.dispatch(r.Context(), w)
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gateway: upstream request failed: %w", err)
	}

	return resp, nil
}

// relay copies the upstream's answer to the caller, flushing each chunk as it arrives so that a streamed turn reaches
// the caller as it is produced.
func (g *Gateway) relay(ctx context.Context, w http.ResponseWriter, resp *http.Response) {
	copyHeader(w.Header(), resp.Header, droppedHeaders(resp.Header))
	w.WriteHeader(resp.StatusCode)

	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, streamChunkBytes)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				g.logger.WarnContext(ctx, "client went away mid-stream", slog.Any("error", err))
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}

		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				if c, ok := w.(*answerCapture); ok {
					c.transport = true
				}
				g.logger.WarnContext(ctx, "upstream stream ended early", slog.Any("error", readErr))
			}
			return
		}
	}
}

// refuseResolution answers a request whose context or seat did not resolve. A context the registry does not define is
// a 404, as Anthropic answers an unknown resource. A registry that names a seat it does not define is the gateway's own
// fault, and is a 500.
func (g *Gateway) refuseResolution(ctx context.Context, w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNoContext) {
		g.abort(ctx, w, http.StatusNotFound, errorTypeNotFound, msgContextUnknown, err)
		return
	}

	g.abort(ctx, w, http.StatusInternalServerError, errorTypeAPI, msgRegistryInvalid, err)
}

// abort answers a failure the gateway originated, in Anthropic's error shape, and logs it. The body carries only the
// fixed message, and err is logged for the operator. An upstream's own error is never answered here: it is relayed
// untouched.
func (g *Gateway) abort(
	ctx context.Context,
	w http.ResponseWriter,
	status int,
	errType, message string,
	err error,
) {
	if c, ok := w.(*answerCapture); ok && message == msgUpstreamFailed {
		c.transport = true
	}
	w.Header().Set(headerContentType, "application/json")
	w.WriteHeader(status)

	if _, writeErr := w.Write(typedErrorBody(errType, message)); writeErr != nil {
		g.logger.WarnContext(ctx, "client went away before the error reached it", slog.Any("error", writeErr))
	}
	g.logger.WarnContext(ctx, "gateway error", slog.Int("status", status), slog.Any("error", err))
}

// typedErrorBody renders a failure the gateway originated as Anthropic-format error JSON.
func typedErrorBody(errType, message string) []byte {
	body, marshalErr := json.Marshal(errorEnvelope{
		Type:  "error",
		Error: errorPayload{Type: errType, Message: message},
	})
	if marshalErr != nil {
		return []byte(fallbackErrorBody)
	}

	return body
}

// readFailureStatus reports the status a failed body read deserves. A caller that sent more than the gateway holds is
// told exactly that; any other read failure is a request the caller cut short.
func readFailureStatus(err error) int {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return http.StatusRequestEntityTooLarge
	}

	return http.StatusBadRequest
}

// requestModel is the model a request names in its body. A body that names none, or is not a JSON object, names no
// model, so its request takes its context's default seat and the upstream judges the body itself.
func requestModel(body []byte) string {
	var probe struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return ""
	}

	return probe.Model
}
