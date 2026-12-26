package gateway_test

import (
	"context"
	"database/sql"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/gateway"
	"github.com/joshsymonds/orrery/internal/ledger"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

func traceLedger(t *testing.T) (*ledger.Ledger, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ledger.db")
	l, err := ledger.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); l.Close() })
	return l, db
}

func TestInferenceGateway(t *testing.T) {
	for _, tc := range []struct {
		name, path, model, kind, outcome, failure, usage, body string
		code                                                   int
	}{
		{"route", "/ctx/missing/v1/messages", ledgerRequested, "preflight", "rejected", "routing", "missing", "", 404},
		{"auth", "/v1/messages", ledgerInjectModel, "preflight", "rejected", "auth", "missing", "", 401},
		{"limit", "/v1/messages", ledgerRequested, "gateway", "failed", "rate_limit", "missing", `{"type":"error","message":"private"}`, 429},
		{"missing", "/v1/messages", ledgerRequested, "gateway", "success", "", "missing", `{"model":"claude-sonnet-5-5","content":[]}`, 200},
		{"partial", "/v1/messages", ledgerRequested, "gateway", "success", "", "partial", `{"model":"claude-sonnet-5-5","usage":{"input_tokens":2}}`, 200},
		{"complete", "/v1/messages", ledgerRequested, "gateway", "success", "", "complete", ledgerUsageAnswer, 200},
		{"cut", "/v1/messages", ledgerRequested, "gateway", "incomplete", "stream", "partial", `data: {"type":"message_start","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":4}}}` + "\n\n", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, db := traceLedger(t)
			headers := map[string]string{}
			if tc.name == "cut" {
				headers["Content-Type"] = "text/event-stream"
			}
			fake := newFakeAnthropic(t, ledgerAnswer(t, tc.code, headers, tc.body))
			c := &ledgerClock{
				times: []time.Time{
					time.UnixMilli(10001),
					time.UnixMilli(10123),
					time.UnixMilli(10125),
					time.UnixMilli(10130),
					time.UnixMilli(10135),
				},
			}
			gw := newLedgerGateway(t, ledgerRoutes(nil), fake.url(), l, c, discardLogger())
			w := httptest.NewRecorder()
			gw.ServeHTTP(
				w,
				newProxyRequest(
					t,
					http.MethodPost,
					tc.path,
					ledgerBody(t, tc.model, claudeUserID(t, ledgerCallerAccount, ledgerSession)),
				),
			)
			if w.Code != tc.code {
				t.Fatalf("status %d", w.Code)
			}
			var kind, outcome, failure, usage string
			var at, end, status int64
			var first, dispatch, cost sql.NullInt64
			err := db.QueryRow(`SELECT kind,outcome,failure,usage_state,started_ms,dispatch_ms,first_ms,ended_ms,http_status,list_cost_nano_usd FROM llm_trace`).
				Scan(&kind, &outcome, &failure, &usage, &at, &dispatch, &first, &end, &status, &cost)
			if err != nil {
				t.Fatal(err)
			}
			if kind != tc.kind || outcome != tc.outcome || failure != tc.failure || usage != tc.usage || at != 10001 ||
				end <= at ||
				status != int64(tc.code) ||
				dispatch.Valid != (kind == "gateway") ||
				first.Valid != (kind == "gateway" && tc.code == 200 && tc.name != "cut") ||
				first.Valid && (first.Int64 < dispatch.Int64 || first.Int64 > end) {
				t.Fatalf("%s %s %s %s %d %v %v %d %d", kind, outcome, failure, usage, at, dispatch, first, end, status)
			}
			if tc.code == 200 && cost.Valid != (tc.usage == "complete") {
				t.Fatalf("list cost with %s usage = %v", usage, cost)
			}
		})
	}
}

func TestInferenceConcurrentAdmission(t *testing.T) {
	l, db := traceLedger(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	fake := newFakeAnthropic(t, func(_ http.ResponseWriter, _ *http.Request) { close(entered); <-release })
	gw, err := gateway.New(
		gateway.Config{Capacity: 1, Routes: ledgerRoutes(nil), Ledger: l, AnthropicUpstream: fake.url()},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = gw.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	req := newProxyRequest(t, http.MethodPost, "/v1/messages", ledgerBody(t, ledgerRequested, ""))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); gw.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx)) }()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-entered:
	case <-guard:
		close(release)
		t.Fatal("no upstream")
	}
	// An HTTP/1 caller that disconnects after sending its POST must leave the
	// queue even while the first request still holds the only slot.
	returned := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(returned)
		gw.ServeHTTP(w, r)
	}))
	defer server.Close()
	defer close(release)
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(conn, "POST /v1/messages HTTP/1.1\r\nHost: example.test\r\nContent-Length: 2\r\n\r\n{}")
	conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-returned:
	case <-guard:
		t.Fatal("disconnected request still queued")
	}
	cancel()
	<-done
	var queued, dispatched int
	err = db.QueryRow(`SELECT
 count(*) FILTER (WHERE kind='admission' AND outcome='canceled' AND failure='cancel'
                  AND request_id IS NULL AND dispatch_ms IS NULL),
 count(*) FILTER (WHERE kind='gateway' AND outcome='canceled' AND dispatch_ms IS NOT NULL)
 FROM llm_trace`).Scan(&queued, &dispatched)
	if err != nil || queued != 1 || dispatched != 1 {
		t.Fatalf("canceled while queued = %d, after dispatch = %d, %v", queued, dispatched, err)
	}
}

