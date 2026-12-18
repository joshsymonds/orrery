package accounting

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// Start and Send run inside the world's private loopback: Start(ctx) is start(ctx, os.Getenv, gateway.DefaultListen)
// and Send dials the gateway that Start serves there. These tests drive the unexported forms with a private state
// directory and an ephemeral loopback port, so they never open a real user's store or ledger, and never reach a
// gateway serving the real default address.

// privateWorld returns the getenv of a world whose state lives in a fresh directory, and the ledger production derives
// from that world's store path.
func privateWorld(t *testing.T) (getenv func(string) string, ledgerPath string) {
	t.Helper()
	state := t.TempDir()
	getenv = func(key string) string {
		if key == "XDG_STATE_HOME" {
			return state
		}
		return ""
	}
	storePath, err := store.Path(getenv)
	if err != nil {
		t.Fatal(err)
	}
	return getenv, ledger.Path(storePath)
}

// usage is the part of a session total that the routing journey's owner compares.
type usage struct {
	Model                   string
	Requests, Input, Output int64
}

// totalsOf reads the Claude session's totals from the ledger as the Usage service does.
func totalsOf(t *testing.T, ledgerPath, claudeSession string) []usage {
	t.Helper()
	totals, err := ledger.NewReader(ledgerPath).SessionTotals(t.Context(), claudeSession)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]usage, 0, len(totals))
	for _, total := range totals {
		out = append(out, usage{
			Model: total.Model, Requests: total.Requests, Input: total.InputTokens, Output: total.OutputTokens,
		})
	}
	return out
}

// Each send is a Claude request through the production gateway to the private upstream. When send returns, the
// gateway has finished that request's ledger row with the model the upstream reports serving and the requested
// counts, under the Claude session the request names. A session's turns add up, and sessions stay apart.
func TestSendRecordsClaudeUsageThroughTheGateway(t *testing.T) {
	t.Parallel()
	getenv, ledgerPath := privateWorld(t)
	g, err := start(t.Context(), getenv, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := g.Close(context.WithoutCancel(t.Context())); closeErr != nil {
			t.Error(closeErr)
		}
	})
	for _, s := range []struct {
		session, model string
		input, output  int
	}{
		{"claude-a", "fixture-sonnet", 120, 34},
		{"claude-a", "fixture-sonnet", 7, 3},
		{"claude-b", "fixture-haiku", 5, 2},
	} {
		if err = send(t.Context(), g.baseURL(), s.session, s.model, s.input, s.output); err != nil {
			t.Fatalf("send %s: %v", s.session, err)
		}
	}
	for session, want := range map[string][]usage{
		"claude-a": {{"fixture-sonnet", 2, 127, 37}},
		"claude-b": {{"fixture-haiku", 1, 5, 2}},
	} {
		if got := totalsOf(t, ledgerPath, session); !slices.Equal(got, want) {
			t.Errorf("%s totals = %+v, want %+v", session, got, want)
		}
	}
}

// A send that no gateway serves fails, and nothing is recorded for it.
func TestSendFailsOnceTheGatewayIsClosed(t *testing.T) {
	t.Parallel()
	getenv, ledgerPath := privateWorld(t)
	g, err := start(t.Context(), getenv, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := g.baseURL()
	if err = g.Close(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	if err = send(t.Context(), base, "claude-closed", "fixture-sonnet", 1, 1); err == nil {
		t.Fatal("send succeeded with the gateway closed")
	}
	if got := totalsOf(t, ledgerPath, "claude-closed"); len(got) != 0 {
		t.Errorf("closed gateway recorded %+v", got)
	}
}

// endpoint is a test's own loopback HTTP server and the number of connections it has accepted.
type endpoint struct {
	addr  string
	conns atomic.Int64
}

// listenLoopback serves handler on an ephemeral loopback port until the test ends. A connection is counted as it is
// accepted, before any of its request is read, so a send that has returned has been counted if it connected at all.
func listenLoopback(t *testing.T, handler http.Handler) *endpoint {
	t.Helper()
	ln, err := server.Listen(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := &endpoint{addr: ln.Addr().String()}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: headerTimeout,
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				e.conns.Add(1)
			}
		},
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() {
		err := srv.Shutdown(context.WithoutCancel(t.Context()))
		if serveErr := <-served; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		if err != nil {
			t.Error(err)
		}
	})
	return e
}

// A step's base URL comes from its launch's private settings, so send trusts no part of it beyond the one shape the
// world's gateway has: http to a loopback IP literal and port, with no user, path, query or fragment. send reaches
// exactly that endpoint. Any other base is refused before a connection is made, and the refusal quotes nothing of it.
// Every refused base names the test's own endpoint, so a send that wrongly connects is counted and reaches nothing else.
func TestSendReachesOnlyAnExactLoopbackEndpoint(t *testing.T) {
	t.Parallel()
	const secret = "fixture-secret"
	for _, tc := range []struct {
		name  string
		base  func(addr, port string) string
		reach bool
	}{
		{"exact endpoint", func(addr, _ string) string { return "http://" + addr }, true},
		{"no base", func(string, string) string { return "" }, false},
		{"no scheme", func(addr, _ string) string { return addr }, false},
		{"tls", func(addr, _ string) string { return "https://" + addr }, false},
		{"host name", func(_, port string) string { return "http://localhost:" + port }, false},
		{"not loopback", func(_, port string) string { return "http://192.0.2.1:" + port }, false},
		{"credentials", func(addr, _ string) string { return "http://journey:" + secret + "@" + addr }, false},
		{"path", func(addr, _ string) string { return "http://" + addr + "/" + secret }, false},
		{"trailing slash", func(addr, _ string) string { return "http://" + addr + "/" }, false},
		{"query", func(addr, _ string) string { return "http://" + addr + "?seat=" + secret }, false},
		{"fragment", func(addr, _ string) string { return "http://" + addr + "#" + secret }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			answer := new(upstream)
			e := listenLoopback(t, answer.handler())
			_, port, err := net.SplitHostPort(e.addr)
			if err != nil {
				t.Fatal(err)
			}
			base := tc.base(e.addr, port)
			err = send(t.Context(), base, "claude-route", "fixture-sonnet", 3, 2)
			conns := e.conns.Load()
			if tc.reach {
				if err != nil || conns != 1 {
					t.Fatalf("send to the exact endpoint: %v after %d connections, want success after one", err, conns)
				}
				if failures := answer.failures(); failures != nil {
					t.Fatal(failures)
				}
				return
			}
			if err == nil || conns != 0 {
				t.Fatalf("send to %s: %v after %d connections, want a refusal before any", tc.name, err, conns)
			}
			if base != "" && strings.Contains(err.Error(), base) || strings.Contains(err.Error(), secret) ||
				strings.Contains(err.Error(), port) {
				t.Fatalf("refusal of %s quotes the base", tc.name)
			}
		})
	}
}

// An answer that redirects is the answer: send follows it nowhere, fails, and the redirect's target sees nothing.
func TestSendFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	target := listenLoopback(t, new(upstream).handler())
	redirect := listenLoopback(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+target.addr+messagesPath, http.StatusTemporaryRedirect)
	}))
	if err := send(t.Context(), "http://"+redirect.addr, "claude-redirect", "fixture-sonnet", 1, 1); err == nil {
		t.Fatal("send succeeded on a redirect")
	}
	if redirect.conns.Load() != 1 || target.conns.Load() != 0 {
		t.Fatalf("redirect saw %d connections and its target %d, want one and none",
			redirect.conns.Load(), target.conns.Load())
	}
}
