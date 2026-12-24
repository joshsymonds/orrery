package gateway_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestUsageSourcesGateway(t *testing.T) {
	t.Parallel()
	t.Run("BilledSeat", func(t *testing.T) {
		t.Parallel()
		start, finish := sourceRequest(t, dirAcctClientPane, "", dirAcctBilledKey)
		checkSource(t, start, dirAcctBilledSeat, ledger.StoredBilled, dirAcctBilledID)
		checkWindows(t, finish, "claude 7d - 7d utilization=0.4 reset=none status=")
	})
	t.Run("ActualSubscription", func(t *testing.T) {
		t.Parallel()
		// A loopback limit probe pins a subscription other than the default.
		start, finish := sourceRequest(t, "", dirAcctAcmeID, dirAcctAcmeToken)
		checkSource(t, start, "example-forward", ledger.StoredSubscription, dirAcctAcmeID)
		checkWindows(t, finish, "claude 7d - 7d utilization=0.4 reset=none status=")

		f := newFailoverFixture(t, failoverLimit("work-1", "5h", 600),
			failoverHeadroom("work-2", "5h", 0.6), failoverHeadroom("work-3", "5h", 0.2))
		if f.serve(failoverSessionW1, "") != bearer("work-3") {
			t.Fatal("unexpected failover credential")
		}
		moved, done := requireOneStartAndFinish(t, f.ledger)
		if moved.ResolvedAccount != "work-1" || moved.Reason == "" || done.id != 1 {
			t.Fatal("expected one completed failover from work-1")
		}
		checkSource(t, moved, "alpha", ledger.StoredSubscription, "work-3")
	})
	t.Run("SharedSeatUnknown", func(t *testing.T) {
		t.Parallel()
		body := ledgerBody(t, "chatgpt/astra", claudeUserID(t, dirLedgerCaller, dirLedgerSession))
		start, finish := codexRequest(t, body, sourceAnswer, map[string]string{
			"Chatgpt-Account-Id": dirAcctDefaultID, "X-Codex-Account-ID": dirAcctDefaultID,
			"X-Codex-Primary-Used-Percent": "0",
		})
		if rowAccount(start) != dirLedgerCaller || start.ResolvedAccount != dirAcctDefaultID {
			t.Fatal("expected caller spend fallback despite a resolved default")
		}
		checkSource(t, start, "example-bravo", "", "")
		checkWindows(t, finish, "codex primary - codex-primary utilization=0 reset=none status=")
		checkUsageTotals(t, finish, 25, 1, 10, 0, 0, 244_000)
	})
	t.Run("MixedWindows", func(t *testing.T) {
		t.Parallel()
		_, finish := codexRequest(t, astraBody, sourceAnswer, map[string]string{
			"Anthropic-Ratelimit-Unified-5h-Utilization":    "0",
			"Anthropic-Ratelimit-Unified-7d-Status":         "rejected",
			"Anthropic-Ratelimit-Unified-7d_oi-Utilization": "0.21",
			"X-Codex-Primary-Window-Minutes":                "10080", "X-Codex-Primary-Used-Percent": "100",
			"X-Codex-Primary-Reset-At": "1800005000", "X-Codex-Primary-Reset-After-Seconds": "2",
			"X-Codex-Secondary-Window-Minutes": "300", "X-Codex-Secondary-Used-Percent": "12",
		})
		checkWindows(t, finish,
			"claude 5h - 5h utilization=0 reset=none status=",
			"claude 7d - 7d utilization=none reset=none status=rejected",
			"claude 7d_oi - 7d_oi utilization=0.21 reset=none status=",
			"codex primary 604800 codex-primary-10080m utilization=1 reset=1800005000 status=",
			"codex secondary 18000 codex-secondary-300m utilization=0.12 reset=none status=")
		checkUsageTotals(t, finish, 25, 1, 10, 0, 0, 244_000)
	})
	t.Run("ChangedDuration", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct{ minutes, seconds, suffix string }{
			{"300", "18000", "-300m"}, {"45", "2700", "-45m"}, {"0", "-", ""},
			{"9223372036854775807", "-", "-9223372036854775807m"},
		} {
			_, finish := codexRequest(t, astraBody, sourceAnswer, map[string]string{
				"X-Codex-Primary-Window-Minutes": tc.minutes, "X-Codex-Primary-Used-Percent": "25",
			})
			name := "codex-primary" + tc.suffix
			checkWindows(t, finish, "codex primary "+tc.seconds+" "+name+" utilization=0.25 reset=none status=")
		}
	})
	t.Run("ResetFallback", testSourceReset)
}

const sourceAnswer = `{"model":"gpt-6.3-astra","usage":{` +
	`"input_tokens":25,"output_tokens":1,"cache_read_input_tokens":10}}`

func sourceRequest(t *testing.T, session, pin, token string) (ledger.Start, ledger.Finish) {
	t.Helper()
	fake := newFakeAnthropic(t, ledgerAnswer(t, http.StatusOK, map[string]string{
		"Anthropic-Ratelimit-Unified-7d-Utilization": "0.4",
	}, ledgerUsageAnswer))
	routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
	recorder := &recordingLedger{}
	gw := newDirLedgerGateway(t, routes, fake.url(), recorder)
	req := dirLedgerRequest(t, plainBody, session, pin)
	req.Header.Set("Chatgpt-Account-Id", dirAcctDefaultID)
	gw.ServeHTTP(httptest.NewRecorder(), req)
	if onlyRequest(t, fake).header.Get("Authorization") != "Bearer "+token {
		t.Fatal("unexpected upstream credential")
	}
	start, done := requireOneStartAndFinish(t, recorder)
	if done.id != 1 {
		t.Fatal("Finish did not match Start")
	}
	checkUsageTotals(t, done.finish, 1000, 500, 2000, 140, 250_000_000, 7_610_000)
	return start, done.finish
}