func TestInferenceStreamAndAttribution(t *testing.T) {
	l, db := traceLedger(t)
	ctx := t.Context()
	body := `data: {"type":"message_start","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":9}}}
data: {"type":"content_block_delta","delta":{"text":"private"}}
data: {"type":"message_delta","usage":{"output_tokens":7,"output_tokens_details":{"thinking_tokens":3}}}
data: {"type":"message_stop"}
`
	fake := newFakeAnthropic(t, ledgerAnswer(t, 200, map[string]string{"Content-Type": "text/event-stream"}, body))
	gw := newLedgerGateway(t, ledgerRoutes(nil), fake.url(), l, newLedgerClock(), discardLogger())
	gw.ServeHTTP(
		httptest.NewRecorder(),
		newProxyRequest(
			t,
			http.MethodPost,
			"/v1/messages",
			ledgerBody(t, ledgerRequested, claudeUserID(t, ledgerCallerAccount, ledgerSession)),
		),
	)
	for i, id := range []string{"one", "two"} {
		if err := l.Observe(
			ctx,
			[]ledger.Execution{
				{Session: id, Action: "session", Harness: "claude"},
				{Session: id, Action: "step", Parent: "parent", Role: "worker"},
				{Session: id, Action: "bind", Thread: ledgerSession},
			},
		); err != nil {
			t.Fatal(err)
		}
		var count int
		err := db.QueryRow(`SELECT count(*) FROM llm_trace WHERE kind='gateway' AND first_ms IS NOT NULL AND output_tokens=7 AND reasoning_tokens=3 AND ((?=0 AND step_id='one' AND parent_id='parent') OR (?=1 AND session_id IS NULL))`, i, i).
			Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("binding %d: %d %v", i, count, err)
		}
	}
}

func TestInferenceMissingFields(t *testing.T) {
	l, db := traceLedger(t)
	fake := newFakeAnthropic(t, ledgerAnswer(t, 200, nil, `{"model":"claude-sonnet-5-5","usage":{"input_tokens":0}}`))
	gw := newLedgerGateway(t, ledgerRoutes(nil), fake.url(), l, newLedgerClock(), discardLogger())
	gw.ServeHTTP(
		httptest.NewRecorder(),
		newProxyRequest(t, http.MethodPost, "/v1/messages", ledgerBody(t, ledgerRequested, "")),
	)
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM llm_trace WHERE output_tokens IS NULL AND input_tokens=0 AND usage_state='partial'`).
		Scan(&count); err != nil ||
		count != 1 {
		t.Fatalf("missing vs zero: %d %v", count, err)
	}
}

func TestInferenceBilling(t *testing.T) {
	l, db := traceLedger(t)
	fake := newFakeAnthropic(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/messages/count_tokens" {
			ledgerAnswer(t, 200, nil, `{"input_tokens":123}`)(w, r)
			return
		}
		ledgerAnswer(
			t,
			200,
			map[string]string{"Content-Type": "text/event-stream"},
			`data: {"type":"message_start","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":4000}}}`+"\n\n",
		)(
			w,
			r,
		)
	})
	routes := callerKeyRegistry(fake.url())
	routes.Seats[1].Billing = "self_hosted"
	key := writeKeyFile(t, exampleInjectedKey)
	gw, err := gateway.New(
		gateway.Config{
			Routes:            fakeRoutes{snapshot: store.RoutesSnapshot{Routes: routes}},
			Ledger:            l,
			CallerKeyFile:     writeKeyFile(t, exampleCallerKey),
			AnthropicUpstream: fake.url(),
			Getenv:            func(string) string { return key },
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = gw.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w := postInject(t, gw); w.Code != 200 {
		t.Fatalf("inject %d", w.Code)
	}
	w := httptest.NewRecorder()
	gw.ServeHTTP(
		w,
		newProxyRequest(t, http.MethodPost, "/ctx/main/v1/messages/count_tokens", ledgerBody(t, "forward", "")),
	)
	if w.Code != 200 {
		t.Fatalf("count %d", w.Code)
	}
	for _, clause := range []string{
		"billing='self_hosted' AND outcome='incomplete' AND input_tokens=4000 AND output_tokens IS NULL AND billed_cost_nano_usd=0 AND list_cost_nano_usd IS NULL",
		"kind='count_tokens' AND first_ms IS NULL AND list_cost_nano_usd=0 AND billed_cost_nano_usd=0",
	} {
		var n int
		if err = db.QueryRow("SELECT count(*) FROM llm_trace WHERE " + clause).Scan(&n); err != nil || n != 1 {
			t.Errorf("%s: %d %v", clause, n, err)
		}
	}
}
