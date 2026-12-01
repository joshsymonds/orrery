package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/joshsymonds/orrery/internal/gateway"
)

// The directory an orrery call names in its base URL is the directory of its conversation: a pane in dirAcctAcme, which
// the /home/ada/Work pin holds, or a directory under the billed pin on dirAcctClients.

// directedTarget returns the request target an orrery call about dir makes through base: the messages path under the
// base URL gateway.DirectoryBaseURL gives for dir, as the call's own request line carries it.
func directedTarget(t *testing.T, base, dir string) string {
	t.Helper()

	target, err := url.Parse(gateway.DirectoryBaseURL(base, dir) + "/v1/messages")
	if err != nil {
		t.Fatalf("parse the directed base URL: %v", err)
	}

	return target.RequestURI()
}

// postOwnCall sends one Messages request of plainBody to target through gw, from peer, with the extra headers, and
// returns the gateway's answer.
func postOwnCall(t *testing.T, gw *gateway.Gateway, target, peer string, extra http.Header) *httptest.ResponseRecorder {
	t.Helper()

	req := newProxyRequest(t, http.MethodPost, target, plainBody)
	req.RemoteAddr = peer
	for name, values := range extra {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, req)

	return rec
}

func TestGatewayDirectoryOwnCallsSummaryAccount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		ctx     string
		session string
	}{
		{name: "pane in acme", ctx: "/ctx/main", session: dirAcctAcmePane},
		{name: "directory ahead of the pane's session", ctx: "/ctx/main", session: dirAcctPersonalPane},
		{name: "no context named", ctx: "", session: dirAcctPersonalPane},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
			routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
			gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

			rec := postOwnCall(t, gw, directedTarget(t, fake.url()+tc.ctx, dirAcctAcme), loopbackPeer,
				dirAcctFrom(tc.session))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
			}

			got := onlyRequest(t, fake)
			wantBearer(t, got, dirAcctWorkToken)
			if got.path != "/v1/messages" {
				t.Errorf("upstream path = %q; want /v1/messages, the directory segment removed", got.path)
			}
		})
	}
}

func TestGatewayDirectoryOwnCallsDoneJudgeAccount(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	rec := postOwnCall(t, gw, directedTarget(t, fake.url()+"/ctx/main", dirAcctAcme), loopbackPeer,
		dirAcctFrom(dirAcctPersonalPane))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
	}
	wantBearer(t, onlyRequest(t, fake), dirAcctWorkToken)
}

func TestGatewayDirectoryOwnCallsBilledDoneJudgeNeedsCallerKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		key  string
		want int
	}{
		{name: "with the caller key", key: exampleCallerKey, want: http.StatusOK},
		{name: "without the caller key", want: http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
			routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
			gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

			var extra http.Header
			if tc.key != "" {
				extra = http.Header{patchbayKeyHeader: []string{tc.key}}
			}
			rec := postOwnCall(t, gw, directedTarget(t, fake.url()+"/ctx/main", dirAcctClient), loopbackPeer, extra)
			if rec.Code != tc.want {
				t.Fatalf("status = %d; want %d (body %s)", rec.Code, tc.want, rec.Body)
			}
			if tc.want != http.StatusOK {
				requireNoUpstream(t, fake)
				return
			}

			got := onlyRequest(t, fake)
			wantBearer(t, got, dirAcctBilledKey)
			if v := got.header.Values("X-Api-Key"); len(v) != 0 {
				t.Errorf("upstream got the caller's X-Api-Key %q; want it dropped by the billed seat", v)
			}
		})
	}
}

func TestGatewayDirectoryOwnCallsNonLoopbackPeerRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	extra := http.Header{patchbayKeyHeader: []string{exampleCallerKey}}
	rec := postOwnCall(t, gw, directedTarget(t, fake.url()+"/ctx/main", dirAcctClient), remotePeer, extra)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d; want 403 for a directory segment from a non-loopback peer (body %s)", rec.Code, rec.Body)
	}
	if got := errorTypeOf(t, rec.Body.Bytes()); got != "permission_error" {
		t.Errorf("error type = %q; want permission_error", got)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayDirectoryOwnCallsRelativeDirectoryRefused(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	target := "/dir/" + url.PathEscape("home/ada/Work") + "/ctx/main/v1/messages"
	rec := postOwnCall(t, gw, target, loopbackPeer, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d; want 400 for a directory that is not absolute (body %s)", rec.Code, rec.Body)
	}
	if got := errorTypeOf(t, rec.Body.Bytes()); got != "invalid_request_error" {
		t.Errorf("error type = %q; want invalid_request_error", got)
	}
	requireNoUpstream(t, fake)
}

func TestGatewayDirectoryOwnCallsDirectoryNamesNoContext(t *testing.T) {
	t.Parallel()

	fake := newFakeAnthropic(t, replyWith(t, http.StatusOK))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	gw := newDirAcctGateway(t, routes, fake.url(), newDirAcctClock())

	// The directory's own ctx segment is part of the escaped directory, so the request keeps the default context and
	// the work pin, which holds /home/ada/Work/ctx/acme.
	dir := "/home/ada/Work/ctx/acme"
	rec := postOwnCall(t, gw, directedTarget(t, fake.url()+"/ctx/main", dir), loopbackPeer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200 (body %s)", rec.Code, rec.Body)
	}
	got := onlyRequest(t, fake)
	wantBearer(t, got, dirAcctWorkToken)
	if got.path != "/v1/messages" {
		t.Errorf("upstream path = %q; want /v1/messages", got.path)
	}
}

func TestGatewayDirectoryOwnCallsBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		base string
		dir  string
		want string
	}{
		{
			name: "loopback http with a context",
			base: "http://127.0.0.1:4110/ctx/work", dir: dirAcctAcme,
			want: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2FWork%2Facme/ctx/work",
		},
		{
			name: "localhost",
			base: "http://localhost:4110/ctx/work", dir: dirAcctAcme,
			want: "http://localhost:4110/dir/%2Fhome%2Fada%2FWork%2Facme/ctx/work",
		},
		{
			name: "loopback http with no path",
			base: "http://127.0.0.1:4110", dir: dirAcctAcme,
			want: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2FWork%2Facme",
		},
		{
			name: "loopback http with a query",
			base: "http://127.0.0.1:4110/ctx/work?example=1", dir: dirAcctAcme,
			want: "http://127.0.0.1:4110/dir/%2Fhome%2Fada%2FWork%2Facme/ctx/work?example=1",
		},
		{
			name: "https",
			base: "https://proxy.example.com/ctx/work", dir: dirAcctAcme,
			want: "https://proxy.example.com/ctx/work",
		},
		{
			name: "http on a host that is not loopback",
			base: "http://198.51.100.7:4110/ctx/work", dir: dirAcctAcme,
			want: "http://198.51.100.7:4110/ctx/work",
		},
		{
			name: "empty base URL",
			base: "", dir: dirAcctAcme,
			want: "",
		},
		{
			name: "empty directory",
			base: "http://127.0.0.1:4110/ctx/work", dir: "",
			want: "http://127.0.0.1:4110/ctx/work",
		},
		{
			name: "relative directory",
			base: "http://127.0.0.1:4110/ctx/work", dir: "home/ada/Work",
			want: "http://127.0.0.1:4110/ctx/work",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := gateway.DirectoryBaseURL(tc.base, tc.dir); got != tc.want {
				t.Errorf("DirectoryBaseURL(%q, %q) = %q; want %q", tc.base, tc.dir, got, tc.want)
			}
		})
	}
}