func checkSource(t *testing.T, start ledger.Start, seat string, kind ledger.StoredKind, account string) {
	t.Helper()
	want := ledger.Attribution{Kind: ledger.SourceGateway, Seat: seat, StoredKind: kind, StoredAccountID: account}
	if start.Source != want || start.Account != account || start.Seat != seat {
		t.Fatal("Start source, account or seat mismatch")
	}
	t.Logf("Start matched gateway seat=%s stored=%s account=%q resolved=%q quota=unknown",
		seat, kind, account, start.ResolvedAccount)
}

func checkUsageTotals(t *testing.T, f ledger.Finish, input, output, read, write, billed, list int64) {
	t.Helper()
	if f.InputTokens != input || f.OutputTokens != output || f.CacheReadTokens != read || f.CacheWriteTokens != write {
		t.Fatal("token totals mismatch")
	}
	checkCost(t, "billed", f.BilledCostNanoUSD, billed)
	checkCost(t, "list", f.ListCostNanoUSD, list)
	t.Logf("requests=1 Start=1 Finish=1 tokens=%d (in=%d out=%d read=%d write=%d) billed=%d list=%d nanoUSD",
		input+output+read+write, input, output, read, write, billed, list)
}

func checkWindows(t *testing.T, finish ledger.Finish, want ...string) {
	t.Helper()
	got := make([]string, 0, len(finish.Claims))
	for _, c := range finish.Claims {
		seconds := "-"
		if c.DurationSeconds != nil {
			seconds = strconv.FormatInt(*c.DurationSeconds, 10)
		}
		if c.Limited != nil || c.Source != (ledger.Attribution{}) {
			t.Fatal("unexpected limit flag or per-claim identity override")
		}
		fields := claimText(c.Name, c.Utilization, c.Reset, c.Status)
		got = append(got, fmt.Sprintf("%s %s %s %s", c.Provider, c.Slot, seconds, fields))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Finish claims %q; want %q", got, want)
	}
	t.Logf("Finish matched provider slot seconds name and fields: %q", got)
}

func testSourceReset(t *testing.T) {
	t.Parallel()
	answer := ledgerAnswer(t, http.StatusOK, map[string]string{
		"X-Codex-Primary-Reset-At": "invalid", "X-Codex-Primary-Reset-After-Seconds": "30",
		"X-Codex-Secondary-Reset-After-Seconds": "9223372036854775807", "X-Codex-Secondary-Used-Percent": "0",
	}, ledgerUsageAnswer)
	fake := newFakeAnthropic(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("X-Codex-Primary-Used-Percent", "0")
		w.Header().Add("X-Codex-Primary-Used-Percent", "100")
		answer(w, r)
	})
	clock := newLedgerClock()
	// Ingress, dispatch, response headers, first output and finish.
	clock.times = []time.Time{time.Unix(ledgerStarted, 0), time.Unix(ledgerStarted+1, 0),
		time.Unix(ledgerCompleted, 0), time.Unix(ledgerCompleted+1, 0), time.Unix(ledgerCompleted+100, 0)}
	recorder := &recordingLedger{}
	gw := newLedgerGateway(t, ledgerRoutes(nil), fake.url(), recorder, clock, discardLogger())
	body := ledgerBody(t, ledgerRequested, "")
	gw.ServeHTTP(httptest.NewRecorder(), newProxyRequest(t, http.MethodPost, "/v1/messages", body))
	_, done := requireOneStartAndFinish(t, recorder)
	if done.finish.CompletedAt != ledgerCompleted+100 {
		t.Fatal("expected completion after header receipt")
	}
	checkWindows(t, done.finish, "codex primary - codex-primary utilization=none reset=1800000072 status=",
		"codex secondary - codex-secondary utilization=0 reset=none status=")
}

func TestPinnedAccountPing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{http.StatusOK, ledgerUsageAnswer, "active"},
		{http.StatusUnauthorized, `{"error":{"type":"authentication_error","message":"OAuth token has expired. Please sign in again."}}`, "expired"},
		{http.StatusUnauthorized, `{"error":{"type":"authentication_error","message":"Invalid bearer token"}}`, "rejected"},
		{http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error"}}`, "unknown"},
		{http.StatusBadGateway, "", "unknown"},
	} {
		fake := newFakeAnthropic(t, ledgerAnswer(t, tc.status, nil, tc.body))
		routes := &dirAcctStore{snapshot: dirAcctSnapshot(fake.url(), dirAcctDefaultID)}
		recorder := &recordingLedger{}
		gw := newDirLedgerGateway(t, routes, fake.url(), recorder)
		gw.ServeHTTP(httptest.NewRecorder(), dirLedgerRequest(t, plainBody, "", dirAcctAcmeID))
		_, done := requireOneStartAndFinish(t, recorder)
		if got := done.finish.PingAccess; got != tc.want {
			t.Errorf("HTTP %d ping = %q, want %q", tc.status, got, tc.want)
		}
	}
}
