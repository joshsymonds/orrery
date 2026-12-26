package gateway_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/gateway"
)

// unreachableUpstream is an upstream URL no listener can hold: a dial of port 0 is refused at once. A port a test
// frees and dials again is not down on a machine running other tests, since another process may bind it in between
// and answer 200 where the test wants the gateway's 502.
const unreachableUpstream = "http://127.0.0.1:0"

// The caller's credentials and the account token are invented. accountGrant stands for the token the registry stores
// for example-account.
const (
	callerAuthorization = "Bearer example-caller-login"
	callerKeyHeader     = "example-caller-key"
	accountGrant        = "example-account-grant"
	forwardBody         = `{"model":"model-two","max_tokens":16,"messages":[]}`
	upstreamReply       = `{"id":"example-message"}`
)

// defaultAdmissionBound is how many requests a gateway whose Config names no Capacity serves at once.
const defaultAdmissionBound = 34

// configuredAdmissionBound is the Capacity the admission test configures, below the default.
const configuredAdmissionBound = 1

func TestGatewayRoutesForwardPassesPathQueryBodyAndCredential(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusCreated))
	gw := newGateway(t, routesWithTokens(nil), fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/v1/messages?beta=true", forwardBody)
	req.Header.Set("Authorization", callerAuthorization)
	req.Header.Set("X-Api-Key", callerKeyHeader)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	got := onlyRequest(t, fake)
	if got.method != http.MethodPost || got.path != "/v1/messages" || got.query != "beta=true" {
		t.Errorf("upstream got %s %s?%s; want POST /v1/messages?beta=true", got.method, got.path, got.query)
	}
	if string(got.body) != forwardBody {
		t.Errorf("upstream got body %q; want the caller's %q", got.body, forwardBody)
	}
	if v := got.header.Get("Authorization"); v != callerAuthorization {
		t.Errorf("upstream Authorization = %q; want the caller's %q", v, callerAuthorization)
	}
	if v := got.header.Get("X-Api-Key"); v != callerKeyHeader {
		t.Errorf("upstream X-Api-Key = %q; want the caller's %q", v, callerKeyHeader)
	}
	if rec.Code != http.StatusCreated || rec.Body.String() != upstreamReply {
		t.Errorf("caller got %d %q; want the upstream's 201 and body", rec.Code, rec.Body.String())
	}
}

func TestGatewayRoutesForwardNamedContextStripsPrefix(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := routesWithTokens(map[string]string{"example-account": accountGrant})
	gw := newGateway(t, routes, fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/ctx/work/v1/messages?beta=true", forwardBody)
	gw.ServeHTTP(httptest.NewRecorder(), req)

	got := onlyRequest(t, fake)
	if got.path != "/v1/messages" || got.query != "beta=true" {
		t.Errorf("upstream got path %q query %q; want /v1/messages and beta=true", got.path, got.query)
	}
}

func TestGatewayRoutesForwardDropsHopByHopHeaders(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "X-Example-Upstream-Hop")
		w.Header().Set("X-Example-Upstream-Hop", "1")
		w.Header().Set("Keep-Alive", "timeout=5")
		w.Header().Set("X-Example-Kept", "yes")
		w.WriteHeader(http.StatusOK)
	})
	gw := newGateway(t, routesWithTokens(nil), fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/v1/messages", forwardBody)
	req.Header.Set("Connection", "X-Example-Caller-Hop")
	req.Header.Set("X-Example-Caller-Hop", "1")
	req.Header.Set("Keep-Alive", "timeout=5")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	got := onlyRequest(t, fake)
	if v := got.header.Get("X-Example-Caller-Hop"); v != "" {
		t.Errorf("upstream got the caller's hop-by-hop header %q; want it dropped", v)
	}
	if v := got.header.Get("Keep-Alive"); v != "" {
		t.Errorf("upstream got the caller's Keep-Alive %q; want it dropped", v)
	}
	if v := got.header.Get("Anthropic-Version"); v != "2023-06-01" {
		t.Errorf("upstream Anthropic-Version = %q; want the caller's end-to-end header kept", v)
	}
	for _, name := range []string{"Connection", "Keep-Alive", "X-Example-Upstream-Hop"} {
		if v := rec.Header().Get(name); v != "" {
			t.Errorf("caller got the upstream's hop-by-hop header %s = %q; want it dropped", name, v)
		}
	}
	if v := rec.Header().Get("X-Example-Kept"); v != "yes" {
		t.Errorf("caller X-Example-Kept = %q; want the upstream's end-to-end header relayed", v)
	}
}

