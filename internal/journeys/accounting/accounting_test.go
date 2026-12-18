package accounting

import (
	"context"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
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