func TestGatewayRoutesForwardUnknownContextIs404(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newGateway(t, routesWithTokens(nil), fake.url(), discardLogger())

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, newProxyRequest(t, http.MethodPost, "/ctx/missing/v1/messages", forwardBody))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d; want 404 for a context the registry does not define", rec.Code)
	}
	if got := errorTypeOf(t, rec.Body.Bytes()); got != "not_found_error" {
		t.Errorf("error type = %q; want not_found_error", got)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayRoutesForwardLoadFailureAnswers503(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := fakeRoutes{err: errors.New("example registry unreadable")}
	gw := newUnloadedGateway(t, routes, fake.url(), discardLogger())

	if err := gw.Load(t.Context()); err == nil {
		t.Fatal("Load() = nil; want the failed read's error")
	}

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, newProxyRequest(t, http.MethodPost, "/v1/messages", forwardBody))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d; want 503 until a registry read has succeeded", rec.Code)
	}
	if got := errorTypeOf(t, rec.Body.Bytes()); got != "api_error" {
		t.Errorf("error type = %q; want api_error", got)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayRoutesForwardRefusesSeatWithoutForward(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		body    string
		headers map[string]string
	}{
		{name: "model binding", body: `{"model":"model-one"}`},
		{
			name: "subagent agent type",
			body: forwardBody,
			headers: map[string]string{
				"X-Claude-Code-Agent-Id":   "example-agent",
				"X-Claude-Code-Agent-Type": "explorer",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
			gw := newGateway(t, routesWithTokens(nil), fake.url(), discardLogger())

			req := newProxyRequest(t, http.MethodPost, "/v1/messages", tc.body)
			for name, value := range tc.headers {
				req.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()
			gw.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d; want 401 for an inject seat the caller key does not admit", rec.Code)
			}
			requireNoUpstream(t, fake)
		})
	}
}

// TestGatewayRoutesAdmission fills every slot and queues both handler paths in a known order.
func TestGatewayRoutesAdmission(t *testing.T) {
	t.Parallel()
	if gateway.DefaultCapacity != defaultAdmissionBound {
		t.Errorf("DefaultCapacity = %d; want %d", gateway.DefaultCapacity, defaultAdmissionBound)
	}
	for _, tc := range []struct {
		name     string
		capacity int
		bound    int
	}{
		{name: "no capacity takes the default", capacity: 0, bound: defaultAdmissionBound},
		{name: "a configured capacity", capacity: configuredAdmissionBound, bound: configuredAdmissionBound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				requireAdmissionBound(t, tc.capacity, tc.bound)
			})
		})
	}
}

// admissionTransport holds each upstream request until the test supplies its result.
type admissionTransport struct {
	arrivals chan string
	release  chan error
}

func (a admissionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	a.arrivals <- r.URL.Path
	if err := <-a.release; err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(upstreamReply))}, nil
}

func requireAdmissionBound(t *testing.T, capacity, bound int) {
	t.Helper()
	upstream := admissionTransport{make(chan string, bound+5), make(chan error)}
	releaseAll := sync.OnceFunc(func() { close(upstream.release) })
	defer releaseAll()
	gw, err := gateway.New(gateway.Config{
		Routes: routesWithTokens(nil), Ledger: fakeRecorder{}, Client: &http.Client{Transport: upstream},
		Logger: discardLogger(), Capacity: capacity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = gw.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	handler := gw.Handler()
	send := func(ctx context.Context, method, path string) <-chan int {
		req := httptest.NewRequestWithContext(ctx, method, path, nil)
		done := make(chan int, 1)
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			done <- w.Code
		}()
		synctest.Wait()
		select {
		case status := <-done:
			t.Fatalf("%s %s returned %d while the upstream was held", method, path, status)
		default:
		}
		return done
	}
	ctx := t.Context()
	for range bound {
		send(ctx, http.MethodPost, "/v1/messages")
	}
	if got := len(upstream.arrivals); got != bound {
		t.Fatalf("upstream got %d requests, want %d", got, bound)
	}
	for range bound {
		<-upstream.arrivals
	}

	model := send(ctx, http.MethodGet, "/v1/models/example")
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	canceled := send(waiting, http.MethodPost, "/v1/messages")
	canceledList := send(waiting, http.MethodGet, "/v1/models")
	missing := send(ctx, http.MethodPost, "/ctx/missing/v1/messages")
	last := send(ctx, http.MethodPost, "/v1/messages")
	if len(upstream.arrivals) != 0 {
		t.Fatal("a queued request reached the upstream while full")
	}
	cancel()
	synctest.Wait()
	if len(canceled) != 1 || len(canceledList) != 1 || len(upstream.arrivals) != 0 {
		t.Fatal("canceled requests did not leave the queue before a slot opened")
	}

	// A transport error releases one slot. The oldest waiter gets it, then a
	// local routing error must pass it on without dispatching the canceled calls.
	upstream.release <- errors.New("upstream failed")
	synctest.Wait()
	if len(upstream.arrivals) != 1 || <-upstream.arrivals != "/v1/models/example" || len(missing) != 0 ||
		len(last) != 0 {
		t.Fatal("model request did not get the first free slot alone")
	}
	releaseAll()
	synctest.Wait()
	if len(upstream.arrivals) != 1 || <-upstream.arrivals != "/v1/messages" {
		t.Fatal("expected one dispatch after cancellation and routing failure")
	}
	if <-model != http.StatusOK || <-missing != http.StatusNotFound || <-last != http.StatusOK {
		t.Fatal("expected successful model and message requests around a missing context")
	}
}

// TestGatewayRefusesNegativeCapacity: New refuses a Config whose Capacity is negative.
func TestGatewayRefusesNegativeCapacity(t *testing.T) {
	t.Parallel()
	_, err := gateway.New(gateway.Config{Routes: routesWithTokens(nil), Ledger: fakeRecorder{}, Capacity: -1})
	if err == nil || !strings.Contains(err.Error(), "Config.Capacity -1 is negative") {
		t.Errorf("New with Capacity -1 = %v; want the negative capacity refused", err)
	}
}

func TestGatewayAccountForwardSendsContextAccountToken(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := routesWithDefault("example-account", map[string]string{"example-account": accountGrant})
	gw := newGateway(t, routes, fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/ctx/work/v1/messages", forwardBody)
	req.Header.Set("Authorization", callerAuthorization)
	req.Header.Set("X-Api-Key", callerKeyHeader)
	gw.ServeHTTP(httptest.NewRecorder(), req)

	got := onlyRequest(t, fake)
	authorization := got.header.Values("Authorization")
	if len(authorization) != 1 || authorization[0] != "Bearer "+accountGrant {
		t.Errorf("upstream Authorization = %q; want only the account's bearer token", authorization)
	}
	if keys := got.header.Values("X-Api-Key"); len(keys) != 0 {
		t.Errorf("upstream got the caller's X-Api-Key %q; want it removed", keys)
	}
}

func TestGatewayAccountForwardUnsetAccountPassesCallerCredential(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := routesWithTokens(map[string]string{"example-account": accountGrant})
	gw := newGateway(t, routes, fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/v1/messages", forwardBody)
	req.Header.Set("Authorization", callerAuthorization)
	req.Header.Set("X-Api-Key", callerKeyHeader)
	gw.ServeHTTP(httptest.NewRecorder(), req)

	got := onlyRequest(t, fake)
	authorization := got.header.Values("Authorization")
	if len(authorization) != 1 || authorization[0] != callerAuthorization {
		t.Errorf("upstream Authorization = %q; want the caller's %q, as the context names no account",
			authorization, callerAuthorization)
	}
	if v := got.header.Get("X-Api-Key"); v != callerKeyHeader {
		t.Errorf("upstream X-Api-Key = %q; want the caller's %q, as the context names no account", v, callerKeyHeader)
	}
}

func TestGatewayAccountForwardMissingTokenRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	gw := newGateway(t, routesWithDefault("example-account", nil), fake.url(), discardLogger())

	req := newProxyRequest(t, http.MethodPost, "/ctx/work/v1/messages", forwardBody)
	req.Header.Set("Authorization", callerAuthorization)
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d; want 500 for an account with no token", rec.Code)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayAccountForwardKeepsTokenOutOfErrorsAndLogs(t *testing.T) {
	t.Parallel()

	deadURL := unreachableUpstream

	logs := &bytes.Buffer{}
	routes := routesWithDefault("example-account", map[string]string{"example-account": accountGrant})
	gw := newGateway(t, routes, deadURL, slog.New(slog.NewTextHandler(logs, nil)))

	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, newProxyRequest(t, http.MethodPost, "/ctx/work/v1/messages", forwardBody))

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d; want 502 for an upstream that is down", rec.Code)
	}
	if strings.Contains(rec.Body.String(), accountGrant) {
		t.Errorf("caller's response body carries the account token: %q", rec.Body.String())
	}
	if logs.Len() == 0 {
		t.Fatal("the failed upstream request was not logged")
	}
	if strings.Contains(logs.String(), accountGrant) {
		t.Errorf("gateway log carries the account token: %q", logs.String())
	}
}
